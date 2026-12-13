package excel

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

const maxXMLTokens = 64 << 20

// sheetio uses RawToken for large worksheets and shared strings. Validate
// the XML as a stream first so that truncation cannot look like a valid EOF.
type xmlCheck struct {
	remaining int
	dateSheet *zip.File
}

type inspectToken func(token xml.Token, parent string) error

func (check *xmlCheck) scan(ctx context.Context, file *zip.File, root string, inspect inspectToken) error {
	if file == nil {
		return fmt.Errorf("%w: missing %s", ErrInvalid, root)
	}
	reader, err := file.Open()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	defer func() { _ = reader.Close() }()
	return check.walk(ctx, reader, root, inspect)
}

func (check *xmlCheck) walk(ctx context.Context, reader io.Reader, root string, inspect inspectToken) error {
	limited := &io.LimitedReader{R: reader}
	decoder := xml.NewDecoder(limited)
	stack := make([]string, 0, 64)
	seen := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		token, err := check.next(decoder, limited)
		if errors.Is(err, io.EOF) && seen && len(stack) == 0 {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", root, err)
		}
		if inspect != nil && len(stack) > 0 {
			if err := inspect(token, stack[len(stack)-1]); err != nil {
				return err
			}
		}
		switch elem := token.(type) {
		case xml.StartElement:
			if len(stack) == cap(stack) {
				return fmt.Errorf("%w: XML depth", ErrLimit)
			}
			if len(stack) == 0 && (seen || elem.Name.Local != root) {
				return fmt.Errorf("%w: unexpected %s root", ErrInvalid, root)
			}
			seen = true
			stack = append(stack, elem.Name.Local)
		case xml.EndElement:
			stack = stack[:len(stack)-1] // Token checks that the end tag matches its start.
		case xml.CharData:
			if len(stack) == 0 && len(bytes.TrimSpace(bytes.TrimPrefix(elem, []byte("\ufeff")))) != 0 {
				return fmt.Errorf("%w: content outside %s", ErrInvalid, root)
			}
		case xml.Directive:
			return fmt.Errorf("%w: unexpected XML directive", ErrInvalid)
		}
	}
}

// Reset the input budget for each token before xml.Decoder can grow its
// internal buffer. InputOffset also accounts for the decoder's read-ahead.
func (check *xmlCheck) next(decoder *xml.Decoder, src *io.LimitedReader) (xml.Token, error) {
	const maxToken = 256 << 10
	check.remaining--
	if check.remaining < 0 {
		return nil, fmt.Errorf("%w: XML tokens", ErrLimit)
	}
	before := decoder.InputOffset()
	src.N = maxToken + 4096
	token, err := decoder.Token()
	if src.N <= 0 || decoder.InputOffset()-before > maxToken {
		return nil, fmt.Errorf("%w: XML token size", ErrLimit)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return token, nil
}

func (check *xmlCheck) checkParts(ctx context.Context, entries map[string]*zip.File, limits Limits) error {
	workbook := "xl/workbook.xml"
	if root := entries["_rels/.rels"]; root != nil {
		parts, err := check.relationships(ctx, root, "")
		if err != nil {
			return err
		}
		workbook = parts["officeDocument"]
	}
	if err := check.scan(ctx, entries[workbook], "workbook", nil); err != nil {
		return err
	}
	dir, base := path.Split(workbook)
	parts, err := check.relationships(ctx, entries[dir+"_rels/"+base+".rels"], dir)
	if err != nil {
		return err
	}
	if name := parts["sharedStrings"]; name != "" {
		if f := entries[name]; f != nil && f.UncompressedSize64 > uint64(limits.MaxSharedStringsBytes) {
			return fmt.Errorf("%w: shared strings", ErrLimit)
		}
		if err := check.scan(ctx, entries[name], "sst", sharedStringTokens); err != nil {
			return err
		}
	}
	if name := parts["styles"]; name != "" {
		if err := check.scan(ctx, entries[name], "styleSheet", nil); err != nil {
			return err
		}
	}
	sheet := worksheetCheck{limits: limits}
	file := entries[parts["worksheet"]]
	if err := check.scan(ctx, file, "worksheet", sheet.inspect); err != nil {
		return err
	}
	if sheet.hasISODate {
		check.dateSheet = file
	}
	return nil
}

func sharedStringTokens(token xml.Token, parent string) error {
	if el, ok := token.(xml.StartElement); ok && el.Name.Local == "si" && parent != "sst" {
		return fmt.Errorf("%w: misplaced shared string", ErrInvalid)
	}
	return nil
}

func (check *xmlCheck) relationships(ctx context.Context, file *zip.File, base string) (map[string]string, error) {
	if file != nil && file.UncompressedSize64 > 1<<20 {
		return nil, fmt.Errorf("%w: relationship metadata", ErrLimit)
	}
	ids := map[string]bool{}
	parts := map[string]string{}
	err := check.scan(ctx, file, "Relationships", func(token xml.Token, parent string) error {
		el, ok := token.(xml.StartElement)
		if !ok || el.Name.Local != "Relationship" {
			return nil
		}
		if parent != "Relationships" {
			return fmt.Errorf("%w: misplaced relationship", ErrInvalid)
		}
		attrs := map[string]string{}
		for _, a := range el.Attr {
			if _, exists := attrs[a.Name.Local]; exists {
				return fmt.Errorf("%w: duplicate relationship attribute", ErrInvalid)
			}
			attrs[a.Name.Local] = a.Value
		}
		id, kind, mode := attrs["Id"], attrs["Type"], attrs["TargetMode"]
		if id == "" || ids[id] || !strings.Contains(kind, "/") || (mode != "" && mode != "Internal") {
			return fmt.Errorf("%w: ambiguous or external relationship", ErrInvalid)
		}
		ids[id] = true
		target, err := resolvePart(base, attrs["Target"])
		if err != nil {
			return err
		}
		key := kind[strings.LastIndexByte(kind, '/')+1:]
		switch key {
		case "officeDocument", "sharedStrings", "worksheet", "styles":
			if parts[key] != "" {
				return fmt.Errorf("%w: ambiguous %s", ErrInvalid, key)
			}
			parts[key] = target
		}
		return nil
	})
	return parts, err
}

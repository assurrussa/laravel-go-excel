package excel

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"iter"
	"path"
	"strings"
	"time"

	"github.com/ka1hung/sheetio"
)

const maxEntries = 1024

type sheetRow struct {
	number int
	cells  []sheetio.Cell
}

func (in *input) xlsx(ctx context.Context, src io.ReaderAt, size int64) error {
	l := in.options.Limits
	check := xmlCheck{remaining: maxXMLTokens}
	if err := check.checkArchive(ctx, src, size, l); err != nil {
		return err
	}
	// sheetio recovers panics in its callback as file corruption. Pull rows
	// so application validation and visitors run outside that recovery.
	next, stop := iter.Pull2(sheetRows(ctx, src, size, l))
	defer stop()
	restore, closeValues := check.originalValues(ctx, l)
	defer closeValues()
	for {
		row, err, ok := next()
		if err != nil || !ok {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// The decoder reuses cells on the next pull and omits trailing blanks.
		values := make([]string, max(len(row.cells), len(in.headers)))
		for i, c := range row.cells {
			if c.Kind == sheetio.KindDate && c.Time.Nanosecond() != 0 {
				values[i] = c.Time.Format("2006-01-02 15:04:05.999999999")
			} else {
				values[i] = c.String()
			}
		}
		if err := restore(row.number, values); err != nil {
			return err
		}
		if err := in.row(row.number, values); err != nil {
			return err
		}
	}
}

func sheetRows(ctx context.Context, src io.ReaderAt, size int64, l Limits) iter.Seq2[sheetRow, error] {
	// sheetio v0.1.0 budgets four bytes per character before decoding.
	// A supplementary rune may take two escapes. input.row enforces the
	// requested character limit on the decoded text.
	wireBytes := 2 * xUnit * l.MaxCellChars
	limits := sheetio.Limits{
		MaxFileSize: l.MaxBytes, MaxEntrySize: l.MaxUncompressedBytes, MaxTotalSize: l.MaxUncompressedBytes,
		MaxEntries: maxEntries, MaxSheets: 1, MaxRows: l.MaxRows, MaxCols: l.MaxColumns,
		MaxCells: l.MaxCells, MaxCellChars: (wireBytes + 3) / 4,
	}
	return func(yield func(sheetRow, error) bool) {
		options := sheetio.ReadOptions{Limits: limits, Location: time.UTC}
		_, err := sheetio.ReadRows(src, size, &options, func(_ string, n int, cells []sheetio.Cell) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !yield(sheetRow{number: n + 1, cells: cells}, nil) {
				return sheetio.ErrSkipSheet
			}
			return nil
		})
		if errors.Is(err, sheetio.ErrLimit) {
			yield(sheetRow{}, fmt.Errorf("%w: %w", ErrLimit, err))
		} else if err != nil {
			yield(sheetRow{}, fmt.Errorf("%w: %w", ErrInvalid, err))
		}
	}
}

// Shared strings are loaded before the first row. Resolve the actual part
// referenced by the workbook instead of trusting a conventional filename.
func (check *xmlCheck) checkArchive(ctx context.Context, src io.ReaderAt, size int64, limits Limits) error {
	zr, err := zip.NewReader(src, size)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if len(zr.File) > maxEntries {
		return fmt.Errorf("%w: zip entries", ErrLimit)
	}
	entries := make(map[string]*zip.File, len(zr.File))
	remaining := uint64(limits.MaxUncompressedBytes)
	for _, f := range zr.File {
		if !validPart(strings.TrimSuffix(f.Name, "/")) {
			return fmt.Errorf("%w: invalid ZIP entry name", ErrInvalid)
		}
		if entries[f.Name] != nil {
			return fmt.Errorf("%w: duplicate zip entry", ErrInvalid)
		}
		if f.UncompressedSize64 > remaining {
			return fmt.Errorf("%w: expanded size", ErrLimit)
		}
		remaining -= f.UncompressedSize64
		entries[f.Name] = f
	}
	if entries["[Content_Types].xml"] == nil || entries["mimetype"] != nil {
		return fmt.Errorf("%w: expected XLSX", ErrInvalid)
	}
	return check.checkParts(ctx, entries, limits)
}

func validPart(name string) bool {
	return name != "." && fs.ValidPath(name) && !strings.ContainsAny(name, "\\:#?%\x00")
}

// Keep the same part names as sheetio's resolvePart, including relative
// targets outside the workbook's directory but inside the package.
func resolvePart(base, target string) (string, error) {
	if target == "" || path.Base(target) == "." || path.Base(target) == ".." ||
		strings.Contains(target, "//") || strings.HasSuffix(target, "/") ||
		strings.ContainsAny(target, "\\:#?%\x00") || strings.TrimSpace(target) != target {
		return "", fmt.Errorf("%w: invalid relationship target", ErrInvalid)
	}
	if strings.HasPrefix(target, "/") {
		base = ""
		target = strings.TrimPrefix(target, "/")
	}
	part := path.Clean(path.Join(base, target))
	if !validPart(part) {
		return "", fmt.Errorf("%w: invalid package path", ErrInvalid)
	}
	return part, nil
}

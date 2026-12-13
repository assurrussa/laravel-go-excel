package excel

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"strings"

	"github.com/ka1hung/sheetio"
)

const maxEntries = 1024

func (in *input) xlsx(ctx context.Context, src io.ReaderAt, size int64) error {
	l := in.options.Limits
	limits := sheetio.Limits{
		MaxFileSize: l.MaxBytes, MaxEntrySize: l.MaxUncompressedBytes, MaxTotalSize: l.MaxUncompressedBytes,
		MaxEntries: maxEntries, MaxSheets: 1, MaxRows: l.MaxRows, MaxCols: l.MaxColumns,
		MaxCells: l.MaxCells, MaxCellChars: l.MaxCellChars,
	}
	if err := checkArchive(ctx, src, size, l); err != nil {
		return err
	}
	var visitorErr error
	_, err := sheetio.ReadRows(src, size, &sheetio.ReadOptions{Limits: limits}, func(_ string, n int, cells []sheetio.Cell) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// XLSX omits trailing blanks.
		values := make([]string, max(len(cells), len(in.headers)))
		for i, c := range cells {
			if c.Kind == sheetio.KindNumber && (math.IsNaN(c.Num) || math.Abs(c.Num) >= 1e15) {
				return fmt.Errorf("%w: unsafe number at row %d, column %d; use text for IDs", ErrInvalid, n+1, i+1)
			}
			values[i] = c.String()
		}
		visitorErr = in.row(n+1, values)
		return visitorErr
	})
	if visitorErr != nil {
		return visitorErr
	}
	if errors.Is(err, sheetio.ErrLimit) {
		return fmt.Errorf("%w: %w", ErrLimit, err)
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return nil
}

// Shared strings are loaded before the first row. Resolve the actual part
// referenced by the workbook instead of trusting a conventional filename.
func checkArchive(ctx context.Context, src io.ReaderAt, size int64, limits Limits) error {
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
	checker := xmlCheck{remaining: 64 << 20}
	return checker.checkParts(ctx, entries, limits)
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

// Package excel streams tabular data between an application and CSV or XLSX.
// It does not own the caller's files, authorization decisions or transactions.
package excel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"strings"
	"unicode/utf8"
)

// Format selects a file codec explicitly.
type Format string

const (
	CSV  Format = "csv"
	XLSX Format = "xlsx"
)

var (
	ErrInvalid = errors.New("excel: invalid input")
	ErrLimit   = errors.New("excel: limit exceeded")
)

// Row is one ordered record. A nil value represents an empty cell.
type Row []any

const (
	maxColumns = 16384
	maxRunes   = 32767
	maxRows    = 1048576 // includes the header
)

func checkHeader(headers []string) error {
	if len(headers) == 0 {
		return fmt.Errorf("%w: missing header", ErrInvalid)
	}
	if len(headers) > maxColumns {
		return fmt.Errorf("%w: columns", ErrLimit)
	}
	seen := make(map[string]bool, len(headers))
	for i, name := range headers {
		if !utf8.ValidString(name) || strings.TrimSpace(name) == "" || seen[name] {
			return fmt.Errorf("%w: empty, duplicate or invalid header at column %d", ErrInvalid, i+1)
		}
		seen[name] = true
	}
	return nil
}

type encoder interface {
	write(row Row) error
	finish() error
}

// Write streams a header and rows into dst. On error, discard the partial
// output. Write never closes dst or buffers a complete workbook.
func Write(ctx context.Context, dst io.Writer, format Format, headers []string, rows iter.Seq2[Row, error]) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dst == nil || rows == nil {
		return fmt.Errorf("%w: missing destination or rows", ErrInvalid)
	}
	if err := checkHeader(headers); err != nil {
		return err
	}
	enc, err := newEncoder(dst, format, len(headers))
	if err != nil {
		return err
	}
	header := make(Row, len(headers))
	for i, h := range headers {
		if format == CSV && !stableCSVHeader(i, h) {
			return fmt.Errorf("%w: CSV would change header at column %d", ErrInvalid, i+1)
		}
		header[i] = h
	}
	if err := enc.write(header); err != nil {
		return fmt.Errorf("header: %w", err)
	}
	number := 1
	for row, sourceErr := range rows {
		if sourceErr != nil {
			return sourceErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		number++
		if number > maxRows {
			return fmt.Errorf("%w: rows", ErrLimit)
		}
		if len(row) != len(headers) {
			return fmt.Errorf("%w: width at row %d", ErrInvalid, number)
		}
		if err := enc.write(row); err != nil {
			return fmt.Errorf("row %d: %w", number, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return enc.finish()
}

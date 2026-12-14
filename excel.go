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

// FormatOptions configures format-specific encoding and decoding.
type FormatOptions struct {
	// CSVDelimiter is a printable ASCII character other than a double
	// quote, or a tab. Zero selects a comma. A nonzero value is invalid for XLSX.
	CSVDelimiter rune
}

// Row is one ordered record. A nil value represents an empty cell.
type Row []any

const (
	maxColumns = 16384
	maxRunes   = 32767
	maxRows    = 1048576 // includes the header
)

// Keep delimiters byte-sized so the CSV reader's allocation guard and the
// codec recognize the same separator even when the source is read in chunks.
func csvDelimiter(format Format, value rune) (byte, error) {
	if value == 0 {
		return ',', nil
	}
	if format != CSV {
		return 0, fmt.Errorf("%w: CSV delimiter requires CSV format", ErrInvalid)
	}
	if value != '\t' && (value < ' ' || value > '~' || value == '"') {
		return 0, fmt.Errorf("%w: CSV delimiter must be printable ASCII other than a double quote, or a tab", ErrInvalid)
	}
	return byte(value), nil
}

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

// Write streams a header and rows into dst using the default options.
// On error, discard the partial output. Write never closes dst.
func Write(ctx context.Context, dst io.Writer, format Format, headers []string, rows iter.Seq2[Row, error]) error {
	return WriteWithOptions(ctx, dst, format, headers, FormatOptions{}, rows)
}

// WriteWithOptions streams a header and rows into dst without buffering a
// complete workbook. On error, discard the partial output. It never closes dst.
func WriteWithOptions(
	ctx context.Context, dst io.Writer, format Format, headers []string, options FormatOptions, rows iter.Seq2[Row, error],
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if dst == nil || rows == nil {
		return fmt.Errorf("%w: missing destination or rows", ErrInvalid)
	}
	if err := checkHeader(headers); err != nil {
		return err
	}
	delimiter, err := csvDelimiter(format, options.CSVDelimiter)
	if err != nil {
		return err
	}
	enc, err := newEncoder(dst, format, len(headers), delimiter)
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

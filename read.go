package excel

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"unicode/utf8"
)

// Limits bounds one input file. Zero selects the default for each limit.
// Rows and cells include the header. Byte limits apply to the entire file,
// all decompressed XLSX parts, and the shared strings part respectively.
type Limits struct {
	MaxBytes, MaxUncompressedBytes, MaxSharedStringsBytes int64
	MaxRows, MaxColumns, MaxCells, MaxCellChars           int
}

func (l Limits) normalized() (Limits, error) {
	if l.MaxBytes < 0 || l.MaxUncompressedBytes < 0 || l.MaxSharedStringsBytes < 0 ||
		l.MaxRows < 0 || l.MaxColumns < 0 || l.MaxCells < 0 || l.MaxCellChars < 0 {
		return Limits{}, fmt.Errorf("%w: negative limit", ErrInvalid)
	}
	return Limits{
		MaxBytes:              orDefault(l.MaxBytes, 32<<20),
		MaxUncompressedBytes:  orDefault(l.MaxUncompressedBytes, 256<<20),
		MaxSharedStringsBytes: orDefault(l.MaxSharedStringsBytes, 16<<20),
		MaxRows:               min(maxRows, orDefault(l.MaxRows, maxRows)),
		MaxColumns:            min(maxColumns, orDefault(l.MaxColumns, 256)),
		MaxCells:              orDefault(l.MaxCells, 5000000),
		MaxCellChars:          min(maxRunes, orDefault(l.MaxCellChars, maxRunes)),
	}, nil
}

func orDefault[T int | int64](value, fallback T) T {
	if value == 0 {
		return fallback
	}
	return value
}

// ReadOptions defines an optional exact header and business validation.
// Validate is called in column order on every data row, including empty cells.
type ReadOptions struct {
	Headers  []string
	Limits   Limits
	Validate func(header, value string) error
}

// CellError describes a validation failure in a Record. Column is one-based.
type CellError struct {
	Column int
	Header string
	Err    error
}

// Record carries the one-based record number (worksheet row for XLSX), field values in header
// order, and any validation errors. The caller may retain Values and Errors.
type Record struct {
	Number  int
	Headers []string
	Values  []string
	Errors  []CellError
}

type input struct {
	options ReadOptions
	visit   func(Record) error
	headers []string
	cells   int
}

// Read checks the header and calls visit for each data row, including
// rows with validation errors. A malformed file, limit violation or error
// returned by visit stops the read. Size must be the actual byte length.
// A successful callback does not mean the rest of the file is valid.
// CSV uses a comma. Use ReadWithOptions for a different separator.
func Read(ctx context.Context, src io.ReaderAt, size int64, format Format, options ReadOptions, visit func(Record) error) error {
	return ReadWithOptions(ctx, src, size, format, options, FormatOptions{}, visit)
}

// ReadWithOptions has the same contract as Read with explicit format options.
func ReadWithOptions(
	ctx context.Context, src io.ReaderAt, size int64,
	format Format, options ReadOptions, codec FormatOptions, visit func(Record) error,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if src == nil || visit == nil || size < 0 {
		return fmt.Errorf("%w: missing source, size or visitor", ErrInvalid)
	}
	delimiter, err := csvDelimiter(format, codec.CSVDelimiter)
	if err != nil {
		return err
	}
	limits, err := options.Limits.normalized()
	if err != nil {
		return err
	}
	if size > limits.MaxBytes {
		return fmt.Errorf("%w: file size", ErrLimit)
	}
	options.Limits = limits
	in := input{options: options, visit: visit}
	source := readAt(func(p []byte, offset int64) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, err := src.ReadAt(p, offset)
		// csv.Reader treats EOF as a valid end of the last unquoted field.
		// A short source must fail before that field reaches the visitor.
		if format == CSV && int64(n) < size-offset && errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return n, err
	})
	switch format {
	case CSV:
		err = in.csv(ctx, io.NewSectionReader(source, 0, size), delimiter)
	case XLSX:
		err = in.xlsx(ctx, source, size)
	default:
		return fmt.Errorf("%w: unknown format", ErrInvalid)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	if in.headers == nil {
		return fmt.Errorf("%w: missing header", ErrInvalid)
	}
	return nil
}

type readAt func([]byte, int64) (int, error)

func (fn readAt) ReadAt(p []byte, offset int64) (int, error) { return fn(p, offset) }

func (in *input) row(number int, values []string) error {
	lim := in.options.Limits
	if number > lim.MaxRows || len(values) > lim.MaxColumns || len(values) > lim.MaxCells-in.cells {
		return fmt.Errorf("%w: row %d", ErrLimit, number)
	}
	in.cells += len(values)
	for i, v := range values {
		if !utf8.ValidString(v) {
			return fmt.Errorf("%w: text encoding at row %d, column %d", ErrInvalid, number, i+1)
		}
		if utf8.RuneCountInString(v) > lim.MaxCellChars {
			return fmt.Errorf("%w: cell at row %d, column %d", ErrLimit, number, i+1)
		}
	}
	if in.headers == nil {
		if err := checkHeader(values); err != nil {
			return err
		}
		if len(in.options.Headers) > 0 && !slices.Equal(values, in.options.Headers) {
			return fmt.Errorf("%w: unexpected header", ErrInvalid)
		}
		in.headers = values
		return nil
	}
	if len(values) != len(in.headers) {
		return fmt.Errorf("%w: width at row %d", ErrInvalid, number)
	}
	row := Record{Number: number, Headers: slices.Clone(in.headers), Values: values}
	if validate := in.options.Validate; validate != nil {
		for i, v := range values {
			if err := validate(in.headers[i], v); err != nil {
				row.Errors = append(row.Errors, CellError{Column: i + 1, Header: in.headers[i], Err: err})
			}
		}
	}
	return in.visit(row)
}

func (in *input) csv(ctx context.Context, src io.Reader, delimiter byte) error {
	b := bufio.NewReader(src)
	prefix, err := b.Peek(3)
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if string(prefix) == "\ufeff" {
		if _, err := b.Discard(3); err != nil {
			return err
		}
	}
	reader := csv.NewReader(&csvGuard{reader: b, limits: in.options.Limits, delimiter: delimiter})
	reader.Comma = rune(delimiter)
	reader.FieldsPerRecord = -1
	for number := 1; ; number++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		values, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		if err := in.row(number, values); err != nil {
			return err
		}
	}
}

// Reject overwide records before encoding/csv allocates one entry per field.
// Quoted separators and line breaks stay in their field. The CSV decoder owns
// syntax validation and handles escaped quote pairs.
type csvGuard struct {
	reader            io.Reader
	limits            Limits
	delimiter         byte
	quoted            bool
	separators, bytes int
}

func (g *csvGuard) Read(p []byte) (int, error) {
	n, err := g.reader.Read(p)
	for i, c := range p[:n] {
		if c == '"' {
			g.quoted = !g.quoted
		}
		if !g.quoted && (c == g.delimiter || c == '\n') {
			if c == '\n' {
				g.separators = 0
			} else {
				g.separators++
			}
			if g.separators >= g.limits.MaxColumns {
				return i, fmt.Errorf("%w: columns", ErrLimit)
			}
			g.bytes = 0
			continue
		}
		g.bytes++
		if g.bytes > 4*g.limits.MaxCellChars+3 {
			return i, fmt.Errorf("%w: cell size", ErrLimit)
		}
	}
	return n, err
}

package excel

import (
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ka1hung/sheetio"
)

type csvEncoder struct {
	writer *csv.Writer
	dst    io.Writer
	buffer []string
}

type xlsxEncoder struct {
	writer *sheetio.StreamWriter
	buffer []sheetio.Cell
}

func newEncoder(dst io.Writer, format Format, width int, delimiter byte) (encoder, error) {
	switch format {
	case CSV:
		writer := csv.NewWriter(dst)
		writer.Comma = rune(delimiter)
		return &csvEncoder{writer, dst, make([]string, width)}, nil
	case XLSX:
		writer, err := sheetio.NewStreamWriter(dst, sheetio.FormatXLSX, nil, []sheetio.SheetDef{{Name: "Data", FreezeRows: 1}})
		if err != nil {
			return nil, err
		}
		return &xlsxEncoder{writer, make([]sheetio.Cell, width)}, nil
	default:
		return nil, fmt.Errorf("%w: unknown format", ErrInvalid)
	}
}

func textCell(s string) (sheetio.Cell, error) {
	if !utf8.ValidString(s) {
		return sheetio.Cell{}, fmt.Errorf("%w: text encoding", ErrInvalid)
	}
	if utf8.RuneCountInString(s) > maxRunes {
		return sheetio.Cell{}, fmt.Errorf("%w: cell size", ErrLimit)
	}
	return sheetio.Str(s), nil
}

// Excel stores only 15 significant decimal digits. Longer integers are
// written as text to preserve exact identifiers, including int64 extremes.
func integerCell(s string) sheetio.Cell {
	if len(strings.TrimPrefix(s, "-")) > 15 {
		return sheetio.Str(s)
	}
	n, _ := strconv.ParseInt(s, 10, 64)
	return sheetio.Int(n)
}

func cell(value any) (sheetio.Cell, error) {
	switch v := value.(type) {
	case nil:
		return sheetio.Empty(), nil
	case string:
		return textCell(v)
	case bool:
		return sheetio.Bool(v), nil
	case int64:
		if v > -1000000000000000 && v < 1000000000000000 {
			return sheetio.Int(v), nil
		}
		return sheetio.Str(strconv.FormatInt(v, 10)), nil
	case int, int8, int16, int32, uint, uint8, uint16, uint32, uint64:
		return integerCell(fmt.Sprint(v)), nil
	case float32:
		return cell(float64(v))
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return sheetio.Cell{}, fmt.Errorf("%w: non-finite number", ErrInvalid)
		}
		return sheetio.Num(v), nil
	default:
		return sheetio.Cell{}, fmt.Errorf("%w: unsupported cell type %T", ErrInvalid, v)
	}
}

func (e *xlsxEncoder) write(row Row) error {
	for i, value := range row {
		c, err := cell(value)
		if err != nil {
			return fmt.Errorf("column %d: %w", i+1, err)
		}
		if c.Kind == sheetio.KindNumber && math.Abs(c.Num) >= 1e15 {
			return fmt.Errorf("%w: unsafe number at column %d; use text for IDs", ErrInvalid, i+1)
		}
		if c.Kind == sheetio.KindString {
			if strings.IndexFunc(c.Str, invalidXMLRune) >= 0 {
				return fmt.Errorf("%w: invalid XML character at column %d", ErrInvalid, i+1)
			}
			c.Str = encodeXString(c.Str)
			if len(c.Str) > maxRunes && utf8.RuneCountInString(c.Str) > maxRunes {
				return fmt.Errorf("%w: escaped XLSX text at column %d", ErrLimit, i+1)
			}
		}
		e.buffer[i] = c
	}
	return e.writer.WriteRow(e.buffer...)
}

func invalidXMLRune(r rune) bool {
	return r == 0xfffe || r == 0xffff || (r < 0x20 && r != '\t' && r != '\r' && r != '\n')
}

func (e *xlsxEncoder) finish() error { return e.writer.Close() }

// The first BOM and CRLF are normalized on read. Formula protection
// inserts a tab on write. None of those changes may rename a column.
func stableCSVHeader(index int, name string) bool {
	return (index != 0 || !strings.HasPrefix(name, "\ufeff")) &&
		!strings.Contains(name, "\r\n") && csvText(name) == name
}

func csvText(s string) string {
	trimmed := strings.TrimLeftFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == '\ufeff' })
	first, _ := utf8.DecodeRuneInString(trimmed)
	if strings.ContainsRune("=+-@＝＋－＠", first) ||
		strings.HasPrefix(s, "\t") || strings.HasPrefix(s, "\n") || strings.HasPrefix(s, "\r") {
		// A leading tab forces encoding/csv to quote the cell and stops
		// Excel interpreting the original text as a formula on opening.
		return "\t" + s
	}
	return s
}

func (e *csvEncoder) write(row Row) error {
	for i, value := range row {
		c, err := cell(value)
		if err != nil {
			return fmt.Errorf("column %d: %w", i+1, err)
		}
		if s, ok := value.(string); ok {
			e.buffer[i] = csvText(s)
			if len(e.buffer[i]) > len(s) && utf8.RuneCountInString(s) == maxRunes {
				return fmt.Errorf("%w: protected CSV text at column %d", ErrLimit, i+1)
			}
		} else {
			e.buffer[i] = c.String()
		}
	}
	// encoding/csv skips blank lines. An explicit quoted empty field keeps
	// a single-column record visible to readers and to row validation.
	if len(e.buffer) == 1 && e.buffer[0] == "" {
		if err := e.finish(); err != nil {
			return err
		}
		_, err := io.WriteString(e.dst, "\"\"\n")
		return err
	}
	return e.writer.Write(e.buffer)
}

func (e *csvEncoder) finish() error {
	e.writer.Flush()
	return e.writer.Error()
}

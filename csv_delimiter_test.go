package excel_test

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
)

func TestCSVDelimiters(t *testing.T) {
	for _, delimiter := range []rune{',', ';', '.', '\t', '|'} {
		separator := string(delimiter)
		t.Run(separator, func(t *testing.T) {
			header := []string{"id", "price", "label" + separator + " \"quoted\""}
			label := "first" + separator + "\"quoted\"\nsecond"
			data := encodeDelimited(t, delimiter, header, excel.Row{7, 12.5, label}, excel.Row{nil, nil, nil})
			if !bytes.HasPrefix(data, []byte("id"+separator+"price"+separator)) {
				t.Fatalf("unexpected wire separator: %q", data)
			}
			if !bytes.Contains(data, []byte("\"first"+separator+"\"\"quoted\"\"\nsecond\"")) {
				t.Fatalf("delimiter, quotes and newline were not encoded as one quoted value: %q", data)
			}
			opts := excel.ReadOptions{Headers: header, Limits: excel.Limits{MaxColumns: 3}}
			got, err := decodeDelimited(t, delimiter, data, opts)
			if err != nil || len(got) != 2 || !slices.Equal(got[0].Values, []string{"7", "12.5", label}) {
				t.Fatalf("quoted round trip: %+v, %v", got, err)
			}
			if got[1].Number != 3 || !slices.Equal(got[1].Values, []string{"", "", ""}) {
				t.Fatalf("empty row: %+v", got[1])
			}
		})
	}
}

func TestCSVDelimiterDefaultsAndEmptyRows(t *testing.T) {
	headers := []string{"id", "name"}
	row := excel.Row{1, "sample"}
	if got, want := encodeDelimited(t, 0, headers, row), encode(t, excel.CSV, headers, row); !bytes.Equal(got, want) {
		t.Fatalf("zero delimiter changed the original CSV: %q != %q", got, want)
	}
	data := encodeDelimited(t, ';', []string{"name"}, excel.Row{nil})
	if string(data) != "name\n\"\"\n" {
		t.Fatalf("one empty field lost its record: %q", data)
	}
	got, err := decodeDelimited(t, ';', data, excel.ReadOptions{})
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Values, []string{""}) {
		t.Fatalf("single empty row: %+v, %v", got, err)
	}
}

func TestCSVDelimiterHeaderValidation(t *testing.T) {
	for _, input := range []string{"name;\n", "name;name\n", "name;price\n1\n"} {
		if _, err := decodeDelimited(t, ';', []byte(input), excel.ReadOptions{}); !errors.Is(err, excel.ErrInvalid) {
			t.Errorf("invalid header or width %q accepted: %v", input, err)
		}
	}
	data := encodeDelimited(t, '\t', []string{"id", "name"}, excel.Row{1, "  +1"})
	got, err := decodeDelimited(t, '\t', data, excel.ReadOptions{})
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Values, []string{"1", "\t  +1"}) {
		t.Fatalf("protection prefix not preserved even when tab separates fields: %+v, %v", got, err)
	}
}

func TestCSVDelimiterGuardCountsOnlySelectedSeparator(t *testing.T) {
	opts := excel.ReadOptions{
		Headers: []string{"a", "b"},
		Limits:  excel.Limits{MaxColumns: 2},
	}
	// Commas remain ordinary data; quoted separators do not count as columns.
	good := []byte("\ufeffa;b\r\nfirst,second,third;\"fourth;fifth\"")
	got, err := decodeDelimited(t, ';', good, opts)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Values, []string{"first,second,third", "fourth;fifth"}) {
		t.Fatalf("input with quoted or unselected separators: %+v, %v", got, err)
	}

	data := "a;b\n1;2;" + strings.Repeat("x;", 32<<10)
	source := &countedCSVReader{Reader: strings.NewReader(data)}
	err = excel.ReadWithOptions(t.Context(), source, int64(len(data)), excel.CSV, opts,
		excel.FormatOptions{CSVDelimiter: ';'}, func(excel.Record) error {
			t.Fatal("over-wide row reached the visitor")
			return nil
		})
	if !errors.Is(err, excel.ErrLimit) || source.read > 8<<10 {
		t.Fatalf("selected delimiter was not guarded before a full row read: read=%d, %v", source.read, err)
	}
}

type countedCSVReader struct {
	*strings.Reader
	read int
}

func (s *countedCSVReader) ReadAt(p []byte, off int64) (int, error) {
	n, err := s.Reader.ReadAt(p, off)
	s.read += n
	return n, err
}

func TestCSVDelimiterInvalidOptions(t *testing.T) {
	for _, opts := range []struct {
		format    excel.Format
		delimiter rune
	}{
		{excel.CSV, '"'},
		{excel.CSV, '\n'},
		{excel.CSV, '\r'},
		{excel.CSV, 0x01},
		{excel.CSV, 0x7f},
		{excel.CSV, 0x2022},
		{excel.CSV, -1},
		{excel.XLSX, ';'},
	} {
		var out bytes.Buffer
		err := excel.WriteWithOptions(t.Context(), &out, opts.format, []string{"id"},
			excel.FormatOptions{CSVDelimiter: opts.delimiter}, rows(excel.Row{1}))
		if !errors.Is(err, excel.ErrInvalid) || out.Len() != 0 {
			t.Errorf("%s with delimiter %q wrote %q: %v", opts.format, opts.delimiter, out.Bytes(), err)
		}

		input := "id\n1\n"
		if opts.format == excel.XLSX {
			input = string(encode(t, excel.XLSX, []string{"id"}, excel.Row{1}))
		}
		source := &countedCSVReader{Reader: strings.NewReader(input)}
		err = excel.ReadWithOptions(t.Context(), source, int64(len(input)), opts.format,
			excel.ReadOptions{}, excel.FormatOptions{CSVDelimiter: opts.delimiter}, func(excel.Record) error {
				t.Fatal("invalid options reached the visitor")
				return nil
			})
		if !errors.Is(err, excel.ErrInvalid) || source.read != 0 {
			t.Errorf("%s with delimiter %q read %d bytes: %v", opts.format, opts.delimiter, source.read, err)
		}
	}
}

func encodeDelimited(t *testing.T, delimiter rune, headers []string, data ...excel.Row) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := excel.WriteWithOptions(t.Context(), &out, excel.CSV, headers,
		excel.FormatOptions{CSVDelimiter: delimiter}, rows(data...)); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func decodeDelimited(t *testing.T, delimiter rune, data []byte, options excel.ReadOptions) ([]excel.Record, error) {
	t.Helper()
	var got []excel.Record
	err := excel.ReadWithOptions(t.Context(), bytes.NewReader(data), int64(len(data)), excel.CSV,
		options, excel.FormatOptions{CSVDelimiter: delimiter}, func(r excel.Record) error {
			got = append(got, r)
			return nil
		})
	return got, err
}

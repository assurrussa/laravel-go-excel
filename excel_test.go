package excel_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"iter"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
)

func rows(data ...excel.Row) iter.Seq2[excel.Row, error] {
	return func(yield func(excel.Row, error) bool) {
		for _, row := range data {
			if !yield(row, nil) {
				return
			}
		}
	}
}

func encode(t *testing.T, format excel.Format, header []string, data ...excel.Row) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := excel.Write(t.Context(), &out, format, header, rows(data...)); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func decode(t *testing.T, format excel.Format, data []byte, opts excel.ReadOptions) ([]excel.Record, error) {
	t.Helper()
	var got []excel.Record
	err := excel.Read(t.Context(), bytes.NewReader(data), int64(len(data)), format, opts, func(row excel.Record) error {
		got = append(got, row)
		return nil
	})
	return got, err
}

func TestRoundTrip(t *testing.T) {
	header := []string{"id", "name", "price", "active", "empty"}
	data := excel.Row{int64(math.MaxInt64), "Ёж, \"тест\"\n🐱", 123.25, true, nil}
	for _, format := range []excel.Format{excel.CSV, excel.XLSX} {
		t.Run(string(format), func(t *testing.T) {
			encoded := encode(t, format, header, data, excel.Row{"0001", "abc", -1234, false, nil})
			result, err := decode(t, format, encoded, excel.ReadOptions{Headers: header, Limits: excel.Limits{MaxRows: 3}})
			if err != nil || len(result) != 2 {
				t.Fatalf("read: %+v %v", result, err)
			}
			expected := []string{"9223372036854775807", "Ёж, \"тест\"\n🐱", "123.25", "TRUE", ""}
			if !slices.Equal(expected, result[0].Values) || !slices.Equal(header, result[0].Headers) {
				t.Fatalf("bad row: %+v", result[0])
			}
			if !slices.Equal(result[1].Values, []string{"0001", "abc", "-1234", "FALSE", ""}) {
				t.Fatalf("bad row: %+v", result[1])
			}
			empty := encode(t, format, header)
			result, err = decode(t, format, empty, excel.ReadOptions{Headers: header})
			if err != nil || len(result) != 0 {
				t.Fatalf("header only: %v %v", result, err)
			}
		})
	}
}

func TestValidation(t *testing.T) {
	invalid := errors.New("required")
	opts := excel.ReadOptions{Headers: []string{"id", "name", "price"}, Validate: func(_, value string) error {
		if value == "" {
			return invalid
		}
		return nil
	}}
	for _, format := range []excel.Format{excel.CSV, excel.XLSX} {
		data := encode(t, format, opts.Headers, excel.Row{1, nil, nil}, excel.Row{2, "OK", 123})
		result, err := decode(t, format, data, opts)
		if err != nil || len(result) != 2 || result[0].Number != 2 || len(result[0].Errors) != 2 || len(result[1].Errors) != 0 {
			t.Fatalf("%s validation: %+v %v", format, result, err)
		}
		if e := result[0].Errors[1]; e.Column != 3 || e.Header != "price" || !errors.Is(e.Err, invalid) {
			t.Fatalf("coordinates: %+v", e)
		}
		if _, err := decode(t, format, data, excel.ReadOptions{Headers: []string{"alt"}}); !errors.Is(err, excel.ErrInvalid) {
			t.Fatalf("header: %v", err)
		}
	}
}

func TestLiteralText(t *testing.T) {
	for _, s := range []string{"=2+3", " +1", "-123", "@A1", "＝123", "\t=1", "\n=2", "123\",=1"} {
		data := encode(t, excel.CSV, []string{"text"}, excel.Row{s})
		result, err := csv.NewReader(bytes.NewReader(data)).ReadAll()
		if err != nil || len(result) != 2 || len(result[1]) != 1 {
			t.Fatalf("csv split: %q %v", data, err)
		}
		want := "\t" + s
		if strings.HasPrefix(s, "123") {
			want = s
		}
		if result[1][0] != want {
			t.Fatalf("%q became %q", s, result[1][0])
		}
	}
	data := encode(t, excel.XLSX, []string{"text"}, excel.Row{"=2+3"})
	result, err := decode(t, excel.XLSX, data, excel.ReadOptions{})
	if err != nil || len(result) != 1 || result[0].Values[0] != "=2+3" {
		t.Fatalf("xlsx formula: %v %v", result, err)
	}
}

func TestCSVEmptyRecordAndProtectedLength(t *testing.T) {
	data := encode(t, excel.CSV, []string{"name"}, excel.Row{"a"}, excel.Row{nil}, excel.Row{""}, excel.Row{"b"})
	records, err := decode(t, excel.CSV, data, excel.ReadOptions{})
	if err != nil || len(records) != 4 {
		t.Fatalf("lost a CSV row: %q %v", data, err)
	}
	for i, want := range []string{"a", "", "", "b"} {
		if records[i].Number != i+2 || records[i].Values[0] != want {
			t.Fatalf("incorrect row %d: %#v", i+2, records[i])
		}
	}
	full := "=" + strings.Repeat("Ш", 32766)
	err = excel.Write(t.Context(), io.Discard, excel.CSV, []string{"text"}, rows(excel.Row{full}))
	if !errors.Is(err, excel.ErrLimit) {
		t.Fatalf("protection exceeded the cell limit: %v", err)
	}
	data = encode(t, excel.CSV, []string{"text"}, excel.Row{full[1:]}, excel.Row{full[:len(full)-2]})
	if _, err = decode(t, excel.CSV, data, excel.ReadOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestReadLimits(t *testing.T) {
	limits := []excel.Limits{{MaxBytes: 1}, {MaxColumns: 1}, {MaxCellChars: 3}, {MaxRows: 1}, {MaxCells: 3}}
	for _, format := range []excel.Format{excel.CSV, excel.XLSX} {
		data := encode(t, format, []string{"id", "a"}, excel.Row{123, "long string"})
		for _, limit := range limits {
			if _, err := decode(t, format, data, excel.ReadOptions{Limits: limit}); !errors.Is(err, excel.ErrLimit) {
				t.Errorf("%s %+v: %v", format, limit, err)
			}
		}
	}
}

func TestReadMalformed(t *testing.T) {
	inputs := []string{"", "a,a\n", "a,\n", "a,b\n1\n", "a\n\"no end", "a\n\xff", "a,b\n1,2,3"}
	for _, s := range inputs {
		if _, err := decode(t, excel.CSV, []byte(s), excel.ReadOptions{}); !errors.Is(err, excel.ErrInvalid) {
			t.Fatalf("%q: %v", s, err)
		}
	}
	if _, err := decode(t, excel.XLSX, []byte("not a zip"), excel.ReadOptions{}); !errors.Is(err, excel.ErrInvalid) {
		t.Fatalf("bad workbook: %v", err)
	}
	data := []byte("\ufeff\"a\",b\r\n1,2\r\n")
	if _, err := decode(t, excel.CSV, data, excel.ReadOptions{Headers: []string{"a", "b"}}); err != nil {
		t.Fatal(err)
	}
}

func TestSharedStringLimits(t *testing.T) {
	var input bytes.Buffer
	w := zip.NewWriter(&input)
	const count = 10000
	entries, recordsXML := make([]string, count), make([]string, count)
	for i := range count {
		n := strconv.Itoa(i)
		entries[i] = "<si><t>value-" + n + "</t></si>"
		recordsXML[i] = `<row><c t="s"><v>` + n + `</v></c></row>`
	}
	table := "<sst>" + strings.Join(entries, "") + "</sst>"
	sheet := "<worksheet><sheetData>" + strings.Join(recordsXML, "") + "</sheetData></worksheet>"
	files := map[string]string{
		"[Content_Types].xml": "<Types/>",
		"xl/workbook.xml":     `<workbook xmlns:r="relationships"><sheets><sheet name="Data" r:id="rows"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<Relationships>
   <Relationship Id="strings" Type="x/sharedStrings" Target="../unique.xml"/>
   <Relationship Id="rows" Type="x/worksheet" Target="sheet.xml"/>
  </Relationships>`,
		"xl/sheet.xml": sheet,
		"unique.xml":   table,
	}
	for name, content := range files {
		entry, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	budget := int64(len(table))
	opts := excel.ReadOptions{Limits: excel.Limits{MaxSharedStringsBytes: budget}}
	records, err := decode(t, excel.XLSX, input.Bytes(), opts)
	if err != nil || len(records) != count-1 || records[count-2].Values[0] != "value-9999" {
		t.Fatalf("shared strings: %d records, %v", len(records), err)
	}
	for _, limit := range []excel.Limits{{MaxSharedStringsBytes: budget - 1}, {MaxUncompressedBytes: 512}} {
		if _, err := decode(t, excel.XLSX, input.Bytes(), excel.ReadOptions{Limits: limit}); !errors.Is(err, excel.ErrLimit) {
			t.Fatalf("%+v: %v", limit, err)
		}
	}
}

func TestInvalidValues(t *testing.T) {
	for _, v := range []any{complex(1, 1), math.NaN(), math.Inf(-1), "\xff"} {
		err := excel.Write(t.Context(), io.Discard, excel.CSV, []string{"a"}, rows(excel.Row{v}))
		if !errors.Is(err, excel.ErrInvalid) {
			t.Fatalf("%v: %v", v, err)
		}
	}
	if err := excel.Write(t.Context(), io.Discard, excel.XLSX, []string{"a"}, rows(excel.Row{})); !errors.Is(err, excel.ErrInvalid) {
		t.Fatalf("empty row: %v", err)
	}
	tooLong := rows(excel.Row{strings.Repeat("x", 32768)})
	if err := excel.Write(t.Context(), io.Discard, excel.CSV, []string{"a"}, tooLong); !errors.Is(err, excel.ErrLimit) {
		t.Fatalf("large cell: %v", err)
	}
}

type failedWriter struct{ err error }

func (w failedWriter) Write([]byte) (int, error) { return 0, w.err }

func TestInterruptions(t *testing.T) {
	stop := errors.New("stop")
	for _, format := range []excel.Format{excel.CSV, excel.XLSX} {
		header := []string{"a"}
		source := func(yield func(excel.Row, error) bool) { yield(nil, stop) }
		if err := excel.Write(t.Context(), io.Discard, format, header, source); !errors.Is(err, stop) {
			t.Errorf("source: %v", err)
		}
		if err := excel.Write(t.Context(), failedWriter{stop}, format, header, rows()); !errors.Is(err, stop) {
			t.Errorf("output: %v", err)
		}
		data := encode(t, format, header, excel.Row{1}, excel.Row{2})
		count := 0
		visit := func(excel.Record) error { count++; return stop }
		err := excel.Read(t.Context(), bytes.NewReader(data), int64(len(data)), format, excel.ReadOptions{}, visit)
		if !errors.Is(err, stop) || count != 1 {
			t.Errorf("callback: %d %v", count, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := excel.Write(ctx, io.Discard, format, header, rows()); !errors.Is(err, context.Canceled) {
			t.Errorf("write: %v", err)
		}
		err = excel.Read(ctx, bytes.NewReader(data), int64(len(data)), format, excel.ReadOptions{}, visit)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("read: %v", err)
		}
	}
}

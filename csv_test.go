package excel_test

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
)

func TestCSVRejectsShortSource(t *testing.T) {
	const input = "sku,price\n1,123\n2,456\n"
	for _, end := range []int{0, 1, 2, 10, 14, 16, 20, len(input) - 1} {
		var records []excel.Record
		err := excel.Read(t.Context(), strings.NewReader(input[:end]), int64(len(input)), excel.CSV,
			excel.ReadOptions{}, func(r excel.Record) error {
				records = append(records, r)
				return nil
			})
		if !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, excel.ErrInvalid) {
			t.Errorf("source cut at byte %d: %v", end, err)
		}
		for _, record := range records {
			if !slices.Equal(record.Values, []string{"1", "123"}) {
				t.Errorf("source cut at byte %d sent an incomplete row: %+v", end, record)
			}
		}
	}
}

type csvSourceError struct{ cause error }

func (r csvSourceError) ReadAt(p []byte, _ int64) (int, error) {
	return copy(p, "ab"), r.cause
}

func TestCSVSourceBoundaries(t *testing.T) {
	cause := errors.New("storage error")
	err := excel.Read(t.Context(), csvSourceError{cause}, 5, excel.CSV, excel.ReadOptions{}, func(excel.Record) error {
		t.Fatal("unexpected record")
		return nil
	})
	if !errors.Is(err, cause) {
		t.Fatalf("source error lost during BOM check: %v", err)
	}
	for _, input := range []string{"a\n123", "\ufeffa\n123\n", "a\n" + strings.Repeat("x", 4093) + "123"} {
		records, err := decode(t, excel.CSV, []byte(input), excel.ReadOptions{Headers: []string{"a"}})
		if err != nil || len(records) != 1 || !strings.HasSuffix(records[0].Values[0], "123") {
			t.Fatalf("incorrect final record for %d input bytes: %v, %v", len(input), records, err)
		}
	}
}

func TestCSVHeaderIdentity(t *testing.T) {
	for _, header := range [][]string{
		{"\ufeffid", "id"}, {"x\r\ny", "x\ny"}, {"id", "=cost"}, {" +amount"}, {"\tname"},
	} {
		var dest bytes.Buffer
		err := excel.Write(t.Context(), &dest, excel.CSV, header, rows())
		if !errors.Is(err, excel.ErrInvalid) || dest.Len() != 0 {
			t.Errorf("unstable CSV header %q: %v, %q", header, err, dest.Bytes())
		}
		data := encode(t, excel.XLSX, header)
		if _, err := decode(t, excel.XLSX, data, excel.ReadOptions{Headers: header}); err != nil {
			t.Errorf("XLSX header %q: %v", header, err)
		}
	}
	header := []string{"id", "x\ny", "\ufeffid", "qty, units", "quoted \"name\""}
	data := encode(t, excel.CSV, header)
	if _, err := decode(t, excel.CSV, data, excel.ReadOptions{Headers: header}); err != nil {
		t.Fatalf("unchanged header: %v", err)
	}
}

package excel_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
)

const (
	offsetDate = "2026-01-01T23:59:59.999-05:00"
	utcDate    = "2026-01-01T23:59:59.123Z"
)

func datedSheet(t *testing.T) []byte {
	t.Helper()
	xml := `<worksheet><sheetData>
		<row><c t="str"><v>id</v></c><c t="str"><v>start</v></c><c t="str"><v>end</v></c></row>
		<row><c><v>1</v></c></row>
		<row r="5"><c r="B5" t="d"><v>2026-01-01T23:59:59.999<![CDATA[-05:00]]></v></c>
		<c t="d"><v>2026-01-01T23:59:59.123Z</v></c></row>
		<row/>
		<row><c><v>2</v></c><c t="d"><v/></c><c t="d"><f>TODAY()</f><v>2026-01-02</v></c></row>
		<row><c s="1"><v>45678.125001</v></c><c t="d"><v>2026-01-02T17:38:53.123456789+05:00</v></c></row>
		<row><c><v>3</v></c></row>` + sheetEnd
	return workbook(t, map[string]string{
		sheetPath:       xml,
		bookLinks:       links(rowTarget + `<Relationship Id="styles" Type="x/styles" Target="styles.xml"/>`),
		"xl/styles.xml": `<styleSheet><cellXfs count="2"><xf numFmtId="0"/><xf numFmtId="22"/></cellXfs></styleSheet>`,
	})
}

func TestXLSXDatesPreserveSource(t *testing.T) {
	var validated []string
	options := excel.ReadOptions{Validate: func(key, value string) error {
		if key == "start" && value != "" {
			validated = append(validated, value)
		}
		return nil
	}}
	got, err := decode(t, excel.XLSX, datedSheet(t), options)
	if err != nil {
		t.Fatal(err)
	}
	const precise = "2026-01-02T17:38:53.123456789+05:00"
	want := [][]string{
		{"1", "", ""},
		{"", offsetDate, utcDate},
		{"2", "", "2026-01-02"},
		{"2025-01-21 03:00:00.086", precise, ""},
		{"3", "", ""},
	}
	if len(got) != len(want) || !slices.Equal(validated, []string{offsetDate, precise}) {
		t.Fatalf("rows=%+v, validated=%v", got, validated)
	}
	numbers := []int{2, 5, 7, 8, 9}
	for i, record := range got {
		if record.Number != numbers[i] || !slices.Equal(record.Values, want[i]) {
			t.Errorf("record %d: %+v, want %v", i, record, want[i])
		}
	}
}

func TestXLSXDateInterruptions(t *testing.T) {
	data := datedSheet(t)
	stop := errors.New("stop reading")
	for _, cancelAtVisit := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		err := excel.Read(ctx, bytes.NewReader(data), int64(len(data)), excel.XLSX, excel.ReadOptions{}, func(excel.Record) error {
			calls++
			if cancelAtVisit {
				cancel()
				return nil
			}
			return stop
		})
		cancel()
		want := stop
		if cancelAtVisit {
			want = context.Canceled
		}
		if calls != 1 || !errors.Is(err, want) {
			t.Fatalf("calls=%d, err=%v", calls, err)
		}
	}
}

func TestCallbackPanicIdentity(t *testing.T) {
	for _, format := range []excel.Format{excel.CSV, excel.XLSX} {
		data := datedSheet(t)
		if format == excel.CSV {
			data = encode(t, format, []string{"id"}, excel.Row{1})
		}
		for _, callback := range []string{"validate", "visit"} {
			t.Run(string(format)+"/"+callback, func(t *testing.T) {
				failure := &struct{ message string }{"application failure"}
				options := excel.ReadOptions{}
				if callback == "validate" {
					options.Validate = func(string, string) error { panic(failure) }
				}
				defer func() {
					if value := recover(); value != failure {
						t.Errorf("wrong panic: %v", value)
					}
				}()
				err := excel.Read(t.Context(), bytes.NewReader(data), int64(len(data)), format, options, func(excel.Record) error {
					if callback == "visit" {
						panic(failure)
					}
					return nil
				})
				t.Errorf("callback panic swallowed: %v", err)
			})
		}
	}
}

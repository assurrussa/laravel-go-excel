package excel_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"math"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
)

const (
	bookLinks  = "xl/_rels/workbook.xml.rels"
	rootLinks  = "_rels/.rels"
	sheetPath  = "xl/worksheets/sheet1.xml"
	sheetStart = `<worksheet><sheetData><row r="1"><c t="inlineStr"><is><t>id</t></is></c></row>`
	sheetEnd   = `</sheetData></worksheet>`
	bookTarget = `<Relationship Id="book" Type="x/officeDocument" Target="/xl/workbook.xml"/>`
	rowTarget  = `<Relationship Id="rows" Type="x/worksheet" Target="worksheets/sheet1.xml"/>`
	textTarget = `<Relationship Id="txt" Type="x/sharedStrings" Target="/xl/strings.xml"/>`
)

func links(s string) string { return "<Relationships>" + s + "</Relationships>" }

func workbook(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	files := map[string]string{
		"[Content_Types].xml": "<Types/>",
		rootLinks:             links(bookTarget),
		"xl/workbook.xml":     `<workbook xmlns:r="relationships"><sheets><sheet name="Data" r:id="rows"/></sheets></workbook>`,
		bookLinks:             links(rowTarget),
		sheetPath:             sheetStart + `<row r="2"><c><v>123</v></c></row>` + sheetEnd,
	}
	for k, v := range parts {
		files[k] = v
	}
	var data bytes.Buffer
	writer := zip.NewWriter(&data)
	for name, value := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(entry, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestNumericIDs(t *testing.T) {
	for _, number := range []string{"9007199254740993", "-1000000000000000", "1E16", "NaN"} {
		xml := sheetStart + `<row r="2"><c><v>` + number + `</v></c></row>` + sheetEnd
		data := workbook(t, map[string]string{sheetPath: xml})
		if got, err := decode(t, excel.XLSX, data, excel.ReadOptions{}); !errors.Is(err, excel.ErrInvalid) || len(got) > 0 {
			t.Errorf("number %q accepted: %v %v", number, got, err)
		}
	}
	xml := sheetStart + `<row r="2"><c t="str"><v>9007199254740993</v></c></row>` + sheetEnd
	data := workbook(t, map[string]string{sheetPath: xml})
	got, err := decode(t, excel.XLSX, data, excel.ReadOptions{})
	if err != nil || len(got) != 1 || got[0].Values[0] != "9007199254740993" {
		t.Errorf("text ID: %v %v", got, err)
	}
}

func TestLargeXLSXNumbers(t *testing.T) {
	for _, v := range []float64{1e15, -1e15, 1.1e18} {
		err := excel.Write(t.Context(), io.Discard, excel.XLSX, []string{"n"}, rows(excel.Row{v}))
		if !errors.Is(err, excel.ErrInvalid) {
			t.Fatalf("unsafe float %v: %v", v, err)
		}
	}
	numbers := excel.Row{999999999999999.0, uint64(math.MaxUint64), int64(math.MinInt64)}
	data := encode(t, excel.XLSX, []string{"n", "id", "big"}, numbers)
	got, err := decode(t, excel.XLSX, data, excel.ReadOptions{})
	if err != nil || len(got) != 1 {
		t.Fatalf("valid numbers: %v, %v", got, err)
	}
	if strings.Join(got[0].Values, ",") != "999999999999999,18446744073709551615,-9223372036854775808" {
		t.Fatalf("numbers changed: %v", got)
	}
}

func TestInvalidXMLText(t *testing.T) {
	for _, text := range []string{"x\x00y", "\u0001", "\ufffe", "\uffff"} {
		err := excel.Write(t.Context(), io.Discard, excel.XLSX, []string{"id"}, rows(excel.Row{text}))
		if !errors.Is(err, excel.ErrInvalid) {
			t.Fatalf("invalid text %q: %v", text, err)
		}
	}
}

func TestWorksheetStructure(t *testing.T) {
	cases := []struct {
		name, input string
		want        error
	}{
		{"repeated", sheetStart + `<row r="1"><c><v>2</v></c></row>` + sheetEnd, excel.ErrInvalid},
		{"decreasing", sheetStart + `<row r="3"/><row r="2"/>` + sheetEnd, excel.ErrInvalid},
		{"over-limit", sheetStart + `<row r="3"/><row/>` + sheetEnd, excel.ErrLimit},
		{"partial-row", sheetStart + "<row><c><v>3</v></c>", excel.ErrInvalid},
		{"partial-sheet", sheetStart + "<row><c><v>3</v></c></row>", excel.ErrInvalid},
		{"missing-end", sheetStart + "</sheetData>", excel.ErrInvalid},
		{"multiple-roots", sheetStart + sheetEnd + "<worksheet/>", excel.ErrInvalid},
		{"wrong-end", sheetStart + "</worksheet>", excel.ErrInvalid},
		{"misplaced-cell", sheetStart + "<c><v>22</v></c>" + sheetEnd, excel.ErrInvalid},
		{"too-deep", sheetStart + strings.Repeat("<x>", 70) + strings.Repeat("</x>", 70) + sheetEnd, excel.ErrLimit},
		{"large-token", sheetStart + "<!--" + strings.Repeat("x", 300<<10) + "-->" + sheetEnd, excel.ErrLimit},
	}
	options := excel.ReadOptions{Limits: excel.Limits{MaxRows: 3}}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := workbook(t, map[string]string{sheetPath: tc.input})
			if got, err := decode(t, excel.XLSX, data, options); !errors.Is(err, tc.want) || len(got) > 0 {
				t.Errorf("got %v, %v", got, err)
			}
		})
	}
}

func TestPartResolution(t *testing.T) {
	invalid := []map[string]string{
		{rootLinks: links(bookTarget + strings.Replace(bookTarget, "book\"", "x\"", 1))},
		{rootLinks: links(strings.Replace(bookTarget, "/>", ` TargetMode="External"/>`, 1))},
		{rootLinks: links(strings.Replace(bookTarget, "x/officeDocument", "officeDocument", 1))},
		{bookLinks: links(rowTarget + strings.Replace(textTarget, "txt", "rows", 1))},
		{bookLinks: links(rowTarget + textTarget + strings.Replace(textTarget, "txt", "extra", 1))},
		{bookLinks: links(rowTarget + strings.Replace(textTarget, "/>", ` TargetMode="External"/>`, 1))},
		{"xl/../trick.xml": "<x/>"},
	}
	for i, parts := range invalid {
		parts["xl/strings.xml"] = "<sst/>"
		if _, err := decode(t, excel.XLSX, workbook(t, parts), excel.ReadOptions{}); !errors.Is(err, excel.ErrInvalid) {
			t.Errorf("accepted ambiguous relationship %d: %v", i, err)
		}
	}
	for _, target := range []string{"../../bad", "//server/file", "/../bad", "https://a/b", "%2E%2E/file", `xl\foo`} {
		rel := strings.Replace(textTarget, "/xl/strings.xml", target, 1)
		data := workbook(t, map[string]string{bookLinks: links(rowTarget + rel)})
		if _, err := decode(t, excel.XLSX, data, excel.ReadOptions{}); !errors.Is(err, excel.ErrInvalid) {
			t.Errorf("accepted invalid target %q: %v", target, err)
		}
	}
	for _, target := range []string{"/xl/strings.xml", "strings.xml", "a/../strings.xml", "../xl/strings.xml"} {
		rel := strings.Replace(textTarget, "/xl/strings.xml", target, 1)
		data := workbook(t, map[string]string{bookLinks: links(rowTarget + rel), "xl/strings.xml": "<sst/>"})
		options := excel.ReadOptions{Limits: excel.Limits{MaxSharedStringsBytes: 5}}
		if _, err := decode(t, excel.XLSX, data, options); !errors.Is(err, excel.ErrLimit) {
			t.Errorf("target %q bypassed shared strings limit: %v", target, err)
		}
	}
}

func TestWorksheetCellIntegrity(t *testing.T) {
	for name, values := range map[string]string{
		"duplicate":          `<c r="A2"><v>1</v></c><c r="A2"><v>9</v></c>`,
		"implicit-duplicate": `<c><v>1</v></c><c r="A2"><v>9</v></c>`,
		"decreasing":         `<c r="B2"/><c r="A2"><v>9</v></c>`,
		"wrong-row":          `<c r="A5"><v>15</v></c>`,
		"repeated-reference": `<c r="A2" r="A2"><v>4</v></c>`,
		"repeated-type":      `<c t="str" t="b"><v>1</v></c>`,
		"repeated-style":     `<c s="1" s="2"><v>2</v></c>`,
		"invalid-style":      `<c s="-1"><v>2</v></c>`,
		"invalid-type":       `<c t="invalid"><v>1</v></c>`,
		"duplicate-value":    `<c><v>1</v><v>9</v></c>`,
		"conflicting-value":  `<c t="inlineStr"><is><t>one</t></is><v>9</v></c>`,
		"duplicate-formula":  `<c><f>1</f><f>2</f><v>2</v></c>`,
		"nested-value":       `<c><v>1<v>2</v></v></c>`,
		"invalid-bool":       `<c t="b"><v>not valid</v></c>`,
	} {
		t.Run(name, func(t *testing.T) {
			xml := sheetStart + `<row r="2">` + values + "</row>" + sheetEnd
			rows, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), excel.ReadOptions{})
			if !errors.Is(err, excel.ErrInvalid) || len(rows) > 0 {
				t.Errorf("accepted malformed cells: %v %v", rows, err)
			}
		})
	}
}

func TestWorksheetSparseCells(t *testing.T) {
	xml := `<worksheet><sheetData>
        <row><c t="str"><v>id</v></c><c t="str"><v>skip</v></c><c t="str"><v>flag</v></c><c t="str"><v>n</v></c></row>
        <row r="7"><c r="A7" t="inlineStr"><is><r><t>ab</t></r><r><t>cd</t></r></is></c>
        <c r="C7" t="b"><v>1</v></c><c><f>2+3</f><v>5</v></c></row>
        <row><c r="A8" t="b"><v>false</v></c></row>
    </sheetData><extLst><ext><f>FOO</f></ext></extLst></worksheet>`
	rows, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), excel.ReadOptions{})
	if err != nil || len(rows) != 2 || rows[0].Number != 7 || rows[1].Number != 8 ||
		strings.Join(rows[0].Values, ",") != "abcd,,TRUE,5" || strings.Join(rows[1].Values, ",") != "FALSE,,," {
		t.Errorf("sparse rows changed: %v %v", rows, err)
	}
}

func TestWorksheetMetadata(t *testing.T) {
	for _, parts := range []map[string]string{
		{bookLinks: links("<inner>" + rowTarget + "</inner>")},
		{bookLinks: links(rowTarget + textTarget), "xl/strings.xml": "<sst><si><si><t>v</t></si></si></sst>"},
		{sheetPath: sheetStart + "</sheetData><sheetData>" + sheetEnd},
	} {
		if _, err := decode(t, excel.XLSX, workbook(t, parts), excel.ReadOptions{}); !errors.Is(err, excel.ErrInvalid) {
			t.Errorf("expected invalid workbook parts, got %v", err)
		}
	}
	xml := sheetStart + `<row><c/><c/><c/></row>` + sheetEnd
	opts := excel.ReadOptions{Limits: excel.Limits{MaxCells: 3}}
	if _, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), opts); !errors.Is(err, excel.ErrLimit) {
		t.Errorf("expected cell limit, got %v", err)
	}
}

package excel_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
)

// Generated with XlsxWriter 3.2.9, writing one string per row with
// write_string. The inline fixture uses constant_memory=True.
func TestXStringExternalWorkbooks(t *testing.T) {
	const header = "field_x0041_"
	want := []string{"order_x000D_42", "_x005F_x0041_", "a\rb\n\tc", "_xABcd_ & 中文🙂"}
	for _, name := range []string{"shared", "inline"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile("testdata/" + name + ".xlsx")
			if err != nil {
				t.Fatal(err)
			}
			var validated []string
			opts := excel.ReadOptions{Headers: []string{header}, Validate: func(key, value string) error {
				if key != header {
					t.Errorf("validation header %q", key)
				}
				validated = append(validated, value)
				return nil
			}}
			got, err := decode(t, excel.XLSX, data, opts)
			if err != nil || !slices.Equal(validated, want) || len(got) != len(want) {
				t.Fatalf("rows %d, validated %q, error %v", len(got), validated, err)
			}
			for i, row := range got {
				if row.Headers[0] != header || row.Values[0] != want[i] {
					t.Fatalf("row %d: %+v", i+2, row)
				}
			}
		})
	}
}

func TestXStringOutputXML(t *testing.T) {
	const header = "field_x0041_"
	data := encode(t, excel.XLSX, []string{header}, excel.Row{"order_x000D_42"}, excel.Row{"a\rb"},
		excel.Row{"_x005F_x0041_"}, excel.Row{"_xABcd_ & <value>"})
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	xml, err := fs.ReadFile(z, sheetPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"field_x005F_x0041_", "order_x005F_x000D_42", "a_x000D_b",
		"_x005F_x005F_x0041_", "_x005F_xABcd_ &amp; &lt;value&gt;",
	} {
		if !bytes.Contains(xml, []byte(">"+text+"</t>")) {
			t.Errorf("missing XLSX text %q", text)
		}
	}
}

func TestXStringSinglePass(t *testing.T) {
	values := []string{
		"_x0041_", "_x005F_", "_x005F_x0041_", "_x0041_x0042_", "_x000D__x000D_",
		"_X0041_", "_x01_ _xGHIJ_ _x12345_", "foo_x0041\r", "a\rb\nc\td", "_xD800_", "_x0000_", "a_x000d_",
	}
	for _, format := range []excel.Format{excel.XLSX, excel.CSV} {
		row := make(excel.Row, len(values))
		for i := range values {
			row[i] = values[i]
		}
		data := encode(t, format, values, row)
		got, err := decode(t, format, data, excel.ReadOptions{Headers: values})
		if err != nil || len(got) != 1 || !slices.Equal(got[0].Values, values) {
			t.Fatalf("%s: got %+v, %v", format, got, err)
		}
	}
}

func TestXStringDecoding(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"_x0041__x000d_", "A\r"},
		{"_x005f_x0041_", "_x0041_"},
		{"_xD83D__xDE42_", "🙂"},
		{"_x0001_", "\x01"},
		{"_X0041_", "_X0041_"},
		{"_x00gz_", "_x00gz_"},
	} {
		xml := sheetStart + `<row><c t="str"><f>TEXT(A1)</f><v>` + tc.raw + "</v></c></row>" + sheetEnd
		got, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), excel.ReadOptions{})
		if err != nil || len(got) != 1 || got[0].Values[0] != tc.want {
			t.Errorf("cached string %q: got %+v, %v", tc.raw, got, err)
		}
	}
}

func TestXStringLimits(t *testing.T) {
	opts := excel.ReadOptions{Limits: excel.Limits{MaxCellChars: 2}}
	for _, tc := range []struct{ raw, want string }{
		{"_x0041__x0042_", "AB"},
		{"_xD83D__xDE42__xD83D__xDE42_", "🙂🙂"},
	} {
		xml := sheetStart + `<row><c t="str"><v>` + tc.raw + "</v></c></row>" + sheetEnd
		got, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), opts)
		if err != nil || len(got) != 1 || got[0].Values[0] != tc.want {
			t.Fatalf("valid encoded text %q: %+v %v", tc.raw, got, err)
		}
	}
	data := encode(t, excel.XLSX, []string{"id"}, excel.Row{"\r\r"}, excel.Row{"\r\r\r"})
	got, err := decode(t, excel.XLSX, data, opts)
	if !errors.Is(err, excel.ErrLimit) || len(got) != 1 || got[0].Values[0] != "\r\r" {
		t.Fatalf("overlong decoded cell: %v", err)
	}
	atLimit := strings.Repeat("a", 32767-13) + "_x0041_"
	_ = encode(t, excel.XLSX, []string{"id"}, excel.Row{atLimit})
	var out bytes.Buffer
	err = excel.Write(t.Context(), &out, excel.XLSX, []string{"id"}, rows(excel.Row{atLimit + "a"}))
	if !errors.Is(err, excel.ErrLimit) {
		t.Fatalf("encoded cell beyond writer limit: %v", err)
	}
}

func TestXStringDuplicateHeader(t *testing.T) {
	xml := `<worksheet><sheetData><row><c t="str"><v>A</v></c><c t="str"><v>_x0041_</v></c></row>` + sheetEnd
	_, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), excel.ReadOptions{})
	if !errors.Is(err, excel.ErrInvalid) || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate header after decoding: %v", err)
	}
}

func TestXStringInvalid(t *testing.T) {
	for _, text := range []string{"_xD800_", "_xDDDD_", "_xD800__x0041_", "_x000D_"} {
		xml := sheetStart + `<row><c t="str"><f>TEXT(A1)</f><v>` + text + "</v></c></row>" + sheetEnd
		got, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), excel.ReadOptions{})
		if !errors.Is(err, excel.ErrInvalid) || len(got) != 0 || !strings.Contains(err.Error(), "row 2, column 1") {
			t.Errorf("invalid cached text %q: %+v %v", text, got, err)
		}
	}
}

func TestXStringRichText(t *testing.T) {
	const runs = `<r><t>_x00</t></r><r><t>41_</t></r><rPh><t>kana</t></rPh>` +
		`<r><t>_x0<![CDATA[042]]>_</t></r><r><t>_x005F_x000D_</t></r>`
	const plain = `<r><t>_xD8</t></r><r><t>00_</t></r>`
	const want = "_x0041_B_x000D_"
	xml := sheetStart + `<row><c t="s"><v>1</v></c></row><row><c t="inlineStr"><is>` + runs +
		`</is></c></row><row><c t="s"><v>0</v></c></row><row><c t="s"><v>1</v></c></row>` + sheetEnd
	data := workbook(t, map[string]string{
		bookLinks:        links(rowTarget + textTarget),
		sheetPath:        xml,
		"xl/strings.xml": "<sst><si>" + plain + "</si><si>" + runs + "</si></sst>",
	})
	got, err := decode(t, excel.XLSX, data, excel.ReadOptions{})
	if err != nil || len(got) != 4 {
		t.Fatalf("rich text: %+v %v", got, err)
	}
	for i, text := range []string{want, want, "_xD800_", want} {
		if got[i].Values[0] != text {
			t.Errorf("row %d: %q, want %q", i+2, got[i].Values[0], text)
		}
	}
}

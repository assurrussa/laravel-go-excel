package excel_test

import (
	"errors"
	"strings"
	"testing"

	excel "github.com/assurrussa/laravel-go-excel"
)

func TestFormulaRequiresCachedResult(t *testing.T) {
	for _, cell := range []string{
		`<c r="B7"><f>1+1</f></c>`,
		`<c r="B7"><f>1+1</f><v/></c>`,
		`<c r="B7"><f>1+1</f><v>  <![CDATA[ ]]></v></c>`,
		`<c r="B7" t="str"><f>CONCAT(A1,A2)</f><v></v></c>`,
		`<c><v>10</v></c><c><f>1+1</f></c>`,
	} {
		// A bad formula after a valid row must fail the preflight before
		// the application can consume any part of the worksheet.
		xml := sheetStart + `<row><c><v>5</v></c></row><row r="7">` + cell + "</row>" + sheetEnd
		got, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), excel.ReadOptions{})
		if !errors.Is(err, excel.ErrInvalid) || !strings.Contains(err.Error(), "row 7, column 2") || len(got) != 0 {
			t.Errorf("formula %s: records=%v error=%v", cell, got, err)
		}
	}
}

func TestWorksheetInvalidDecimal(t *testing.T) {
	invalid := []string{"1_2", "0x1p10", "1e-399", "-.2E-900", "1.e", "1.2.3", "0e", "1e999", "NaN", "Inf", "1<!-- -->_2"}
	for _, value := range invalid {
		for _, start := range []string{"<c>", `<c t="n">`, "<c><f>1+1</f>"} {
			xml := sheetStart + "<row>" + start + "<v>" + value + "</v></c></row>" + sheetEnd
			got, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), excel.ReadOptions{})
			if !errors.Is(err, excel.ErrInvalid) || !strings.Contains(err.Error(), "row 2, column 1") || len(got) != 0 {
				t.Errorf("number %q (%s): records=%v error=%v", value, start, got, err)
			}
		}
	}
}

func TestWorksheetFormulaResultsAndDecimals(t *testing.T) {
	xml := sheetStart + `
		<row><c><f>1-1</f><v>0</v></c></row>
		<row><c t="b"><f>1=2</f><v>false</v></c></row>
		<row><c t="str"><f>CONCAT(A1,A2)</f><v>done</v></c></row>
		<row><c><f>1/2</f><v>+5<![CDATA[e-1]]></v></c></row>
		<row><c><v>  -.5  </v></c></row>
		<row><c><v>1.</v></c></row>
		<row><c><v>0.00E-399</v></c></row>
		<row><c><v>100E+2</v></c></row>
		<row><c t="str"><v>1_2</v></c></row>
		<row><c><v/></c></row>` + sheetEnd
	got, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), excel.ReadOptions{})
	want := []string{"0", "FALSE", "done", "0.5", "-0.5", "1", "0", "10000", "1_2"}
	if err != nil || len(got) != len(want) {
		t.Fatalf("valid rows: %v %v", got, err)
	}
	for i, expected := range want {
		if got[i].Values[0] != expected {
			t.Fatalf("row %d: got %q, want %q", i+2, got[i].Values[0], expected)
		}
	}
}

func TestWorksheetSplitValueLimit(t *testing.T) {
	xml := sheetStart + `<row><c><v>1234<!-- -->5678<![CDATA[9]]></v></c></row>` + sheetEnd
	options := excel.ReadOptions{Limits: excel.Limits{MaxCellChars: 2}}
	got, err := decode(t, excel.XLSX, workbook(t, map[string]string{sheetPath: xml}), options)
	if !errors.Is(err, excel.ErrLimit) || len(got) != 0 {
		t.Fatalf("split value over budget: %v %v", got, err)
	}
}

package excel

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"math"
	"strconv"
)

const (
	inlineString = "inlineStr"
	stringResult = "str"
)

// sheetio selects the last value at a coordinate. Check positions and scalar
// values first so ambiguous cells cannot silently change an imported record.
type worksheetCheck struct {
	limits                          Limits
	row, column, cells              int
	sheetData, hasValue, hasFormula bool
	hasOriginal                     bool
	original                        string
	shared                          map[int]string
	runs                            textRuns
	kind                            string
	value                           []byte
}

func (w *worksheetCheck) inspect(token xml.Token, parent string) error {
	if w.kind == inlineString {
		if err := w.runs.inspect(token, parent, w.limits.MaxCellChars); err != nil {
			return fmt.Errorf("row %d, column %d: %w", w.row, w.column, err)
		}
	}
	switch elem := token.(type) {
	case xml.StartElement:
		return w.start(elem, parent)
	case xml.CharData:
		if parent == "v" && w.kind != "" {
			// Only string results can carry two UTF-16 escapes per rune.
			budget := 4 * w.limits.MaxCellChars
			if w.kind == stringResult {
				budget = 2 * xUnit * w.limits.MaxCellChars
			}
			if len(elem) > budget-len(w.value) {
				return fmt.Errorf("%w: cell at row %d, column %d", ErrLimit, w.row, w.column)
			}
			w.value = append(w.value, elem...)
		}
	case xml.EndElement:
		if elem.Name.Local == "c" {
			return w.finishCell()
		}
	}
	return nil
}

func (w *worksheetCheck) finishCell() error {
	kind := w.kind
	w.kind = ""
	text, err := w.originalText(kind)
	if err != nil {
		return fmt.Errorf("row %d, column %d: %w", w.row, w.column, err)
	}
	w.original = text
	value := bytes.TrimSpace(w.value)
	if text != "" {
		w.hasOriginal = true
		if w.hasFormula {
			value = bytes.TrimSpace([]byte(text))
		}
	}
	if w.hasFormula && len(value) == 0 {
		return fmt.Errorf("%w: missing formula result at row %d, column %d", ErrInvalid, w.row, w.column)
	}
	switch kind {
	case "b":
		if w.hasValue {
			switch string(value) {
			case "0", "1", "true", "false":
			default:
				return fmt.Errorf("%w: invalid boolean at row %d, column %d", ErrInvalid, w.row, w.column)
			}
		}
	case "n":
		if len(value) != 0 && !validDecimal(value) {
			return fmt.Errorf("%w: invalid number at row %d, column %d", ErrInvalid, w.row, w.column)
		}
	}
	return nil
}

// Preserve values that sheetio would normalize or leave escaped.
func (w *worksheetCheck) originalText(kind string) (string, error) {
	switch kind {
	case "d":
		return string(w.value), nil
	case stringResult:
		if bytes.Contains(w.value, []byte("_x")) {
			return decodeXString(string(w.value))
		}
	case inlineString:
		if w.runs.changed {
			return string(w.runs.value), nil
		}
	case "s":
		if len(w.shared) != 0 {
			if n, err := strconv.Atoi(string(bytes.TrimSpace(w.value))); err == nil {
				return w.shared[n], nil
			}
		}
	}
	return "", nil
}

// ParseFloat also accepts Go literals. Restrict its alphabet to decimal
// notation, and reject nonzero significands silently rounded down to zero.
func validDecimal(value []byte) bool {
	nonzero, exponent := false, false
	for _, c := range value {
		switch {
		case c >= '0' && c <= '9':
			if !exponent && c != '0' {
				nonzero = true
			}
		case c == 'e' || c == 'E':
			exponent = true
		case c == '.' || c == '+' || c == '-':
		default:
			return false
		}
	}
	n, err := strconv.ParseFloat(string(value), 64)
	return err == nil && math.Abs(n) < 1e15 && (n != 0 || !nonzero)
}

func (w *worksheetCheck) start(el xml.StartElement, parent string) error {
	if w.kind != "" && parent == "v" {
		return fmt.Errorf("%w: nested cell value", ErrInvalid)
	}
	switch el.Name.Local {
	case "sheetData":
		if w.sheetData || parent != "worksheet" {
			return fmt.Errorf("%w: unexpected sheet data", ErrInvalid)
		}
		w.sheetData = true
	case "row":
		if parent != "sheetData" {
			return fmt.Errorf("%w: unexpected worksheet row", ErrInvalid)
		}
		return w.startRow(el)
	case "c":
		if parent != "row" {
			return fmt.Errorf("%w: cell outside row", ErrInvalid)
		}
		return w.startCell(el)
	case "v", "is":
		if w.kind == "" {
			return nil
		}
		if parent != "c" || w.hasValue || (el.Name.Local == "is") != (w.kind == inlineString) {
			return fmt.Errorf("%w: ambiguous cell value", ErrInvalid)
		}
		w.hasValue = true
	case "f":
		if w.kind == "" {
			return nil // Extensions can contain formulas outside the data grid.
		}
		if parent != "c" || w.hasFormula || w.hasValue || w.kind == inlineString {
			return fmt.Errorf("%w: ambiguous cell formula", ErrInvalid)
		}
		w.hasFormula = true
	}
	return nil
}

func (w *worksheetCheck) startRow(el xml.StartElement) error {
	current := w.row + 1
	explicit := false
	for _, attr := range el.Attr {
		if attr.Name.Local != "r" {
			continue
		}
		number, err := strconv.Atoi(attr.Value)
		if err != nil || explicit {
			return fmt.Errorf("%w: invalid row number", ErrInvalid)
		}
		current, explicit = number, true
	}
	if current <= w.row {
		return fmt.Errorf("%w: worksheet rows must be increasing", ErrInvalid)
	}
	if current > w.limits.MaxRows {
		return fmt.Errorf("%w: rows", ErrLimit)
	}
	w.row, w.column = current, 0
	return nil
}

func (w *worksheetCheck) startCell(el xml.StartElement) error {
	column, kind := w.column+1, ""
	explicit, styled := false, false
	for _, attr := range el.Attr {
		switch attr.Name.Local {
		case "r":
			n, ok := cellColumn(attr.Value, w.row)
			if explicit || !ok || n <= w.column {
				return fmt.Errorf("%w: ambiguous cell coordinate on row %d", ErrInvalid, w.row)
			}
			column, explicit = n, true
		case "s":
			_, err := strconv.ParseUint(attr.Value, 10, 32)
			if err != nil || styled {
				return fmt.Errorf("%w: invalid cell style", ErrInvalid)
			}
			styled = true
		case "t":
			if kind != "" {
				return fmt.Errorf("%w: duplicate cell type", ErrInvalid)
			}
			switch attr.Value {
			case "n", "s", inlineString, stringResult, "d", "b", "e":
				kind = attr.Value
			default:
				return fmt.Errorf("%w: unknown cell type", ErrInvalid)
			}
		}
	}
	w.cells++
	if column > w.limits.MaxColumns || w.cells > w.limits.MaxCells {
		return fmt.Errorf("%w: worksheet cell budget", ErrLimit)
	}
	if kind == "" {
		kind = "n"
	}
	if kind == inlineString {
		w.runs.reset()
	}
	w.column, w.kind = column, kind
	w.value = w.value[:0]
	w.hasValue, w.hasFormula = false, false
	return nil
}

// The worksheet format permits missing coordinates. An explicit A1 reference
// must name the surrounding row, including gaps between worksheet rows.
func cellColumn(ref string, row int) (int, bool) {
	i, column := 0, 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		if i >= 3 {
			return 0, false
		}
		column = column*26 + int(ref[i]-'A'+1)
		i++
	}
	if i == 0 || i == len(ref) || ref[i] < '1' || ref[i] > '9' {
		return 0, false
	}
	number, err := strconv.Atoi(ref[i:])
	return column, err == nil && number == row
}

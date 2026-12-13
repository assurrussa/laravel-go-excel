package excel

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"unicode/utf8"
)

// A rich string is a sequence of independently escaped <t> elements.
// Character data within one <t> may itself span several XML tokens.
type textRuns struct {
	value           []byte
	start           int
	active, changed bool
}

func (r *textRuns) reset() {
	*r = textRuns{value: r.value[:0]}
}

func (r *textRuns) inspect(token xml.Token, parent string, limit int) error {
	switch el := token.(type) {
	case xml.StartElement:
		if el.Name.Local == "t" {
			r.active = parent == "si" || parent == "is" || parent == "r"
			r.start = len(r.value)
		}
	case xml.CharData:
		if r.active && parent == "t" {
			if len(el) > 2*xUnit*limit-len(r.value) {
				return fmt.Errorf("%w: XLSX text", ErrLimit)
			}
			r.value = append(r.value, el...)
		}
	case xml.EndElement:
		if !r.active || el.Name.Local != "t" {
			return nil
		}
		r.active = false
		raw := r.value[r.start:]
		if !bytes.Contains(raw, []byte("_x")) {
			return nil
		}
		text, err := decodeXString(string(raw))
		if err != nil {
			return err
		}
		if len(text) != len(raw) {
			r.changed = true
			r.value = append(r.value[:r.start], text...)
		}
	}
	return nil
}

// sheetio retains the original shared strings. Keep only replacements,
// indexed by the position of each <si>, so repeated references reuse text.
func (check *xmlCheck) sharedStrings(l Limits) inspectToken {
	var runs textRuns
	index := 0
	return func(token xml.Token, parent string) error {
		switch el := token.(type) {
		case xml.StartElement:
			if el.Name.Local == "si" {
				if parent != "sst" {
					return fmt.Errorf("%w: misplaced shared string", ErrInvalid)
				}
				runs.reset()
			}
		case xml.EndElement:
			if el.Name.Local == "si" {
				if index >= l.MaxCells || utf8.RuneCount(runs.value) > l.MaxCellChars {
					return fmt.Errorf("%w: shared string %d", ErrLimit, index)
				}
				if runs.changed {
					if check.shared == nil {
						check.shared = make(map[int]string)
					}
					check.shared[index] = string(runs.value)
				}
				index++
			}
		}
		return runs.inspect(token, parent, l.MaxCellChars)
	}
}

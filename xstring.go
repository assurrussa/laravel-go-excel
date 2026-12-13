package excel

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// ST_Xstring represents a UTF-16 code unit as _xHHHH_. Both hex cases
// are valid, but the x itself is lowercase. Near misses are ordinary text.
const xUnit = 7

func xCode(s string) (rune, bool) {
	if len(s) < xUnit || s[0] != '_' || s[1] != 'x' || s[6] != '_' {
		return 0, false
	}
	n, err := strconv.ParseUint(s[2:6], 16, 16)
	return rune(n), err == nil
}

// Protect a literal escape before XML escaping. Scan only the input, so
// the underscore introduced by encoding a carriage return stays active.
func encodeXString(s string) string {
	var out strings.Builder
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\r':
			_, _ = out.WriteString(s[start:i])
			_, _ = out.WriteString("_x000D_")
			start = i + 1
		case '_':
			if _, ok := xCode(s[i:]); ok {
				_, _ = out.WriteString(s[start:i])
				_, _ = out.WriteString("_x005F")
				start = i
				i += xUnit - 1
			} else if len(s)-i >= xUnit && s[i+6] == '\r' {
				// A trailing _xHHHH before CR would join the generated
				// underscore. Encode its x to separate the two sequences.
				if _, ok := xCode(s[i:i+6] + "_"); ok {
					_, _ = out.WriteString(s[start : i+1])
					_, _ = out.WriteString("_x0078_")
					start = i + 2
				}
			}
		}
	}
	if out.Len() == 0 {
		return s
	}
	_, _ = out.WriteString(s[start:])
	return out.String()
}

func decodeXString(s string) (string, error) {
	var out strings.Builder
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] != '_' {
			continue
		}
		r, ok := xCode(s[i:])
		if !ok {
			continue
		}
		_, _ = out.WriteString(s[start:i])
		i += xUnit - 1
		if r == '_' {
			// Consume the entire protected literal. Its last underscore
			// cannot start a second escape, even in _x005F_x005F_x0041_.
			if _, literal := xCode(s[i:]); literal {
				_, _ = out.WriteString(s[i : i+xUnit])
				i += xUnit - 1
				start = i + 1
				continue
			}
		}
		if utf16.IsSurrogate(r) {
			low, valid := xCode(s[i+1:])
			r = utf16.DecodeRune(r, low)
			if !valid || r == utf8.RuneError {
				return "", fmt.Errorf("%w: unpaired XLSX surrogate", ErrInvalid)
			}
			i += xUnit
		}
		_, _ = out.WriteRune(r)
		start = i + 1
	}
	if start == 0 {
		return s, nil
	}
	_, _ = out.WriteString(s[start:])
	return out.String(), nil
}

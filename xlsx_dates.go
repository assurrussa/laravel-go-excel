package excel

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"iter"
)

type isoCell struct {
	row, column int
	value       string
}

// sheetio converts ISO timestamps to local wall time and drops their offsets.
// Only sheets with t="d" need a second XML cursor. It holds one pending cell.
func isoDates(ctx context.Context, file *zip.File, limits Limits) (func(int, []string) error, func()) {
	if file == nil {
		return func(int, []string) error { return nil }, func() {}
	}
	next, stop := iter.Pull2(dateCells(ctx, file, limits))
	var pending isoCell
	return func(row int, values []string) error {
		for {
			if pending.row == 0 {
				cell, err, ok := next()
				if err != nil || !ok {
					return err
				}
				pending = cell
			}
			if pending.row > row {
				return nil
			}
			if pending.row != row || pending.column > len(values) {
				return fmt.Errorf("%w: date at row %d, column %d", ErrInvalid, pending.row, pending.column)
			}
			values[pending.column-1] = pending.value
			pending = isoCell{}
		}
	}, stop
}

func dateCells(ctx context.Context, file *zip.File, limits Limits) iter.Seq2[isoCell, error] {
	return func(yield func(isoCell, error) bool) {
		stopped := errors.New("date iterator stopped")
		check := xmlCheck{remaining: maxXMLTokens}
		sheet := worksheetCheck{limits: limits}
		err := check.scan(ctx, file, "worksheet", func(token xml.Token, parent string) error {
			end, closing := token.(xml.EndElement)
			if closing && end.Name.Local == "c" && sheet.kind == "d" && len(sheet.value) > 0 {
				if !yield(isoCell{sheet.row, sheet.column, string(sheet.value)}, nil) {
					return stopped
				}
			}
			return sheet.inspect(token, parent)
		})
		if err != nil && !errors.Is(err, stopped) {
			yield(isoCell{}, err)
		}
	}
}

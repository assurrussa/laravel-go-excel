package excel

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"iter"
)

type sourceCell struct {
	row, column int
	value       string
}

// When sheetio loses an ISO offset or the boundaries of escaped text
// runs, stream the original values by coordinate with one pending cell.
func (check *xmlCheck) originalValues(ctx context.Context, limits Limits) (func(int, []string) error, func()) {
	if check.sourceSheet == nil {
		return func(int, []string) error { return nil }, func() {}
	}
	next, stop := iter.Pull2(check.sourceCells(ctx, limits))
	var pending sourceCell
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
				return fmt.Errorf("%w: source value at row %d, column %d", ErrInvalid, pending.row, pending.column)
			}
			values[pending.column-1] = pending.value
			pending = sourceCell{}
		}
	}, stop
}

func (check *xmlCheck) sourceCells(ctx context.Context, limits Limits) iter.Seq2[sourceCell, error] {
	return func(yield func(sourceCell, error) bool) {
		stopped := errors.New("cell iterator stopped")
		scan := xmlCheck{remaining: maxXMLTokens}
		sheet := worksheetCheck{limits: limits, shared: check.shared}
		err := scan.scan(ctx, check.sourceSheet, "worksheet", func(token xml.Token, parent string) error {
			if err := sheet.inspect(token, parent); err != nil {
				return err
			}
			end, closing := token.(xml.EndElement)
			if closing && end.Name.Local == "c" && sheet.original != "" {
				if !yield(sourceCell{sheet.row, sheet.column, sheet.original}, nil) {
					return stopped
				}
			}
			return nil
		})
		if err != nil && !errors.Is(err, stopped) {
			yield(sourceCell{}, err)
		}
	}
}

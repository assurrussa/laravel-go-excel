// Package laravel adapts Laravel Go model queries to excel.Write.
package laravel

import (
	"context"
	"fmt"
	"iter"

	"go.laravel.com/model"

	excel "github.com/assurrussa/laravel-go-excel"
)

// Rows runs query when iteration begins. Project receives one model at a time.
// Apply scope and ordering before calling Rows. Do not issue nested queries
// from project while the cursor holds a connection.
func Rows[T any](ctx context.Context, query *model.Builder[T], project func(T) (excel.Row, error)) iter.Seq2[excel.Row, error] {
	return func(yield func(excel.Row, error) bool) {
		if query == nil || project == nil {
			yield(nil, fmt.Errorf("%w: missing query or projection", excel.ErrInvalid))
			return
		}
		for modelRow, err := range query.Cursor(ctx) {
			if err != nil {
				yield(nil, err)
				return
			}
			row, err := project(modelRow)
			if !yield(row, err) || err != nil {
				return
			}
		}
	}
}

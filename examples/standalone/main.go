// Command standalone demonstrates a scoped Laravel Go query without a panel.
package main

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"os"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"

	excel "github.com/assurrussa/laravel-go-excel"
	"github.com/assurrussa/laravel-go-excel/laravel"
)

type product struct {
	ID, Price int64
	Shop      string
}

func (product) TableName() string { return "products" }

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) error {
	conn, err := db.Open(db.Config{URL: "sqlite::memory:", MaxConnections: 1}, sqlite.Driver)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ctx = conn.Context(ctx)
	const create = "CREATE TABLE products (id INTEGER PRIMARY KEY, price INTEGER, shop TEXT)"
	if _, err := conn.Pool().ExecContext(ctx, create); err != nil {
		return err
	}
	if _, err := conn.Pool().ExecContext(ctx, "INSERT INTO products VALUES (1,100,'a'),(2,200,'b')"); err != nil {
		return err
	}
	for _, format := range []excel.Format{excel.CSV, excel.XLSX} {
		if err := roundTrip(ctx, format); err != nil {
			return err
		}
	}
	return nil
}

func roundTrip(ctx context.Context, format excel.Format) error {
	query := model.Query[product]().WhereEq("shop", "a").OrderBy("id")
	rows := laravel.Rows(ctx, query, func(p product) (excel.Row, error) { return excel.Row{p.ID, p.Price}, nil })
	columns := []string{"id", "price"}
	var output bytes.Buffer
	if err := excel.Write(ctx, &output, format, columns, rows); err != nil {
		return err
	}
	src := bytes.NewReader(output.Bytes())
	return excel.Read(ctx, src, src.Size(), format, excel.ReadOptions{Headers: columns}, func(row excel.Record) error {
		_, err := fmt.Fprintf(os.Stdout, "%s: %s,%s\n", format, row.Values[0], row.Values[1])
		return err
	})
}

package laravel_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/model"

	excel "github.com/assurrussa/laravel-go-excel"
	"github.com/assurrussa/laravel-go-excel/laravel"
)

type item struct {
	ID   int64
	Shop string
}

func (item) TableName() string { return "items" }

func database(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	conn, err := db.Open(db.Config{URL: "sqlite::memory:", MaxConnections: 1}, sqlite.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := conn.Pool().ExecContext(ctx, "CREATE TABLE items (id INTEGER PRIMARY KEY, shop TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Pool().ExecContext(ctx, "INSERT INTO items VALUES (1,'a'),(2,'b'),(3,'a')"); err != nil {
		t.Fatal(err)
	}
	return conn.Context(ctx)
}

func TestScopedCursor(t *testing.T) {
	ctx := database(t)
	query := model.Query[item]().WhereEq("shop", "a").OrderByDesc("id")
	rows := laravel.Rows(ctx, query, func(i item) (excel.Row, error) { return excel.Row{i.ID}, nil })
	var output bytes.Buffer
	if err := excel.Write(ctx, &output, excel.CSV, []string{"id"}, rows); err != nil {
		t.Fatal(err)
	}
	if output.String() != "id\n3\n1\n" {
		t.Fatalf("wrong order or scope: %q", output.String())
	}
}

func TestEarlyExitReleasesConnection(t *testing.T) {
	ctx := database(t)
	stop := errors.New("projection refused")
	count := 0
	rows := laravel.Rows(ctx, model.Query[item](), func(item) (excel.Row, error) {
		count++
		return nil, stop
	})
	if err := excel.Write(ctx, io.Discard, excel.CSV, []string{"id"}, rows); !errors.Is(err, stop) || count != 1 {
		t.Fatalf("projection error %v, count %d", err, count)
	}
	project := func(i item) (excel.Row, error) { return excel.Row{i.ID}, nil }
	for _, err := range laravel.Rows(ctx, model.Query[item](), project) {
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	if _, err := model.Query[item]().Get(ctx); err != nil {
		t.Fatalf("cursor held connection: %v", err)
	}
	broken := model.Query[item]().WhereRaw("missing = 42")
	if err := excel.Write(ctx, io.Discard, excel.CSV, []string{"id"}, laravel.Rows(ctx, broken, project)); err == nil {
		t.Fatal("database error was hidden")
	}
}

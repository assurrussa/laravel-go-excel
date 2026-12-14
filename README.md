# Laravel Go Excel

Export and validate CSV and XLSX from a command, HTTP application or queue worker.
The `excel` package works with files, bytes and Go iterators. The optional
`laravel` subpackage reads Laravel Go model queries. Neither imports Flint.

The module is `github.com/assurrussa/laravel-go-excel`. It requires Go 1.27.5
or later. The adapter targets `go.laravel.com v0.3.0`. Try the
[standalone example](examples/standalone/main.go) with
`go run ./examples/standalone`. It filters products by shop on SQLite,
writes each format and reads the exported columns back.

## Export

Import the root package as `excel` and the adapter as `laravel`.

```go
query := model.Query[Product]().WhereEq("shop", shop).OrderBy("id")
rows := laravel.Rows(ctx, query, func(p Product) (excel.Row, error) {
    return excel.Row{p.ID, p.Name, p.Price}, nil
})
err := excel.Write(ctx, dst, excel.XLSX, []string{"id", "name", "price"}, rows)
```

Use `excel.CSV` for UTF-8, comma-separated output with LF endings. XLSX
contains one worksheet with a frozen header. Both formats use the header
order. A sequence with no rows produces a valid header-only file.

For a different CSV separator, set the same `CSVDelimiter` when exporting
and reading the file:

```go
headers := []string{"id", "name", "price"}
format := excel.FormatOptions{CSVDelimiter: ';'}
err := excel.WriteWithOptions(ctx, dst, excel.CSV, headers, format, rows)
// To read that file, pass the same format options:
// excel.ReadWithOptions(ctx, file, size, excel.CSV, excel.ReadOptions{Headers: headers}, format, visit)
```

The original `Write` and `Read` still use a comma, as do zero-value format options.
Any printable ASCII character except a double quote is
supported, as is tab. For example, use `;`, `.`, or `|`. Delimiters are not
detected automatically and do not change number formatting. Setting a nonzero
delimiter for XLSX or choosing an unsupported delimiter returns `ErrInvalid`.

CSV headers must survive an exact round trip. The writer rejects a leading
BOM in the first header, embedded CRLF pairs and headers that require
formula protection. It returns `ErrInvalid` before writing any bytes.
These restrictions apply to column names. Data cells still use the CSV
protection described below.

- A regular Go `iter.Seq2[excel.Row, error]` works with either format.
  Return a source error as the second iterator value and stop on a false yield.
  A row must have exactly one value per column.
- Strings, built-in signed and unsigned integers, finite floating-point
  numbers, booleans and nil are accepted. Use strings for identifiers and
  decimal values that must preserve their spelling. In XLSX the writer
  stores signed and unsigned integers longer than 15 digits as text to
  avoid rounding. XLSX reads and writes reject numeric cells with absolute
  values at or above 10¹⁵. Supply large IDs as text in external workbooks.
  XML-invalid characters such as NUL are rejected before encoding. In CSV
  the bytes keep the digits, but spreadsheet software may infer a numeric
  type when opening the file.
- XLSX strings are literal text. CSV text beginning with a formula marker
  receives a leading tab in a quoted field, including markers after
  whitespace. The tab counts toward the cell size limit and remains
  part of the imported value. See the
  [OWASP guidance](https://owasp.org/www-community/attacks/CSV_Injection)
  for limitations when files are saved again by spreadsheet applications.
- Writes support up to 1,048,576 rows including the header, 16,384 columns
  and 32,767 characters per cell. The host can impose lower limits on its
  source and destination. The writer checks the context between rows.
  Discard partial output on any error, including finalization errors.
  The caller owns and closes the destination.

Apply authorization, filters and ordering before constructing the iterator.
The Laravel cursor holds a connection until iteration stops. Its projection
must use the fields already available on the model. Avoid nested queries
during iteration. Finish the file before offering a download if failures must
prevent a partial response.

## Read and validate

Pass a file or another `io.ReaderAt` and its actual size in bytes.
The caller owns the source. The reader accepts UTF-8 CSV with an optional
BOM or a single-sheet XLSX. For a non-seekable upload, bound the input and
spool it to a private temporary file first.

```go
options := excel.ReadOptions{
    Headers: []string{"id", "name", "price"},
    Limits:  excel.Limits{MaxRows: 100_001, MaxBytes: 16 << 20},
    Validate: func(header, value string) error {
        if header == "name" && strings.TrimSpace(value) == "" {
            return errors.New("name is required")
        }
        return nil
    },
}
err := excel.Read(ctx, file, size, excel.CSV, options, func(row excel.Record) error {
    for _, issue := range row.Errors {
        report(row.Number, issue.Column, issue.Header, issue.Err)
    }
    return nil
})
```

The first record must contain nonempty, distinct headers. Set `Headers`
to require an exact sequence. Without that option, each record still
includes the file's headers. Values are strings, with empty values for blank
cells. Blank lines and empty worksheet rows are skipped. A single empty
CSV field is written as `""` so the record survives a round trip. XLSX row numbers
retain gaps. CSV uses record numbers, so a quoted multiline field counts
once. Both start at one including the header. Column numbers start at one.

A validation failure is delivered in `Record.Errors` and processing continues.
A callback error, cancellation, malformed file or limit violation stops the
read. Check `errors.Is(err, excel.ErrInvalid)` and `errors.Is(err, excel.ErrLimit)`
for input problems. Earlier callbacks may have run when a later row fails.
For CSV, a source that ends before its declared size returns an error
matching both `io.ErrUnexpectedEOF` and `excel.ErrInvalid`. A complete
record at the declared end needs no trailing newline. Validate the
whole file before committing business changes. Panics in application
validators and visitors propagate to the caller in both formats.

### XLSX values

- Headers and text cells use [ST_Xstring](https://learn.microsoft.com/en-us/openspecs/office_standards/ms-oi29500/d34ae755-c53f-4a44-a363-c6dd3ee018a4).
  A literal `_x0041_` is stored as `_x005F_x0041_`. The reader decodes
  shared strings, inline text and cached string results once before
  checking headers, counting characters or validating values. A real
  carriage return is stored as `_x000D_`. An unpaired UTF-16 surrogate
  fails with `ErrInvalid`. The underlying XLSX writer also limits each
  escaped string to 32,767 characters. Exceeding it returns `ErrLimit`.
- The reader never executes formulas. A formula requires a nonblank cached
  result. Missing results fail with `ErrInvalid` and the row and column
  before any records are delivered. Zero and false are valid results.
  Treat cached values as untrusted and potentially stale.
- Numeric cells use decimal or scientific notation. The reader rejects
  hexadecimal literals, digit separators and nonzero numbers that would
  round to zero. For exact decimal spelling, store the value as text.
- ISO date cells (`t="d"`) keep the original text, including the UTC
  offset and fractional seconds. Sheets with ISO dates or escaped text use an
  additional streaming pass. The reader retains one pending cell.
  Numeric Excel dates have no time zone. They use the workbook's date
  system and are returned as calendar dates or wall times with up to
  millisecond precision, independent of the server's local time zone.

### Default read limits

| Limit | Default |
| --- | ---: |
| File | 32 MiB |
| Expanded XLSX | 256 MiB |
| Shared strings XML | 16 MiB |
| Rows including the header | 1,048,576 |
| Columns | 256 |
| Cells including headers | 5,000,000 |
| Characters per cell | 32,767 |

Set individual fields in `excel.Limits`. Zero retains the default.
XLSX has a fixed cap of 1,024 ZIP entries, one worksheet and 1 MiB per
relationship file examined during preflight. Worksheet row numbers must
increase, including rows with no values. Explicit cell references must
match the enclosing row and progress in column order. Duplicate values,
ambiguous formulas and invalid booleans are rejected. Explicit blank cells
count toward the cell budget. The reader checks the workbook,
worksheet, relationship, shared string and style XML in a streaming pass
before handing rows to the application. It rejects incomplete XML and
ambiguous or external workbook relationships. Limits for that pass are
64 nested elements, 256 KiB per XML token and 67,108,864 tokens in total.

The internal
[sheetio v0.1.0](https://pkg.go.dev/github.com/ka1hung/sheetio@v0.1.0)
reader streams data rows and retains its shared string table. Account for
that table and the decoded replacements for escaped shared strings when
setting the byte budget.

## Verification

Use `make lint-install` to install golangci-lint v2.15.0 locally or supply
`GOLANGCI_LINT`. Run `make fmt` to format code. Run `make check` to
verify formatting, lint, vet, race tests and a clean consumer. The consumer
uses Python 3, an isolated module archive, a file-based Go proxy and the
dependencies downloaded by Go. Its candidate version exists only for
that test. No workspace or local replacement resolves the candidate.

Run `go test -run '^$' -bench BenchmarkWrite -benchtime=1x .` to compare
100,000 and 1,000,000 rows. The benchmark samples Go heap allocation every
10,000 rows and writes to `io.Discard`. It excludes database queries,
retained user data, network transfers and storage.

# db-table: Tables from Go structs

Creates database tables from Go structs, without writing `CREATE TABLE`. A new field in the struct becomes a new column at the next start. It never deletes data. Works with SQLite, PostgreSQL and MySQL.

## Configuration

```go
type Book struct {
	ID    string `db:"id,key,size=40"`
	Title string `db:"title,size=200,index"`
	Pages int64  `db:"pages"` // added later: only this line
}

err := dbtable.Sync(ctx, db.DB, string(db.Dialect), "books", Book{})
```

### Config

| Tag | Meaning |
| --- | --- |
| `db:"title"` | name of the column; fields without a tag are skipped |
| `key` | primary key; more than one is possible |
| `size=200` | most letters of a `string`; without it: no limit |
| `index` | faster search and sort |
| `unique` | no value twice |

| Go | SQLite | PostgreSQL | MySQL |
| --- | --- | --- | --- |
| `string` with `size` | `VARCHAR` | `VARCHAR` | `VARCHAR` |
| `string` | `TEXT` | `TEXT` | `LONGTEXT` |
| `int`, `int64` | `BIGINT` | `BIGINT` | `BIGINT` |
| `float64` | `DOUBLE PRECISION` | `DOUBLE PRECISION` | `DOUBLE` |
| `bool` | `BOOLEAN` | `BOOLEAN` | `BOOLEAN` |
| `[]byte` | `BLOB` | `BYTEA` | `LONGBLOB` |

## Custom

```go
extra := dbtable.Column{Name: "company", Size: 100} // column without a struct field
err := dbtable.Sync(ctx, db.DB, dialect, "books", Book{}, extra)
```

## API

- `dbtable.Sync(ctx, db *sql.DB, dialect, table string, model any, extra ...Column) error`
- `dbtable.Columns(model any) ([]Column, error)`
- `dbtable.Column`: `Name`, `Kind`, `Size`, `Key`, `Index`, `Unique`
- Kinds: `Text` `Int` `Float` `Bool` `Bytes`

## What happens at the start

| Difference | Result |
| --- | --- |
| no table | created |
| new column or index | added; old rows get `""`, `0` or `false` |
| field removed from the struct | column and data stay, warning in the log |
| other type or size | nothing changes, warning in the log: use your own SQL |
| new `key` column | error: use your own SQL |

## Limits

- Call `Sync` before the server starts. Several servers can start at the same time.
- `key`, `index` and `unique` texts need `size`, at most `700`.
- `unique` on a new column fails when the table already has two rows: both are empty.
- Columns are never `NULL`. Time: `int64` with `time.Now().UnixMilli()`.
- An index on a very big table takes time at the first start.
- It only makes tables: reading and saving stays normal SQL.

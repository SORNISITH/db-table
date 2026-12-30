# db-table: Tables from Go structs

**[Example](https://sornisith.github.io/example/db-table)**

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

```go
books := dbtable.Table[Book]{DB: db.DB, Dialect: string(db.Dialect), Name: "books"}
err := books.Sync(ctx)
err = books.Insert(ctx, Book{ID: "1", Title: "Go"})
all, err := books.Find(ctx, "WHERE title = ? ORDER BY id LIMIT 10", "Go")
n, err := books.Exec(ctx, "UPDATE {t} SET pages = ? WHERE id = ?", 90, "1")
err = dbtable.Tx(ctx, db.DB, func(tx *sql.Tx) error { return books.In(tx).Insert(ctx, Book{ID: "2"}) })
```

## API

- `dbtable.Table[T]{DB, Dialect, Name}`: `Sync(ctx)`, `Insert(ctx, row)`, `Find(ctx, where, args...)`, `Exec(ctx, query, args...)`, `In(tx)`
- `dbtable.SQL(dialect, query string) string`: your own query with `?`, also for PostgreSQL
- `dbtable.Tx(ctx, db, func(tx *sql.Tx) error) error`
- `dbtable.Locked(ctx, db, dialect, name string, func(tx dbtable.Conn) error) error`: one at a time for each name, also with many servers; for limits like "3 for each user"
- `dbtable.Sync(ctx, db *sql.DB, dialect, table string, model any, extra ...Column) error`
- `dbtable.Migrate(ctx, db, dialect string, changes []dbtable.Change) error`: each change runs once, also with many servers
- `dbtable.Change`: `Name`, `Table`, `SQL`
- `dbtable.Columns(model any) ([]Column, error)`
- `dbtable.Column`: `Name`, `Kind`, `Size`, `Key`, `Index`, `Unique`
- Kinds: `Text` `Int` `Float` `Bool` `Bytes`

## Change old data

```go
err := dbtable.Migrate(ctx, db.DB, string(db.Dialect), []dbtable.Change{ // before Sync
	{Name: "2027-01 price in cents", Table: "products", SQL: "UPDATE {t} SET price = price * 100"},
	{Name: "2027-02 new name", Table: "products", SQL: "ALTER TABLE {t} RENAME COLUMN price TO cents"},
})
err = products.Sync(ctx)
```

- Add new changes at the end. Never change or delete an old one: its `Name` is saved in the table `nz_changes`.
- New database without the table: nothing runs, the change counts as done.
- An error stops: the wrong change is undone, the ones before it stay.
- To fill a new column: `Sync` first, then a second `Migrate`.
- MySQL cannot undo `ALTER TABLE`: write one change for each statement.
- Make a backup first.

## What happens at the start

| Difference | Result |
| --- | --- |
| no table | created |
| new column or index | added; old rows get `""`, `0` or `false` |
| field removed from the struct | column and data stay, warning in the log |
| other type or size | nothing changes, warning in the log: use `Migrate` |
| new `key` column | error: use `Migrate` |

## Limits

- Call `Sync` before the server starts. Several servers can start at the same time.
- `key`, `index` and `unique` texts need `size`, at most `700`.
- `unique` on a new column fails when the table already has two rows: both are empty.
- Embedded structs: their fields become columns too, the embedded type must be exported.
- Columns are never `NULL`. Time: `int64` with `time.Now().UnixMilli()`.
- An index on a very big table takes time at the first start.
- `Locked`: use only `tx` inside, return every error, no slow work like emails.
- `Find` and `Exec` take normal SQL with `?`; do not write `?` inside a text in the query.

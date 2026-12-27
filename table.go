package dbtable

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"reflect"
	"strconv"
	"strings"
)

// Conn [Interface]: *sql.DB, *sql.Tx or *sql.Conn.
type Conn interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// Table [Public]: reads and saves structs in one table.
type Table[T any] struct {
	DB      *sql.DB
	Dialect string // "sqlite" | "postgres" | "mysql"
	Name    string // "books"
	tx      Conn
}

// Sync [Public]: creates the table or adds what is missing.
func (t Table[T]) Sync(ctx context.Context) error {
	var model T
	return Sync(ctx, t.DB, t.Dialect, t.Name, model)
}

// In [Public]: returns the same table inside a transaction.
func (t Table[T]) In(tx Conn) Table[T] {
	t.tx = tx
	return t
}

// Insert [Public]: saves a new row.
func (t Table[T]) Insert(ctx context.Context, row T) error {
	columns, fields := t.fields(&row)
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(columns)), ", ")
	for i, field := range fields {
		fields[i] = reflect.ValueOf(field).Elem().Interface()
	}
	_, err := t.Exec(ctx, "INSERT INTO {t} ("+strings.Join(columns, ", ")+") VALUES ("+marks+")", fields...)
	return err
}

// Find [Public]: reads rows, "WHERE title = ? ORDER BY id LIMIT 10".
func (t Table[T]) Find(ctx context.Context, where string, args ...any) ([]T, error) {
	var row T
	columns, _ := t.fields(&row)
	rows, err := t.conn().QueryContext(ctx, t.sql("SELECT "+strings.Join(columns, ", ")+" FROM {t} "+where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []T{}
	for rows.Next() {
		var row T
		_, fields := t.fields(&row)
		if err := rows.Scan(fields...); err != nil {
			return nil, err
		}
		all = append(all, row)
	}
	return all, rows.Err()
}

// Exec [Public]: runs a statement and returns the number of rows, "UPDATE {t} SET title = ? WHERE id = ?".
func (t Table[T]) Exec(ctx context.Context, query string, args ...any) (int64, error) {
	result, err := t.conn().ExecContext(ctx, t.sql(query), args...)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// Tx [Public]: runs fn in a transaction.
func Tx(ctx context.Context, db *sql.DB, fn func(tx *sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// Locked [Public]: runs fn in a transaction, one at a time for each name, also with many servers; use only tx inside.
func Locked(ctx context.Context, db *sql.DB, dialect, name string, fn func(tx Conn) error) (err error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	s := syncer{conn: conn, dialect: dialect}
	hash := fnv.New64a()
	_, _ = hash.Write([]byte("lock " + name))
	key, begin := strconv.FormatInt(int64(hash.Sum64()), 10), "BEGIN"
	switch dialect {
	case "sqlite", "":
		begin = "BEGIN IMMEDIATE"
	case "mysql":
		var got sql.NullInt64
		if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK('nz"+key+"', 10)").Scan(&got); err != nil {
			return err
		}
		if got.Int64 != 1 {
			return errors.New("db-table: waited too long for the lock " + name)
		}
		defer func() { err = errors.Join(err, s.end(ctx, "DO RELEASE_LOCK('nz"+key+"')")) }()
	}
	if err := s.exec(ctx, begin); err != nil {
		return err
	}
	saved := false
	defer func() { // also after a panic in fn
		if !saved {
			err = errors.Join(err, s.end(ctx, "ROLLBACK"))
		}
	}()
	if dialect == "postgres" {
		if err := s.exec(ctx, "SELECT pg_advisory_xact_lock("+key+")"); err != nil {
			return err
		}
	}
	if err := fn(conn); err != nil {
		return err
	}
	if err := s.exec(ctx, "COMMIT"); err != nil {
		return err
	}
	saved = true
	return nil
}

// conn [Private]: the transaction, or the database.
func (t Table[T]) conn() Conn {
	if t.tx != nil {
		return t.tx
	}
	return t.DB
}

// fields [Private]: returns the quoted columns and pointers to their fields.
func (t Table[T]) fields(row *T) (columns []string, fields []any) {
	value := reflect.ValueOf(row).Elem()
	for _, field := range reflect.VisibleFields(value.Type()) {
		name, _, _ := strings.Cut(field.Tag.Get("db"), ",")
		if name == "" || name == "-" {
			continue
		}
		columns = append(columns, syncer{dialect: t.Dialect}.quote(name))
		fields = append(fields, value.FieldByIndex(field.Index).Addr().Interface())
	}
	return columns, fields
}

// sql [Private]: sets the table name and the placeholders of the database.
func (t Table[T]) sql(query string) string {
	query = strings.ReplaceAll(query, "{t}", syncer{dialect: t.Dialect}.quote(t.Name))
	return SQL(t.Dialect, query)
}

// SQL [Public]: a query with ? for every database, "WHERE a = ? AND b = ?" -> "WHERE a = $1 AND b = $2" for postgres.
func SQL(dialect, query string) string {
	if dialect != "postgres" {
		return query
	}
	parts := strings.Split(query, "?")
	var b strings.Builder
	for i, part := range parts[:len(parts)-1] {
		fmt.Fprint(&b, part, "$"+strconv.Itoa(i+1))
	}
	return b.String() + parts[len(parts)-1]
}

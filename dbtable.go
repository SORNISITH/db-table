// Package dbtable:
//
//	type Book struct {
//		ID    string `db:"id,key,size=40"`
//		Title string `db:"title,size=200"`
//	}
//	err := dbtable.Sync(ctx, db.DB, string(db.Dialect), "books", Book{})
package dbtable

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Kind [Public]: type of a column.
type Kind string

const (
	Text  Kind = "text"  // string
	Int   Kind = "int"   // int, int64, ...
	Float Kind = "float" // float64
	Bool  Kind = "bool"  // bool
	Bytes Kind = "bytes" // []byte
)

// Column [Public]: one column of a table.
type Column struct {
	Name   string // "first_name"
	Kind   Kind   // Text (default)
	Size   int    // 100, letters of a Text; 0 = no limit
	Key    bool   // part of the primary key
	Index  bool   // faster search and sort
	Unique bool   // no value twice
}

var name = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

var kinds = map[string]map[Kind]string{
	"sqlite":   {Text: "TEXT", Int: "BIGINT", Float: "DOUBLE PRECISION", Bool: "BOOLEAN", Bytes: "BLOB"},
	"postgres": {Text: "TEXT", Int: "BIGINT", Float: "DOUBLE PRECISION", Bool: "BOOLEAN", Bytes: "BYTEA"},
	"mysql":    {Text: "LONGTEXT", Int: "BIGINT", Float: "DOUBLE PRECISION", Bool: "BOOLEAN", Bytes: "LONGBLOB"},
}

// Sync [Public]: creates the table, or adds the columns and indexes that are missing; it never deletes or changes a column.
func Sync(ctx context.Context, db *sql.DB, dialect, table string, model any, extra ...Column) error {
	columns, err := Columns(model)
	if err == nil {
		columns = append(columns, extra...)
		err = check(dialect, table, columns)
	}
	if err != nil {
		return fmt.Errorf("db-table: %s: %w", table, err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("db-table: %w", err)
	}
	defer conn.Close()
	s := syncer{conn, dialect, table}
	unlock, err := s.lock(ctx)
	if err != nil {
		return fmt.Errorf("db-table: lock %s: %w", table, err)
	}
	if err := unlock(s.sync(ctx, columns)); err != nil {
		return fmt.Errorf("db-table: %s: %w", table, err)
	}
	return nil
}

// Columns [Public]: reads the columns from the db tags of a struct.
func Columns(model any) ([]Column, error) {
	t := reflect.TypeOf(model)
	if t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("the model must be a struct, got %T", model)
	}
	var columns []Column
	for _, field := range reflect.VisibleFields(t) {
		tag := field.Tag.Get("db")
		if tag == "" || tag == "-" {
			continue
		}
		parts := strings.Split(tag, ",")
		c := Column{Name: parts[0]}
		switch kind := field.Type.Kind(); {
		case kind == reflect.String:
			c.Kind = Text
		case kind == reflect.Bool:
			c.Kind = Bool
		case kind >= reflect.Int && kind <= reflect.Int64, kind >= reflect.Uint && kind <= reflect.Uint32:
			c.Kind = Int
		case kind == reflect.Float32 || kind == reflect.Float64:
			c.Kind = Float
		case kind == reflect.Slice && field.Type.Elem().Kind() == reflect.Uint8:
			c.Kind = Bytes
		default:
			return nil, fmt.Errorf("%s: %s is not supported, use string, int64, float64, bool or []byte (time: int64 with UnixMilli)", field.Name, field.Type)
		}
		for _, option := range parts[1:] {
			switch size, isSize := strings.CutPrefix(option, "size="); {
			case isSize:
				n, err := strconv.Atoi(size)
				if err != nil || n < 1 {
					return nil, fmt.Errorf("%s: wrong %q", field.Name, option)
				}
				c.Size = n
			case option == "key":
				c.Key = true
			case option == "index":
				c.Index = true
			case option == "unique":
				c.Unique = true
			default:
				return nil, fmt.Errorf("%s: unknown option %q", field.Name, option)
			}
		}
		columns = append(columns, c)
	}
	return columns, nil
}

// check [Private]: refuses names and sizes that do not work on every database.
func check(dialect, table string, columns []Column) error {
	if kinds[dialect] == nil {
		return fmt.Errorf("unknown dialect %q, use sqlite, postgres or mysql", dialect)
	}
	if !name.MatchString(table) {
		return errors.New("wrong table name, use a-z, 0-9 and _")
	}
	seen, key := map[string]bool{}, false
	for i := range columns {
		c := &columns[i]
		if c.Kind == "" {
			c.Kind = Text
		}
		indexed := c.Key || c.Index || c.Unique
		switch {
		case !name.MatchString(c.Name):
			return fmt.Errorf("wrong column name %q, use a-z, 0-9 and _", c.Name)
		case seen[c.Name]:
			return fmt.Errorf("two columns %q", c.Name)
		case kinds[dialect][c.Kind] == "":
			return fmt.Errorf("%s: unknown kind %q", c.Name, c.Kind)
		case c.Size < 0 || c.Size > 0 && c.Kind != Text:
			return fmt.Errorf("%s: size is only for texts", c.Name)
		case indexed && (c.Kind == Bytes || c.Kind == Text && (c.Size == 0 || c.Size > 700)):
			return fmt.Errorf("%s: key, index and unique need size=1 to size=700", c.Name)
		case (c.Index || c.Unique) && !name.MatchString(indexName(table, c.Name)):
			return fmt.Errorf("%s: table and column name are too long together for an index", c.Name)
		}
		seen[c.Name], key = true, key || c.Key
	}
	if !key {
		return errors.New("one column needs the option key")
	}
	return nil
}

// indexName [Private]: "books", "title" -> "books_title_idx".
func indexName(table, column string) string { return table + "_" + column + "_idx" }

// syncer [Private]: one Sync on one connection.
type syncer struct {
	conn    *sql.Conn
	dialect string
	table   string
}

// lock [Private]: lets one server at a time change the table; unlock saves the work or takes it back.
func (s syncer) lock(ctx context.Context) (unlock func(error) error, err error) {
	if s.dialect == "mysql" {
		var got sql.NullInt64
		if err := s.conn.QueryRowContext(ctx, "SELECT GET_LOCK('db-table', 60)").Scan(&got); err != nil {
			return nil, err
		}
		if got.Int64 != 1 {
			return nil, errors.New("another server is changing the tables")
		}
		return func(err error) error { return errors.Join(err, s.end(ctx, "DO RELEASE_LOCK('db-table')")) }, nil
	}
	begin := "BEGIN IMMEDIATE"
	if s.dialect == "postgres" {
		begin = "BEGIN"
	}
	if _, err := s.conn.ExecContext(ctx, begin); err != nil {
		return nil, err
	}
	unlock = func(err error) error {
		if err == nil {
			if err = s.end(ctx, "COMMIT"); err == nil {
				return nil
			}
		}
		return errors.Join(err, s.end(ctx, "ROLLBACK"))
	}
	if s.dialect == "postgres" {
		hash := fnv.New32a()
		_, _ = hash.Write([]byte("db-table " + s.table))
		if _, err := s.conn.ExecContext(ctx, "SELECT pg_advisory_xact_lock("+strconv.Itoa(int(hash.Sum32()))+")"); err != nil {
			return nil, unlock(err)
		}
	}
	return unlock, nil
}

// end [Private]: ends the lock also after a timeout; a connection that fails here is closed, not used again.
func (s syncer) end(ctx context.Context, statement string) error {
	_, err := s.conn.ExecContext(context.WithoutCancel(ctx), statement)
	if err != nil {
		_ = s.conn.Raw(func(any) error { return driver.ErrBadConn })
	}
	return err
}

// sync [Private]: compares the columns with the database and adds what is missing.
func (s syncer) sync(ctx context.Context, columns []Column) error {
	have, err := s.columns(ctx)
	if err != nil {
		return err
	}
	created := len(have) == 0
	if created {
		var lines, keys []string
		for _, c := range columns {
			lines = append(lines, s.define(c))
			if c.Key {
				keys = append(keys, s.quote(c.Name))
			}
		}
		if err := s.exec(ctx, "CREATE TABLE "+s.quote(s.table)+" ("+strings.Join(lines, ", ")+", PRIMARY KEY ("+strings.Join(keys, ", ")+"))"); err != nil {
			return err
		}
	}
	for _, c := range columns {
		old, found := have[c.Name]
		switch {
		case created:
		case !found && c.Key:
			return fmt.Errorf("%s: a new key column needs your own SQL", c.Name)
		case !found:
			if err := s.exec(ctx, "ALTER TABLE "+s.quote(s.table)+" ADD COLUMN "+s.define(c)); err != nil {
				return fmt.Errorf("add %s: %w", c.Name, err)
			}
			slog.Info("db-table: column added", "table", s.table, "column", c.Name)
		case old != c.typ():
			slog.Warn("db-table: the type is different, change it with your own SQL", "table", s.table, "column", c.Name, "database", old, "code", c.typ())
		}
		delete(have, c.Name)
	}
	for column := range have {
		slog.Warn("db-table: the column is not in the code, its data stays", "table", s.table, "column", column)
	}
	return s.indexes(ctx, columns)
}

// typ [Private]: "text(100)", to compare with the database.
func (c Column) typ() string {
	if c.Size > 0 {
		return fmt.Sprintf("%s(%d)", c.Kind, c.Size)
	}
	return string(c.Kind)
}

// define [Private]: returns the SQL of a column; old rows get "", 0 or false.
func (s syncer) define(c Column) string {
	kind, empty := kinds[s.dialect][c.Kind], "0"
	switch {
	case c.Kind == Bool:
		empty = "FALSE"
	case c.Size > 0:
		kind, empty = fmt.Sprintf("VARCHAR(%d)", c.Size), "''"
	case c.Kind == Text || c.Kind == Bytes:
		empty = "''"
		if s.dialect == "mysql" {
			empty = "('')"
		}
	}
	line := s.quote(c.Name) + " " + kind + " NOT NULL"
	if !c.Key {
		line += " DEFAULT " + empty
	}
	return line
}

// quote [Private]: lets names such as "order" work.
func (s syncer) quote(name string) string {
	if s.dialect == "mysql" {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

// exec [Private]: runs a statement.
func (s syncer) exec(ctx context.Context, statement string) error {
	_, err := s.conn.ExecContext(ctx, statement)
	return err
}

// columns [Private]: reads name and type of the columns in the database, empty without a table.
func (s syncer) columns(ctx context.Context) (map[string]string, error) {
	query := map[string]string{
		"sqlite":   "SELECT name, type, 0 FROM pragma_table_info(?)",
		"postgres": "SELECT column_name, data_type, COALESCE(character_maximum_length, 0) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1",
		"mysql":    "SELECT column_name, data_type, CASE WHEN data_type IN ('varchar', 'char') THEN character_maximum_length ELSE 0 END FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ?",
	}[s.dialect]
	rows, err := s.conn.QueryContext(ctx, query, s.table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	have := map[string]string{}
	for rows.Next() {
		var column, kind string
		var size int
		if err := rows.Scan(&column, &kind, &size); err != nil {
			return nil, err
		}
		have[strings.ToLower(column)] = readType(kind, size)
	}
	return have, rows.Err()
}

// readType [Private]: "VARCHAR(100)" or "character varying", 100 -> "text(100)".
func readType(kind string, size int) string {
	kind = strings.ToLower(kind)
	if before, after, found := strings.Cut(kind, "("); found && size == 0 {
		size, _ = strconv.Atoi(strings.TrimSuffix(after, ")"))
		kind = before
	}
	has := func(parts ...string) bool {
		return slices.ContainsFunc(parts, func(part string) bool { return strings.Contains(kind, part) })
	}
	switch {
	case has("char", "text"):
		return Column{Kind: Text, Size: size}.typ()
	case has("bool", "tinyint"):
		return string(Bool)
	case has("int") && !has("interval", "point"):
		return string(Int)
	case has("double", "real", "float"):
		return string(Float)
	case has("blob", "bytea", "binary"):
		return string(Bytes)
	}
	return kind
}

// indexes [Private]: creates the missing indexes.
func (s syncer) indexes(ctx context.Context, columns []Column) error {
	for _, c := range columns {
		if !c.Index && !c.Unique {
			continue
		}
		index, exists, unique := indexName(s.table, c.Name), " IF NOT EXISTS", ""
		if s.dialect == "mysql" {
			exists = ""
			n := 0
			if err := s.conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?", s.table, index).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				continue
			}
		}
		if c.Unique {
			unique = " UNIQUE"
		}
		if err := s.exec(ctx, "CREATE"+unique+" INDEX"+exists+" "+s.quote(index)+" ON "+s.quote(s.table)+" ("+s.quote(c.Name)+")"); err != nil {
			return fmt.Errorf("index %s: %w", c.Name, err)
		}
	}
	return nil
}

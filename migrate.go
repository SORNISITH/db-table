package dbtable

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Change [Public]: one change of old data; it runs once.
type Change struct {
	Name  string // "2027-01 price in cents", never change it later
	Table string // "products"; no such table yet: a new database, nothing to change
	SQL   string // "UPDATE {t} SET price = price * 100", one statement
}

// done [Private]: a change that this database has already.
type done struct {
	Name string `db:"name,key,size=200"`
	At   int64  `db:"done_at"`
}

// Migrate [Public]: runs the changes that this database does not have yet, in order, also with many servers.
func Migrate(ctx context.Context, db *sql.DB, dialect string, changes []Change) error {
	if dialect == "" {
		dialect = "sqlite"
	}
	names := map[string]bool{}
	for _, c := range changes {
		if c.Name == "" || len(c.Name) > 200 || names[c.Name] || !name.MatchString(c.Table) || strings.TrimSpace(c.SQL) == "" {
			return fmt.Errorf("db-table: change %q: Name (new, 200 letters at most), Table and SQL are required", c.Name)
		}
		names[c.Name] = true
	}
	list := Table[done]{DB: db, Dialect: dialect, Name: "nz_changes"}
	if err := list.Sync(ctx); err != nil {
		return err
	}
	for _, c := range changes {
		err := Locked(ctx, db, dialect, "nz_changes", func(tx Conn) error {
			saved, err := list.In(tx).Find(ctx, "WHERE name = ?", c.Name)
			if err != nil || len(saved) > 0 {
				return err
			}
			conn, ok := tx.(*sql.Conn)
			if !ok {
				return errors.New("no connection")
			}
			s := syncer{conn, dialect, c.Table}
			columns, err := s.columns(ctx)
			if err != nil {
				return err
			}
			if len(columns) > 0 {
				if err := s.exec(ctx, strings.ReplaceAll(c.SQL, "{t}", s.quote(c.Table))); err != nil {
					return err
				}
			}
			return list.In(tx).Insert(ctx, done{c.Name, time.Now().UnixMilli()})
		})
		if err != nil {
			return fmt.Errorf("db-table: change %q: %w", c.Name, err)
		}
	}
	return nil
}

package dbtable

import (
	"context"
	"database/sql"
	"sync"
	"testing"
)

func TestMigrate(t *testing.T) {
	type oldBook struct {
		ID    string `db:"id,key,size=40"`
		Price int64  `db:"price"`
	}
	type book struct {
		ID    string `db:"id,key,size=40"`
		Cents int64  `db:"cents"`
	}
	eachDatabase(t, func(t *testing.T, db *sql.DB, dialect, table string) {
		ctx := context.Background()
		t.Cleanup(func() { db.Exec("DELETE FROM nz_changes WHERE name LIKE '" + table + "%'") })
		old := Table[oldBook]{DB: db, Dialect: dialect, Name: table}
		now := Table[book]{DB: db, Dialect: dialect, Name: table}
		changes := []Change{
			{table + " cents", table, "UPDATE {t} SET price = price * 100"},
			{table + " name", table, "ALTER TABLE {t} RENAME COLUMN price TO cents"},
		}
		if err := old.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		if err := old.Insert(ctx, oldBook{"1", 5}); err != nil {
			t.Fatal(err)
		}
		var wait sync.WaitGroup
		for range 4 { // four servers start together
			wait.Go(func() {
				if err := Migrate(ctx, db, dialect, changes); err != nil {
					t.Error(err)
				}
			})
		}
		wait.Wait()
		if err := now.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		if all, err := now.Find(ctx, ""); err != nil || len(all) != 1 || all[0].Cents != 500 {
			t.Error(all, err)
		}

		// A wrong change stops, is not saved, and the ones before it stay.
		wrong := append(changes, Change{table + " more", table, "UPDATE {t} SET cents = cents + 1"}, Change{table + " wrong", table, "UPDATE {t} SET nothing = 1"})
		for range 2 {
			if Migrate(ctx, db, dialect, wrong) == nil {
				t.Error("a wrong change gives no error")
			}
		}
		if all, err := now.Find(ctx, ""); err != nil || all[0].Cents != 501 {
			t.Error(all, err)
		}

		// A new database has no table: later the change must not run on new data.
		if _, err := db.Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
		late := []Change{{table + " late", table, "UPDATE {t} SET cents = 0"}}
		if err := Migrate(ctx, db, dialect, late); err != nil {
			t.Fatal(err)
		}
		if err := now.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		if err := now.Insert(ctx, book{"2", 7}); err != nil {
			t.Fatal(err)
		}
		if err := Migrate(ctx, db, dialect, late); err != nil {
			t.Fatal(err)
		}
		if all, err := now.Find(ctx, ""); err != nil || len(all) != 1 || all[0].Cents != 7 {
			t.Error(all, err)
		}
	})
	for _, c := range [][]Change{{{"", "a", "x"}}, {{"a", "", "x"}}, {{"a", "b", ""}}, {{"a", "b", "x"}, {"a", "b", "y"}}} {
		if Migrate(t.Context(), nil, "sqlite", c) == nil {
			t.Error("accepted ", c)
		}
	}
}

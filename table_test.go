package dbtable

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestTable(t *testing.T) {
	eachDatabase(t, func(t *testing.T, db *sql.DB, dialect, name string) {
		ctx := context.Background()
		books := Table[second]{DB: db, Dialect: dialect, Name: name}
		if err := books.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		row := second{Shop: "a", ID: 1, Order: "ភ្នំពេញ?", Note: "", Price: 1.5, Active: true, Count: -3, Photo: []byte{0, 1}}
		if err := books.Insert(ctx, row); err != nil {
			t.Fatal(err)
		}
		stop := errors.New("stop")
		if err := Tx(ctx, db, func(tx *sql.Tx) error {
			if err := books.In(tx).Insert(ctx, second{Shop: "b", Photo: []byte{}}); err != nil {
				return err
			}
			if all, err := books.In(tx).Find(ctx, ""); err != nil || len(all) != 2 {
				t.Error(all, err)
			}
			return stop
		}); err != stop {
			t.Fatal(err)
		}
		n, err := books.Exec(ctx, "UPDATE {t} SET name = ?, note = ? WHERE shop = ? AND id = ?", "x", "y", "a", 1)
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
		all, err := books.Find(ctx, "WHERE shop = ? AND active = ?", "a", true)
		if err != nil || len(all) != 1 || all[0].Order != row.Order || all[0].Price != 1.5 || all[0].Count != -3 || all[0].Name != "x" || len(all[0].Photo) != 2 {
			t.Fatalf("%+v %v", all, err)
		}
	})
}

func TestEmbedded(t *testing.T) {
	type Size struct {
		W int64 `db:"w"`
	}
	type card struct {
		ID string `db:"id,key,size=10"`
		Size
		Name string `db:"name,size=10"`
	}
	eachDatabase(t, func(t *testing.T, db *sql.DB, dialect, name string) {
		cards := Table[card]{DB: db, Dialect: dialect, Name: name}
		row := card{ID: "a", Size: Size{W: 5}, Name: "x"}
		if err := errors.Join(cards.Sync(t.Context()), cards.Insert(t.Context(), row)); err != nil {
			t.Fatal(err)
		}
		if all, err := cards.Find(t.Context(), "WHERE w = ?", 5); err != nil || len(all) != 1 || all[0] != row {
			t.Fatal(all, err)
		}
	})
}

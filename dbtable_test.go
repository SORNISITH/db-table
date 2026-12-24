package dbtable

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	dbconnector "github.com/SORNISITH/db-connector"
)

type first struct {
	Shop  string `db:"shop,key,size=40"`
	ID    int64  `db:"id,key"`
	Order string `db:"order,size=100,index"`
	Old   string `db:"old"`
	Skip  time.Time
}

type second struct {
	Shop   string  `db:"shop,key,size=40"`
	ID     int64   `db:"id,key"`
	Order  string  `db:"order,size=200,index"`
	Note   string  `db:"note"`
	Name   string  `db:"name,size=100,index"`
	Price  float64 `db:"price"`
	Active bool    `db:"active"`
	Count  int     `db:"count"`
	Photo  []byte  `db:"photo"`
}

func TestSync(t *testing.T) {
	var log bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(before)
	eachDatabase(t, func(t *testing.T, db *sql.DB, dialect, table string) {
		ctx := context.Background()
		do := func(query string, args ...any) error {
			if dialect == "mysql" {
				query = strings.ReplaceAll(query, `"`, "`")
			}
			for n := 1; dialect == "postgres" && strings.Contains(query, "?"); n++ {
				query = strings.Replace(query, "?", fmt.Sprint("$", n), 1)
			}
			_, err := db.Exec(strings.ReplaceAll(query, "{t}", table), args...)
			return err
		}
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				if err := Sync(ctx, db, dialect, table, first{}); err != nil {
					t.Error("at the same time: ", err)
				}
			})
		}
		wg.Wait()
		if err := do(`INSERT INTO {t} (shop, id, "order", old) VALUES ('a', 1, 'ភ្នំពេញ', 'keep')`); err != nil {
			t.Fatal(err)
		}
		if do(`INSERT INTO {t} (shop, id) VALUES ('a', 1)`) == nil {
			t.Error("the key is not a key")
		}
		log.Reset()
		if err := Sync(ctx, db, dialect, table, first{}); err != nil || log.Len() > 0 {
			t.Errorf("a second time: %v %s", err, &log)
		}
		if err := Sync(ctx, db, dialect, table, first{}, Column{Name: "new1"}, Column{Name: "new2", Size: 9, Index: true}); err != nil {
			t.Error("two new columns: ", err)
		}
		if err := do("UPDATE {t} SET new1 = 'x', new2 = 'y'"); err != nil {
			t.Error("two new columns: ", err)
		}
		for range 2 {
			log.Reset()
			if err := Sync(ctx, db, dialect, table, &second{}, Column{Name: "code", Size: 50}); err != nil {
				t.Fatal(err)
			}
		}
		for _, text := range []string{"type is different", "text(200)", "not in the code", "column=old"} {
			if !strings.Contains(log.String(), text) {
				t.Errorf("no warning %q in %s", text, &log)
			}
		}
		if strings.Contains(log.String(), "column added") {
			t.Error("a column was added twice")
		}
		var order, old, note, code string
		var price float64
		var active bool
		var photo []byte
		read := func(id int) {
			t.Helper()
			query := fmt.Sprintf(`SELECT "order", old, note, code, price, active, photo FROM %s WHERE id = %d`, table, id)
			if dialect == "mysql" {
				query = strings.ReplaceAll(query, `"`, "`")
			}
			if err := db.QueryRow(query).Scan(&order, &old, &note, &code, &price, &active, &photo); err != nil {
				t.Fatal(err)
			}
		}
		if read(1); order != "ភ្នំពេញ" || old != "keep" || note+code != "" || price != 0 || active || len(photo) != 0 {
			t.Error("the old row changed: ", order, old, note, code, price, active, photo)
		}
		if err := do(`INSERT INTO {t} (shop, id, price, active, photo) VALUES (?, ?, ?, ?, ?)`, "a", 2, 1.5, true, []byte{0, 255}); err != nil {
			t.Fatal("a row without the other columns: ", err)
		}
		if read(2); price != 1.5 || !active || !bytes.Equal(photo, []byte{0, 255}) {
			t.Error(price, active, photo)
		}
		type unique struct {
			second
			Shop string `db:"shop,key,size=40"`
			ID   int64  `db:"id,key"`
			Mail string `db:"mail,size=100,unique"`
		}
		if Sync(ctx, db, dialect, table, unique{}) == nil {
			t.Error("two old rows have the same empty mail")
		}
		if err := do("DELETE FROM {t} WHERE id = 2"); err != nil {
			t.Fatal(err)
		}
		if err := Sync(ctx, db, dialect, table, unique{}); err != nil {
			t.Fatal("after a failed try: ", err)
		}
		if do("INSERT INTO {t} (shop, id, mail) VALUES ('b', 3, 'x')") != nil || do("INSERT INTO {t} (shop, id, mail) VALUES ('b', 4, 'x')") == nil {
			t.Error("unique does not work")
		}
		gone, cancel := context.WithCancel(ctx)
		cancel()
		if Sync(gone, db, dialect, table, first{}) == nil || Sync(ctx, db, dialect, table, first{}) != nil {
			t.Error("after a timeout")
		}
	})
}

func TestWrong(t *testing.T) {
	for want, model := range map[string]any{
		"struct": 1, "must be": nil, "UnixMilli": struct {
			A time.Time `db:"a,key"`
		}{}, "option key": struct {
			A string `db:"a,size=9"`
		}{}, "need size": struct {
			A string `db:"a,key"`
		}{}, "unknown option": struct {
			A string `db:"a,kye"`
		}{}, "wrong \"size=x\"": struct {
			A string `db:"a,size=x"`
		}{}, "wrong column": struct {
			A string `db:"a;b,key,size=9"`
		}{}, "two columns": struct {
			A int `db:"a,key"`
			B int `db:"a"`
		}{}, "only for texts": struct {
			A int `db:"a,key,size=9"`
		}{},
	} {
		if err := Sync(context.Background(), nil, "sqlite", "books", model); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	type ok struct {
		A int `db:"a,key"`
	}
	if Sync(context.Background(), nil, "oracle", "books", ok{}) == nil || Sync(context.Background(), nil, "sqlite", "a b", ok{}) == nil {
		t.Error("wrong dialect or table is accepted")
	}
}

func eachDatabase(t *testing.T, test func(t *testing.T, db *sql.DB, dialect, table string)) {
	for name, dsn := range map[string]string{
		"sqlite":   filepath.Join(t.TempDir(), "test.db"),
		"postgres": env("DB_TEST_POSTGRES_DSN", "postgres://nzshare:nzshare@127.0.0.1:5432/nzshare?sslmode=disable"),
		"mysql":    env("DB_TEST_MYSQL_DSN", "nzshare:nzshare@tcp(127.0.0.1:3306)/nzshare?parseTime=true"),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			db, err := dbconnector.Open(ctx, dbconnector.Config{Dialect: dbconnector.Dialect(name), DSN: dsn})
			if err != nil {
				if name == "sqlite" {
					t.Fatal(err)
				}
				t.Skip("no server: ", err)
			}
			table := fmt.Sprintf("nz_test_%d", time.Now().UnixNano()%1e10)
			t.Cleanup(func() {
				if _, err := db.DB.Exec("DROP TABLE IF EXISTS " + table); err != nil {
					t.Error(err)
				}
				db.Close()
			})
			test(t, db.DB, name, table)
		})
	}
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

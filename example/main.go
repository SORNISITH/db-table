// Demo of db-table: go run ./example, then open http://127.0.0.1:8174
package main

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"sync/atomic"
	"time"

	dbtable "github.com/SORNISITH/db-table"
	themeui "github.com/SORNISITH/theme-ui"
	"github.com/gin-gonic/gin"
	_ "modernc.org/sqlite"
)

//go:embed index.html
var pageText string

var page = template.Must(template.New("page").Parse(pageText))

// Book [Private]: model synced into SQLite by db-table.
type Book struct {
	ID         string `db:"id,key,size=40"`
	Title      string `db:"title,size=200,index"`
	PriceCents int64  `db:"price_cents"`
	CreatedAt  int64  `db:"created_at"`
}

// check [Private]: stops the demo on a setup error.
func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	db, err := sql.Open("sqlite", ":memory:")
	check(err)
	db.SetMaxOpenConns(1)
	defer db.Close()

	ctx := context.Background()
	books := dbtable.Table[Book]{DB: db, Dialect: "sqlite", Name: "books"}
	check(books.Sync(ctx))
	check(books.Insert(ctx, Book{ID: "b1", Title: "Go Patterns", PriceCents: 1200, CreatedAt: time.Now().UnixMilli()}))
	check(dbtable.Migrate(ctx, db, "sqlite", []dbtable.Change{
		{Name: "2026-12 demo seed discount", Table: "books", SQL: "UPDATE {t} SET price_cents = price_cents - 100"},
	}))

	var seq atomic.Int64
	r := gin.New()
	check(themeui.New(themeui.Config{Router: r, Pick: func(c *gin.Context) themeui.Theme {
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		return theme
	}}).Init())
	r.GET("/", func(c *gin.Context) {
		if name, set := c.GetQuery("theme"); set {
			if theme, ok := themeui.Find(name); ok {
				c.SetCookie("theme", theme.Name, 0, "/", "", false, true)
			} else {
				c.SetCookie("theme", "", -1, "/", "", false, true)
			}
			c.Redirect(http.StatusSeeOther, "/")
			return
		}
		name, _ := c.Cookie("theme")
		theme, _ := themeui.Find(name)
		c.Header("Content-Type", "text/html; charset=utf-8")
		if err := page.Execute(c.Writer, gin.H{"Themes": themeui.Themes, "Theme": theme}); err != nil {
			log.Print(err)
		}
	})
	r.GET("/api/books", func(c *gin.Context) {
		list, err := books.Find(c.Request.Context(), "ORDER BY created_at DESC")
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, list)
	})
	r.POST("/api/books", func(c *gin.Context) {
		var in struct {
			Title      string `json:"title"`
			PriceCents int64  `json:"price_cents"`
		}
		if err := c.ShouldBindJSON(&in); err != nil || in.Title == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "title is required"})
			return
		}
		b := Book{
			ID:         fmt.Sprintf("b-%d", seq.Add(1)+1),
			Title:      in.Title,
			PriceCents: in.PriceCents,
			CreatedAt:  time.Now().UnixMilli(),
		}
		if err := books.Insert(c.Request.Context(), b); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusCreated, b)
	})
	r.DELETE("/api/books/:id", func(c *gin.Context) {
		n, err := books.Exec(c.Request.Context(), "DELETE FROM {t} WHERE id = ?", c.Param("id"))
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"deleted": n})
	})
	check(r.Run("127.0.0.1:8174"))
}

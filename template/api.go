package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"llocal.app/kit"
)

// Every endpoint of the app is in this file, and web/src/app/api.ts mirrors it. Each one
// that writes tells open pages what changed (live.publish), and they read it again.

type item struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Note      string `json:"note"`
	Due       string `json:"due"`
	Done      bool   `json:"done"`
	By        string `json:"by"`
	CreatedAt string `json:"created_at"`
}

const itemColumns = `id, title, note, due, done, by_name, created_at`

func scanItem(row interface{ Scan(...any) error }) (item, error) {
	var it item
	err := row.Scan(&it.ID, &it.Title, &it.Note, &it.Due, &it.Done, &it.By, &it.CreatedAt)
	return it, err
}

func routes(app *kit.App, live *hub) {
	app.Get("/api/events", live.serve)
	app.Get("/api/items", listItems(app))
	app.Post("/api/items", addItem(app, live))
	app.Patch("/api/items/{id}", updateItem(app, live))
	app.Delete("/api/items/{id}", deleteItem(app, live))
}

func listItems(app *kit.App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := app.DB.QueryContext(r.Context(), `SELECT `+itemColumns+` FROM items ORDER BY done, due = '', due, id DESC`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rows.Close()
		items := []item{}
		for rows.Next() {
			it, err := scanItem(rows)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			items = append(items, it)
		}
		if err := rows.Err(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		kit.JSON(w, http.StatusOK, items)
	}
}

// itemInput is an item's fields as a request sends them; a field left out stays as it is.
type itemInput struct {
	Title *string `json:"title"`
	Note  *string `json:"note"`
	Due   *string `json:"due"`
	Done  *bool   `json:"done"`
}

// check trims what was sent and says what is wrong with it, in a sentence for the person. The
// limits are the form's in web/src/app/items.ts.
func (in *itemInput) check() string {
	if in.Title != nil {
		*in.Title = strings.TrimSpace(*in.Title)
		if *in.Title == "" || utf8.RuneCountInString(*in.Title) > 200 {
			return "Give the item a title of up to 200 characters."
		}
	}
	if in.Note != nil {
		*in.Note = strings.TrimSpace(*in.Note)
		if utf8.RuneCountInString(*in.Note) > 2000 {
			return "Keep the note to 2,000 characters or fewer."
		}
	}
	if in.Due != nil && *in.Due != "" {
		if _, err := time.Parse(time.DateOnly, *in.Due); err != nil {
			return "Give the due date as a day, like 2026-12-31."
		}
	}
	return ""
}

func addItem(app *kit.App, live *hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in itemInput
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Title == nil {
			http.Error(w, "Give the item a title.", http.StatusBadRequest)
			return
		}
		if msg := in.check(); msg != "" {
			http.Error(w, msg, http.StatusBadRequest)
			return
		}
		u := kit.CurrentUser(r)
		it, err := scanItem(app.DB.QueryRowContext(r.Context(),
			`INSERT INTO items (title, note, due, user_id, by_name) VALUES (?, COALESCE(?, ''), COALESCE(?, ''), ?, ?) RETURNING `+itemColumns,
			in.Title, in.Note, in.Due, u.ID, u.Name))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		live.publish("items")
		kit.JSON(w, http.StatusCreated, it)
	}
}

func updateItem(app *kit.App, live *hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in itemInput
		if json.NewDecoder(r.Body).Decode(&in) != nil || in == (itemInput{}) {
			http.Error(w, "Send what changed: the item’s title, note, due date or done.", http.StatusBadRequest)
			return
		}
		if msg := in.check(); msg != "" {
			http.Error(w, msg, http.StatusBadRequest)
			return
		}
		it, err := scanItem(app.DB.QueryRowContext(r.Context(),
			`UPDATE items SET title = COALESCE(?, title), note = COALESCE(?, note), due = COALESCE(?, due), done = COALESCE(?, done)
			 WHERE id = ? RETURNING `+itemColumns, in.Title, in.Note, in.Due, in.Done, r.PathValue("id")))
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "There’s no such item. Someone may have deleted it.", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		live.publish("items")
		kit.JSON(w, http.StatusOK, it)
	}
}

func deleteItem(app *kit.App, live *hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := app.DB.ExecContext(r.Context(), `DELETE FROM items WHERE id = ?`, r.PathValue("id"))
		var n int64
		if err == nil {
			n, err = res.RowsAffected()
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if n == 0 {
			http.Error(w, "There’s no such item. Someone may have deleted it.", http.StatusNotFound)
			return
		}
		live.publish("items")
		w.WriteHeader(http.StatusNoContent)
	}
}

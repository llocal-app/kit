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
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Note  string `json:"note"`
	Due   string `json:"due"`
	Done  bool   `json:"done"`
	// Photo is the name kit.SaveFile gave the item's photo, or "" for none.
	Photo     string `json:"photo"`
	By        string `json:"by"`
	CreatedAt string `json:"created_at"`
}

const itemColumns = `id, title, note, due, done, photo, by_name, created_at`

func scanItem(row interface{ Scan(...any) error }) (item, error) {
	var it item
	err := row.Scan(&it.ID, &it.Title, &it.Note, &it.Due, &it.Done, &it.Photo, &it.By, &it.CreatedAt)
	return it, err
}

// itemFile is a file someone added to an item, which goes with the item.
type itemFile struct {
	ID     int64 `json:"id"`
	ItemID int64 `json:"item_id"`
	// File is the name kit.SaveFile gave it; Name, the name it had on the person's device.
	File      string `json:"file"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	By        string `json:"by"`
	CreatedAt string `json:"created_at"`
}

const itemFileColumns = `id, item_id, file, name, size, by_name, created_at`

func scanItemFile(row interface{ Scan(...any) error }) (itemFile, error) {
	var f itemFile
	err := row.Scan(&f.ID, &f.ItemID, &f.File, &f.Name, &f.Size, &f.By, &f.CreatedAt)
	return f, err
}

func routes(app *kit.App, live *hub) {
	app.Get("/api/events", live.serve)
	app.Get("/api/items", listItems(app))
	app.Get("/api/items/{id}/photo/{name}", itemPhoto(app))
	app.Get("/api/item-files", listItemFiles(app))
	app.Get("/api/item-files/{id}/{name}", itemFileContent(app))
	// Every write is by someone signed in.
	writes := app.With(signedIn)
	writes.Post("/api/items", addItem(app, live))
	writes.Patch("/api/items/{id}", updateItem(app, live))
	writes.Delete("/api/items/{id}", deleteItem(app, live))
	writes.Put("/api/items/{id}/photo", setItemPhoto(app, live))
	writes.Delete("/api/items/{id}/photo", removeItemPhoto(app, live))
	writes.Post("/api/item-files", addItemFile(app, live))
	writes.Delete("/api/item-files/{id}", deleteItemFile(app, live))
}

// signedIn answers 401 to a write with no one signed in, as from a page open to the public:
// kit.CurrentUser(r) is never nil in a write.
func signedIn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if kit.CurrentUser(r) == nil {
			http.Error(w, "Sign in to make changes.", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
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
// limits are the form's in web/src/app/item-dialog.ts.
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
		answerItem(w, live, app.DB.QueryRowContext(r.Context(),
			`UPDATE items SET title = COALESCE(?, title), note = COALESCE(?, note), due = COALESCE(?, due), done = COALESCE(?, done)
			 WHERE id = ? RETURNING `+itemColumns, in.Title, in.Note, in.Due, in.Done, r.PathValue("id")))
	}
}

// setItemPhoto stores the photo a request sends as the item's. The one it replaces, like the
// photo of an item deleted, goes once no record names it (the kit sees to that).
func setItemPhoto(app *kit.App, live *hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !itemThere(w, r, app, r.PathValue("id")) {
			return
		}
		f, ok := app.SaveFile(w, r, kit.Photos)
		if !ok {
			return
		}
		answerItem(w, live, app.DB.QueryRowContext(r.Context(),
			`UPDATE items SET photo = ? WHERE id = ? RETURNING `+itemColumns, f.Name, r.PathValue("id")))
	}
}

func removeItemPhoto(app *kit.App, live *hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		answerItem(w, live, app.DB.QueryRowContext(r.Context(),
			`UPDATE items SET photo = '' WHERE id = ? RETURNING `+itemColumns, r.PathValue("id")))
	}
}

// itemPhoto sends an item's photo. Its address ends with the photo's name, so a browser keeps
// it until another replaces it.
func itemPhoto(app *kit.App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		app.ServeFile(w, r, `SELECT photo FROM items WHERE id = ? AND photo = ?`, r.PathValue("id"), r.PathValue("name"))
	}
}

// itemThere answers 404 when there is no such item. A route that stores a file asks it first,
// with the WHERE its write uses, so nothing is stored for a record the person can't change.
func itemThere(w http.ResponseWriter, r *http.Request, app *kit.App, id string) bool {
	var n int
	if err := app.DB.QueryRowContext(r.Context(), `SELECT count(*) FROM items WHERE id = ?`, id).Scan(&n); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return false
	}
	if n == 0 {
		http.Error(w, "There’s no such item. Someone may have deleted it.", http.StatusNotFound)
	}
	return n > 0
}

// answerItem answers a change to an item with the item as it now is, once open pages know.
func answerItem(w http.ResponseWriter, live *hub, row *sql.Row) {
	it, err := scanItem(row)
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

func deleteItem(app *kit.App, live *hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := app.DB.ExecContext(r.Context(), `DELETE FROM items WHERE id = ?`, r.PathValue("id"))
		if deleted(w, res, err, "There’s no such item. Someone may have deleted it.") {
			live.publish("items", "item-files")
		}
	}
}

func listItemFiles(app *kit.App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := app.DB.QueryContext(r.Context(), `SELECT `+itemFileColumns+` FROM item_files ORDER BY id`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rows.Close()
		files := []itemFile{}
		for rows.Next() {
			f, err := scanItemFile(rows)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			files = append(files, f)
		}
		if err := rows.Err(); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		kit.JSON(w, http.StatusOK, files)
	}
}

// addItemFile stores the file a request sends, for the item ?item= names.
func addItemFile(app *kit.App, live *hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !itemThere(w, r, app, r.URL.Query().Get("item")) {
			return
		}
		f, ok := app.SaveFile(w, r, kit.Documents)
		if !ok {
			return
		}
		u := kit.CurrentUser(r)
		added, err := scanItemFile(app.DB.QueryRowContext(r.Context(),
			`INSERT INTO item_files (item_id, file, name, size, user_id, by_name) SELECT id, ?, ?, ?, ?, ? FROM items WHERE id = ? RETURNING `+itemFileColumns,
			f.Name, f.Original, f.Size, u.ID, u.Name, r.URL.Query().Get("item")))
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "There’s no such item. Someone may have deleted it.", http.StatusNotFound)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		live.publish("item-files")
		kit.JSON(w, http.StatusCreated, added)
	}
}

func itemFileContent(app *kit.App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		app.ServeFile(w, r, `SELECT file, name FROM item_files WHERE id = ? AND file = ?`, r.PathValue("id"), r.PathValue("name"))
	}
}

func deleteItemFile(app *kit.App, live *hub) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		res, err := app.DB.ExecContext(r.Context(), `DELETE FROM item_files WHERE id = ?`, r.PathValue("id"))
		if deleted(w, res, err, "There’s no such file. Someone may have removed it.") {
			live.publish("item-files")
		}
	}
}

// deleted answers a delete: done, or missing when there was nothing to delete.
func deleted(w http.ResponseWriter, res sql.Result, err error, missing string) bool {
	var n int64
	if err == nil {
		n, err = res.RowsAffected()
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return false
	}
	if n == 0 {
		http.Error(w, missing, http.StatusNotFound)
		return false
	}
	w.WriteHeader(http.StatusNoContent)
	return true
}

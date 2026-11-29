package kit

import (
	"archive/zip"
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// A Kind is what an app takes for a file: its types, the most bytes, and the words for the
// person. A file's type is what its bytes are, never its name or what the browser says.
type Kind struct {
	// Types are the extensions SaveFile names files with: jpg, png, webp, gif, pdf, txt
	// (any UTF-8 text, a CSV among them), docx, xlsx, pptx.
	Types []string
	Max   int64
	// Noun is what the person calls one, "photo" or "file"; Names, what they may pick.
	Noun, Names string
}

var (
	// Photos: what a page sends once it has redrawn a photo is a JPEG well under this.
	Photos = Kind{[]string{"jpg", "png", "webp", "gif"}, 5 << 20, "photo", "a JPEG, PNG, WebP or GIF photo"}
	// Documents: photos, PDFs, text and CSV files, and Word, Excel and PowerPoint files.
	Documents = Kind{[]string{"jpg", "png", "webp", "gif", "pdf", "txt", "docx", "xlsx", "pptx"}, 10 << 20, "file",
		"a photo, a PDF, a text or CSV file, or a Word, Excel or PowerPoint file"}
)

// fileTypes are the types SaveFile takes, by the extension it names them with: what each is
// served as, and the other extensions its download may keep. Only photos show in a page.
var fileTypes = map[string]struct {
	media string
	also  []string
}{
	"jpg":  {"image/jpeg", []string{".jpeg"}},
	"png":  {"image/png", nil},
	"webp": {"image/webp", nil},
	"gif":  {"image/gif", nil},
	"pdf":  {"application/pdf", nil},
	"txt":  {"text/plain; charset=utf-8", []string{".csv", ".tsv", ".md"}},
	"docx": {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", nil},
	"xlsx": {"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", nil},
	"pptx": {"application/vnd.openxmlformats-officedocument.presentationml.presentation", nil},
}

// stored is a name SaveFile gives a file.
var stored = regexp.MustCompile(`[a-z2-7]{26}\.(?:jpg|png|webp|gif|pdf|txt|docx|xlsx|pptx)`)

// A File is one SaveFile stored.
type File struct {
	// Name is the name SaveFile gave it in app.Files, which a record keeps.
	Name string
	Size int64
	// Original is the name it had on the person's device, for showing it and its download.
	Original string
}

// SaveFile stores the file a request sends: its body is the file, and ?name= the name it had.
// The file is stored whole or not at all, under a name SaveFile makes. When it is too big, of
// a type k doesn't take, or there is no room left, SaveFile answers with a sentence for the
// person and returns false. A file no record names any more is removed by the kit.
func (a *App) SaveFile(w http.ResponseWriter, r *http.Request, k Kind) (File, bool) {
	body := bufio.NewReader(http.MaxBytesReader(w, r.Body, k.Max))
	head, _ := body.Peek(512)
	ext := sniff(head)
	wrong := fmt.Sprintf("That kind of %s can’t be added here. Pick %s.", k.Noun, k.Names)
	switch {
	case len(head) == 0:
		http.Error(w, fmt.Sprintf("That %s is empty.", k.Noun), http.StatusBadRequest)
		return File{}, false
	case ext != "zip" && !slices.Contains(k.Types, ext):
		http.Error(w, wrong, http.StatusUnsupportedMediaType)
		return File{}, false
	}
	base := strings.ToLower(rand.Text())
	part := base + ".part"
	size, err := func() (int64, error) {
		f, err := a.Files.OpenFile(part, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return 0, err
		}
		size, err := io.Copy(f, body)
		if err == nil {
			err = f.Sync()
		}
		if err == nil && ext == "zip" {
			ext = office(f, size)
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		return size, err
	}()
	name := base + "." + ext
	if err == nil && slices.Contains(k.Types, ext) {
		err = os.Rename(filepath.Join(a.Files.Name(), part), filepath.Join(a.Files.Name(), name))
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		http.Error(w, fmt.Sprintf("That %s is over %d MB, the most this app takes. Pick a smaller one.", k.Noun, k.Max>>20), http.StatusRequestEntityTooLarge)
	case errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT):
		http.Error(w, "This app’s storage is full. Remove files it no longer needs, or ask its owner for more room.", http.StatusInsufficientStorage)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	case !slices.Contains(k.Types, ext):
		http.Error(w, wrong, http.StatusUnsupportedMediaType)
	default:
		original := cleanName(r.URL.Query().Get("name"))
		if original == "" {
			original = k.Noun + "." + ext
		}
		return File{name, size, original}, true
	}
	a.Files.Remove(part)
	return File{}, false
}

// sniff is the extension for what a file's first bytes are: one of fileTypes, "zip" for a zip
// that may be an Office file, or "".
func sniff(head []byte) string {
	t := http.DetectContentType(head)
	if t == "application/zip" {
		return "zip"
	}
	for ext, ft := range fileTypes {
		if ft.media == t {
			return ext
		}
	}
	return ""
}

// office is which of Word, Excel or PowerPoint a zip file is, or "" for any other zip.
func office(f io.ReaderAt, size int64) string {
	z, err := zip.NewReader(f, size)
	if err != nil {
		return ""
	}
	for _, e := range z.File {
		switch e.Name {
		case "word/document.xml":
			return "docx"
		case "xl/workbook.xml":
			return "xlsx"
		case "ppt/presentation.xml":
			return "pptx"
		}
	}
	return ""
}

// cleanName is the last part of a name a device sent, without control characters, at most 200
// characters.
func cleanName(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, path.Base(strings.ReplaceAll(s, `\`, "/"))))
	if s == "." || s == "/" {
		return ""
	}
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	return s
}

// ServeFile answers with the file query finds, so the query is where the route checks that the
// person may see the record it belongs to. Its first column is the name SaveFile gave the file;
// a second, if it has one, the name it downloads as. A photo shows in the page, and when its
// address ends with its name, as it should, browsers keep it for good; anything else downloads,
// and no browser keeps a copy.
func (a *App) ServeFile(w http.ResponseWriter, r *http.Request, query string, args ...any) {
	rows, err := a.DB.QueryContext(r.Context(), query, args...)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var found, saved sql.NullString
	cols, err := rows.Columns()
	if err == nil && rows.Next() {
		err = rows.Scan([]any{&found, &saved}[:len(cols)]...)
	} else if err == nil {
		err = rows.Err()
	}
	// The read ends here, not with the download, which can be slow.
	rows.Close()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	name, download := found.String, saved.String
	if name == "" {
		http.Error(w, "There’s no such file. Someone may have removed it.", http.StatusNotFound)
		return
	}
	f, err := a.Files.Open(name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ext := strings.TrimPrefix(path.Ext(name), ".")
	t, known := fileTypes[ext]
	if !known {
		t.media = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", t.media)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	if strings.HasPrefix(t.media, "image/") {
		h.Set("Content-Disposition", "inline")
		h.Set("Cache-Control", "private, no-cache")
		if strings.HasSuffix(r.URL.Path, "/"+name) {
			h.Set("Cache-Control", "private, max-age=31536000, immutable")
		}
	} else {
		h.Set("Cache-Control", "private, no-store")
		download = cmp.Or(cleanName(download), name)
		if e := strings.ToLower(path.Ext(download)); known && e != "."+ext && !slices.Contains(t.also, e) {
			download += "." + ext
		}
		h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": download}))
	}
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// sweep removes each file SaveFile made that no value in the database names any more, once it
// is ten minutes old, so a file goes with its record, or once another replaces it, with no
// route removing it. The app's other files in app.Files stay.
func (a *App) sweep(ctx context.Context) error {
	entries, err := fs.ReadDir(a.Files.FS(), ".")
	if err != nil {
		return err
	}
	unused := map[string]bool{}
	for _, e := range entries {
		if !e.Type().IsRegular() || stored.FindString(e.Name()) != e.Name() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			return err
		}
		if time.Since(fi.ModTime()) > 10*time.Minute {
			unused[e.Name()] = true
		}
	}
	if len(unused) == 0 {
		return nil
	}
	// One read of the whole database, so a name an app moves from one table to another while
	// the sweep reads is seen in one of them. It doesn't hold the writer's turn: writes go on.
	conn, err := a.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	cols, err := conn.QueryContext(ctx, `SELECT m.name, c.name FROM sqlite_schema m JOIN pragma_table_info(m.name) c WHERE m.type = 'table'`)
	if err != nil {
		return err
	}
	defer cols.Close()
	var columns [][2]string
	for cols.Next() {
		var c [2]string
		if err := cols.Scan(&c[0], &c[1]); err != nil {
			return err
		}
		columns = append(columns, c)
	}
	if err := cols.Err(); err != nil {
		return err
	}
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	for _, c := range columns {
		rows, err := conn.QueryContext(ctx, fmt.Sprintf(`SELECT %s FROM %s WHERE typeof(%[1]s) = 'text'`, quote(c[1]), quote(c[0])))
		if err != nil {
			return err
		}
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				rows.Close()
				return err
			}
			for _, n := range stored.FindAllString(v, -1) {
				delete(unused, n)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	for n := range unused {
		if err := a.Files.Remove(n); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// sweeper sweeps when the app starts, a minute after a request that may have written, and
// every hour.
func (a *App) sweeper() {
	hourly := time.NewTicker(time.Hour)
	for {
		if err := a.sweep(context.Background()); err != nil {
			log.Printf("removing files no record names: %v", err)
		}
		time.Sleep(time.Minute)
		select {
		case <-a.wrote:
		case <-hourly.C:
		}
	}
}

// noteWrites tells the sweeper about each request that may have written.
func (a *App) noteWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			select {
			case a.wrote <- struct{}{}:
			default:
			}
		}
	})
}

// removeParts removes what SaveFile was writing when the app last stopped.
func removeParts(dir string) error {
	parts, err := filepath.Glob(filepath.Join(dir, "*.part"))
	for _, p := range parts {
		if err == nil {
			err = os.Remove(p)
		}
	}
	return err
}

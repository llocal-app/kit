package kit

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"image"
	"image/jpeg"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"llocal.app/kit/identity"
)

// filesApp is an app with a table of things that keep a file's name.
func filesApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "db/migrations"), 0o755)
	os.WriteFile(filepath.Join(dir, "llocal.json"), []byte(`{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`), 0o644)
	os.WriteFile(filepath.Join(dir, "db/migrations/001.sql"), []byte(`CREATE TABLE things (id INTEGER PRIMARY KEY, photo TEXT NOT NULL DEFAULT '', name TEXT NOT NULL DEFAULT '', note TEXT, size INTEGER)`), 0o644)
	pub, _, _ := ed25519.GenerateKey(nil)
	t.Chdir(dir)
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "https://things.acme.llocal.app")
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"k": pub}.JWKS()))
	t.Setenv("LLOCAL_DATA", filepath.Join(dir, "data"))
	a, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.DB.Close() })
	return a
}

func photo(t *testing.T) []byte {
	var b bytes.Buffer
	if err := jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func officeFile(t *testing.T, part string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, name := range []string{"[Content_Types].xml", part} {
		w, _ := z.Create(name)
		w.Write([]byte("<x/>"))
	}
	z.Close()
	return b.Bytes()
}

// save sends body to SaveFile as a page does, and gives what it stored or its answer.
func save(a *App, k Kind, name string, body []byte) (File, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	f, _ := a.SaveFile(w, httptest.NewRequest(http.MethodPost, "/api/things?name="+url.QueryEscape(name), bytes.NewReader(body)), k)
	return f, w
}

func TestSaveFile(t *testing.T) {
	a := filesApp(t)
	jpg := photo(t)
	small := Kind{Photos.Types, 1 << 20, "photo", Photos.Names}
	for _, tc := range []struct {
		what   string
		kind   Kind
		name   string
		body   []byte
		ext    string
		status int
		said   string
	}{
		{"a photo", Photos, "IMG_0042.JPG", jpg, "jpg", 200, ""},
		{"a name that climbs out", Photos, "../../etc/passwd", jpg, "jpg", 200, ""},
		{"a PDF", Documents, "quote.pdf", []byte("%PDF-1.7\n1 0 obj\n"), "pdf", 200, ""},
		{"a CSV", Documents, "stock.csv", []byte("name,count\nbeans,4\n"), "txt", 200, ""},
		{"a Word file", Documents, "letter.docx", officeFile(t, "word/document.xml"), "docx", 200, ""},
		{"a spreadsheet", Documents, "sums.xlsx", officeFile(t, "xl/workbook.xml"), "xlsx", 200, ""},
		{"a PDF as a photo", Photos, "quote.jpg", []byte("%PDF-1.7\n"), "", 415, "That kind of photo can’t be added here. Pick a JPEG, PNG, WebP or GIF photo."},
		{"a page called a photo", Photos, "cat.jpg", []byte("<!DOCTYPE html><script>alert(1)</script>"), "", 415, "can’t be added"},
		{"a page called a file", Documents, "notes.txt", []byte("<html><script>alert(1)</script>"), "", 415, "Pick a photo, a PDF"},
		{"a drawing", Photos, "logo.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), "", 415, "can’t be added"},
		{"a zip that isn't Office", Documents, "letter.docx", officeFile(t, "readme.txt"), "", 415, "can’t be added"},
		{"a program", Documents, "setup.exe", []byte("MZ\x90\x00\x03\x00\x00\x00"), "", 415, "can’t be added"},
		{"nothing", Documents, "empty.pdf", nil, "", 400, "That file is empty."},
		{"too much", small, "big.jpg", append(jpg, make([]byte, 1<<20)...), "", 413, "That photo is over 1 MB, the most this app takes. Pick a smaller one."},
	} {
		f, w := save(a, tc.kind, tc.name, tc.body)
		body := strings.TrimSpace(w.Body.String())
		if w.Code != tc.status || !strings.Contains(body, tc.said) {
			t.Errorf("%s: %d %q, want %d %q", tc.what, w.Code, body, tc.status, tc.said)
			continue
		}
		if tc.status != 200 {
			continue
		}
		if !stored.MatchString(f.Name) || !strings.HasSuffix(f.Name, "."+tc.ext) || f.Size != int64(len(tc.body)) {
			t.Errorf("%s: stored as %+v", tc.what, f)
		}
		if got, err := fs.ReadFile(a.Files.FS(), f.Name); err != nil || !bytes.Equal(got, tc.body) {
			t.Errorf("%s: stored %d bytes, %v", tc.what, len(got), err)
		}
	}
	if f, _ := save(a, Photos, "../../etc/passwd", jpg); f.Original != "passwd" || strings.Contains(f.Name, "passwd") {
		t.Errorf("a name that climbs out: %+v", f)
	}
	if f, _ := save(a, Photos, "", jpg); f.Original != "photo.jpg" {
		t.Errorf("no name: %q", f.Original)
	}
	entries, _ := os.ReadDir(a.Files.Name())
	for _, e := range entries {
		if !stored.MatchString(e.Name()) {
			t.Errorf("left %s behind", e.Name())
		}
	}
}

func TestServeFile(t *testing.T) {
	a := filesApp(t)
	jpg, _ := save(a, Photos, "cat.jpg", photo(t))
	pdf, _ := save(a, Documents, "Quote “May”.pdf", []byte("%PDF-1.7\n"))
	txt, _ := save(a, Documents, "notes.html", []byte("hello <script>alert(1)</script>"))
	csv, _ := save(a, Documents, "stock.csv", []byte("a,b\n"))
	a.DB.Exec(`INSERT INTO things (id, photo, name) VALUES (1, ?, ''), (2, ?, ?), (3, ?, ?), (4, ?, ?), (5, '', '')`,
		jpg.Name, pdf.Name, pdf.Original, txt.Name, txt.Original, csv.Name, csv.Original)
	serve := func(path string, id int) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		a.ServeFile(w, httptest.NewRequest(http.MethodGet, path, nil), `SELECT photo, name FROM things WHERE id = ?`, id)
		return w
	}
	for _, tc := range []struct {
		what, path               string
		id, status               int
		media, disposition, keep string
	}{
		{"a photo", "/api/things/1/photo/" + jpg.Name, 1, 200, "image/jpeg", "inline", "private, max-age=31536000, immutable"},
		{"a photo at another address", "/api/things/1/photo", 1, 200, "image/jpeg", "inline", "private, no-cache"},
		{"a PDF", "/api/things/2/" + pdf.Name, 2, 200, "application/pdf", `attachment; filename*=utf-8''Quote%20%E2%80%9CMay%E2%80%9D.pdf`, "private, no-store"},
		{"text named as a page", "/api/things/3/" + txt.Name, 3, 200, "text/plain; charset=utf-8", `attachment; filename=notes.html.txt`, "private, no-store"},
		{"a CSV", "/api/things/4/" + csv.Name, 4, 200, "text/plain; charset=utf-8", `attachment; filename=stock.csv`, "private, no-store"},
		{"a record with no file", "/api/things/5/photo", 5, 404, "text/plain; charset=utf-8", "", ""},
		{"no record", "/api/things/9/photo", 9, 404, "text/plain; charset=utf-8", "", ""},
	} {
		w := serve(tc.path, tc.id)
		h := w.Header()
		if w.Code != tc.status || h.Get("Content-Type") != tc.media || h.Get("Content-Disposition") != tc.disposition || h.Get("Cache-Control") != tc.keep {
			t.Errorf("%s: %d %q %q %q", tc.what, w.Code, h.Get("Content-Type"), h.Get("Content-Disposition"), h.Get("Cache-Control"))
		}
		if tc.status == 200 && (h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox")) {
			t.Errorf("%s: nosniff %q, policy %q", tc.what, h.Get("X-Content-Type-Options"), h.Get("Content-Security-Policy"))
		}
	}
	w := httptest.NewRecorder()
	a.ServeFile(w, httptest.NewRequest(http.MethodGet, "/api/things/5/form", nil), `SELECT note FROM things WHERE id = 5`)
	if w.Code != 404 {
		t.Errorf("a column never set: %d", w.Code)
	}
}

// stalled is a download that has started and goes no further until let go.
type stalled struct {
	*httptest.ResponseRecorder
	started, release chan struct{}
}

func (s stalled) Write(b []byte) (int, error) {
	select {
	case s.started <- struct{}{}:
	default:
	}
	<-s.release
	return s.ResponseRecorder.Write(b)
}

func TestServeFileLetsGoOfTheDatabase(t *testing.T) {
	a := filesApp(t)
	pdf, _ := save(a, Documents, "quote.pdf", []byte("%PDF-1.7\n"))
	a.DB.Exec(`INSERT INTO things (id, photo) VALUES (1, ?)`, pdf.Name)
	w := stalled{httptest.NewRecorder(), make(chan struct{}, 1), make(chan struct{})}
	done := make(chan struct{})
	go func() {
		a.ServeFile(w, httptest.NewRequest(http.MethodGet, "/api/things/1/"+pdf.Name, nil), `SELECT photo FROM things WHERE id = 1`)
		close(done)
	}()
	<-w.started
	if inUse := a.DB.Stats().InUse; inUse != 0 {
		t.Errorf("a download holds %d database connections", inUse)
	}
	close(w.release)
	<-done
}

func TestSweep(t *testing.T) {
	a := filesApp(t)
	old := time.Now().Add(-time.Hour)
	file := func(name string, at time.Time) string {
		os.WriteFile(filepath.Join(a.Files.Name(), name), []byte("x"), 0o644)
		os.Chtimes(filepath.Join(a.Files.Name(), name), at, at)
		return name
	}
	kept := file("aaaaaaaaaaaaaaaaaaaaaaaaaa.jpg", old)
	inText := file("bbbbbbbbbbbbbbbbbbbbbbbbbb.pdf", old)
	gone := file("cccccccccccccccccccccccccc.png", old)
	fresh := file("dddddddddddddddddddddddddd.png", time.Now())
	own := file("photo-7.jpg", old)
	a.DB.Exec(`INSERT INTO things (photo, note) VALUES (?, ?)`, kept, `["/api/things/1/`+inText+`"]`)
	if err := a.sweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{kept: true, inText: true, gone: false, fresh: true, own: true} {
		if _, err := os.Stat(filepath.Join(a.Files.Name(), name)); (err == nil) != want {
			t.Errorf("%s: kept %v, want %v", name, err == nil, want)
		}
	}

	part := filepath.Join(a.Files.Name(), "eeeeeeeeeeeeeeeeeeeeeeeeee.part")
	os.WriteFile(part, []byte("half"), 0o644)
	if err := removeParts(a.Files.Name()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(part); err == nil {
		t.Error("a file half written stayed")
	}
}

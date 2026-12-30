package kit

import (
	"crypto/ed25519"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"llocal.app/kit/identity"
)

func TestApp(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"llocal.json":                `{"shape": "standard", "base": "go", "start": "./server", "port": 8080, "static": "web", "public_paths": ["/in"], "keyed_paths": [{"path": "/in", "key": "path"}]}`,
		"web/index.html":             "<p>index</p>",
		"web/app.js":                 "app()",
		"db/migrations/001_init.sql": "CREATE TABLE notes (id INTEGER PRIMARY KEY);",
	} {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	t.Chdir(dir)
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "https://notes.acme.llocal.app")
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"k": pub}.JWKS()))
	t.Setenv("LLOCAL_DATA", filepath.Join(dir, "data"))

	a, err := open()
	if err != nil {
		t.Fatal(err)
	}
	a.Get("/api/me", func(w http.ResponseWriter, r *http.Request) { JSON(w, http.StatusOK, CurrentUser(r)) })
	a.Get("/api/fail", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "database is locked", http.StatusInternalServerError)
	})
	a.Get("/in/{key}", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no room", http.StatusInternalServerError) })
	a.Route("/api/v1", func(r chi.Router) { r.Get("/ok", func(w http.ResponseWriter, r *http.Request) {}) })
	a.mount()
	var logged strings.Builder
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	if _, err := a.DB.Exec("INSERT INTO notes DEFAULT VALUES"); err != nil {
		t.Fatalf("migration not applied: %v", err)
	}
	if f, err := a.Files.Create("a.txt"); err != nil {
		t.Fatal(err)
	} else {
		f.Close()
	}
	if _, err := a.Files.Create("../escape.txt"); err == nil {
		t.Error("Files let a name escape /data/files")
	}

	token := func(aud string) string {
		return identity.Sign("k", key, identity.Claims{Subject: "u_1", Audience: aud, Expires: time.Now().Add(time.Minute).Unix(), Name: "Dana", Groups: []string{"finance"}})
	}
	for _, tc := range []struct {
		path, token string
		status      int
		body        string
	}{
		{"/healthz", "", 200, "ok"},
		{"/api/me", "", 200, "null"},
		{"/api/me", token("notes.acme.llocal.app"), 200, `"id":"u_1"`},
		{"/api/me", token("payroll.acme.llocal.app"), 401, "identity: token is for"},
		{"/api/missing", "", 404, "not found"},
		{"/api/v1/missing", "", 404, "not found"},
		{"/in/SECRET", "", 500, "no room"},
		{"/api/fail", "", 500, "database is locked"},
		{"/app.js", "", 200, "app()"},
		{"/", "", 200, "<p>index</p>"},
		{"/notes/7", "", 200, "<p>index</p>"},
		{"/gone.js", "", 404, "not found"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		if tc.token != "" {
			req.Header.Set(identity.Header, tc.token)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		body, _ := io.ReadAll(w.Body)
		if w.Code != tc.status || !strings.Contains(string(body), tc.body) {
			t.Errorf("GET %s: %d %q, want %d with %q", tc.path, w.Code, body, tc.status, tc.body)
		}
		if none := w.Header().Get("X-LLocal-Route") == "none"; none != strings.HasSuffix(tc.path, "/missing") {
			t.Errorf("GET %s: X-LLocal-Route none is %v", tc.path, none)
		}
	}
	if strings.Count(logged.String(), "answered") != 2 || !strings.Contains(logged.String(), "GET /in/ answered 500: no room\n") || !strings.HasSuffix(logged.String(), "GET /api/fail answered 500: database is locked\n") {
		t.Errorf("logged %q, want only the failures, and no key", logged.String())
	}
}

// A browser that has seen a later version is given the one that is there, which is older, and what isn't there is no page.
func TestTheFrontEndIsOfTheVersionThereIs(t *testing.T) {
	dir := t.TempDir()
	lay := func(version string, at time.Time) {
		for _, name := range []string{"index.html", "app.js", "logo.png", "main-4GyQy2oE.js", "about/index.html"} {
			os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
			if err := os.WriteFile(filepath.Join(dir, name), []byte(name+" "+version), 0o644); err != nil {
				t.Fatal(err)
			}
			os.Chtimes(filepath.Join(dir, name), at, at)
		}
	}
	ask := func(path string, header map[string]string) *httptest.ResponseRecorder {
		r, w := httptest.NewRequest("GET", path, nil), httptest.NewRecorder()
		for name, value := range header {
			r.Header.Set(name, value)
		}
		spa(dir)(w, r)
		return w
	}
	now := time.Now()
	lay("2", now)
	later := map[string]string{"/": ask("/", nil).Header().Get("ETag"), "/app.js": ask("/app.js", nil).Header().Get("ETag")}
	lay("1", now.Add(-time.Hour))
	opens, before := map[string]string{"Accept": "text/html,*/*;q=0.8"}, map[string]string{"If-Modified-Since": now.UTC().Format(http.TimeFormat)}
	const anew, week = "no-cache", "private, max-age=604800"
	for _, x := range []struct {
		path   string
		header map[string]string
		status int
		body   string
		keeps  string
	}{
		{"/", nil, 200, "index.html 1", anew},
		{"/", map[string]string{"If-None-Match": later["/"]}, 200, "index.html 1", anew},
		{"/", before, 200, "index.html 1", anew},
		{"/", map[string]string{"If-None-Match": ask("/", nil).Header().Get("ETag")}, 304, "", anew},
		{"/people/ada@acme.com", nil, 200, "index.html 1", anew},
		{"/about", nil, 200, "index.html 1", anew},
		{"/app.js", map[string]string{"If-None-Match": later["/app.js"]}, 200, "app.js 1", anew},
		{"/app.js", before, 200, "app.js 1", anew},
		{"/main-4GyQy2oE.js", nil, 200, "main-4GyQy2oE.js 1", week},
		{"/main-0000000A.js", nil, 404, "404 page not found\n", ""},
		{"/gone/Logo.PNG", nil, 404, "404 page not found\n", ""},
		{"/files/plan.png", opens, 200, "index.html 1", anew},
	} {
		if w := ask(x.path, x.header); w.Code != x.status || w.Body.String() != x.body || w.Header().Get("Cache-Control") != x.keeps {
			t.Errorf("%s with %v: %d %q, kept by %q", x.path, x.header, w.Code, w.Body, w.Header().Get("Cache-Control"))
		}
	}
}

// A schedule's route answers only llocal's call to it, and a schedule's token is no person.
func TestScheduled(t *testing.T) {
	t.Chdir(t.TempDir())
	os.WriteFile("llocal.json", []byte(`{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`), 0o644)
	pub, key, _ := ed25519.GenerateKey(nil)
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "https://notes.acme.llocal.app")
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"k": pub}.JWKS()))
	t.Setenv("LLOCAL_DATA", t.TempDir())
	a, err := open()
	if err != nil {
		t.Fatal(err)
	}
	a.With(a.Scheduled).Post("/api/tasks/nightly", func(w http.ResponseWriter, r *http.Request) {
		JSON(w, http.StatusOK, CurrentUser(r))
	})
	a.Get("/api/me", func(w http.ResponseWriter, r *http.Request) { JSON(w, http.StatusOK, CurrentUser(r)) })
	a.mount()

	now := time.Now()
	schedule := func(aud, path string) string {
		return identity.SignSchedule("k", key, identity.Schedule{Audience: aud, Path: path, IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()})
	}
	person := identity.Sign("k", key, identity.Claims{Subject: "u_1", Audience: "notes.acme.llocal.app", Expires: now.Add(time.Minute).Unix()})
	for _, tc := range []struct {
		method, path, header, token string
		status                      int
		body                        string
	}{
		{"POST", "/api/tasks/nightly", identity.ScheduleHeader, schedule("notes.acme.llocal.app", "/api/tasks/nightly"), 200, "null"},
		{"POST", "/api/tasks/nightly", "", "", 403, "only llocal's schedule calls this: no token"},
		{"POST", "/api/tasks/nightly", identity.ScheduleHeader, schedule("payroll.acme.llocal.app", "/api/tasks/nightly"), 403, "token is for"},
		{"POST", "/api/tasks/nightly", identity.ScheduleHeader, schedule("notes.acme.llocal.app", "/api/tasks/weekly"), 403, "token is for"},
		{"POST", "/api/tasks/nightly", identity.ScheduleHeader, person, 403, "not a"},
		{"POST", "/api/tasks/nightly", identity.Header, person, 403, "no token"},
		{"GET", "/api/me", identity.Header, schedule("notes.acme.llocal.app", "/api/me"), 401, "identity: token is a"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.header != "" {
			req.Header.Set(tc.header, tc.token)
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) {
			t.Errorf("%s %s with %s: %d %q, want %d with %q", tc.method, tc.path, tc.header, w.Code, w.Body, tc.status, tc.body)
		}
	}
}

func TestOpenNeedsSettings(t *testing.T) {
	t.Chdir(t.TempDir())
	os.WriteFile("llocal.json", []byte(`{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`), 0o644)
	if _, err := open(); err == nil || err.Error() != "PORT is not set" {
		t.Fatalf("err = %v", err)
	}
}

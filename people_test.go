package kit

import (
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"llocal.app/kit/identity"
)

// newApp opens an app in a folder of its own with migrations, and answers it with the key that
// signs for it.
func newApp(t *testing.T, recipe string, migrations map[string]string) (*App, ed25519.PrivateKey) {
	t.Helper()
	a, key, err := openWith(t, recipe, migrations)
	if err != nil {
		t.Fatal(err)
	}
	return a, key
}

const withRoles = `{"shape": "standard", "base": "go", "start": "./server", "port": 8080,
  "roles": [{"name": "Sales", "title": "Sales rep", "default": true}, {"name": "Manager", "title": "Manager"}]}`

func TestRolesAndPeople(t *testing.T) {
	a, key := newApp(t, withRoles, map[string]string{
		"001_deals.sql": "CREATE TABLE deal (id INTEGER PRIMARY KEY, owner_id INTEGER NOT NULL REFERENCES _user(id)) STRICT;",
	})
	a.Get("/api/me", func(w http.ResponseWriter, r *http.Request) {
		u := CurrentUser(r)
		if u.Has("Manager") {
			w.Header().Set("X-Manager", "yes")
		}
		JSON(w, http.StatusOK, u)
	})
	a.Post("/api/deals", func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.DB.ExecContext(r.Context(), `INSERT INTO deal (owner_id) VALUES (?)`, CurrentUser(r).Number); err != nil {
			http.Error(w, err.Error(), 500)
		}
	})
	a.mount()
	ask := func(method, path string, c identity.Claims) *httptest.ResponseRecorder {
		c.Audience, c.Expires = "crm.acme.llocal.app", time.Now().Add(time.Minute).Unix()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set(identity.Header, identity.Sign("k", key, c))
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		return w
	}
	send := func(body, token string) int {
		req := httptest.NewRequest("POST", identity.PeoplePath, strings.NewReader(body))
		req.Header.Set(identity.PeopleHeader, token)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		return w.Code
	}
	signed := func(body string) string {
		now := time.Now()
		return identity.SignPeople("k", key, identity.People{Audience: "crm.acme.llocal.app", Digest: identity.Digest([]byte(body)), IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()})
	}
	here := func() (ids []string) {
		people, err := a.People(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range people {
			ids = append(ids, p.ID)
		}
		return ids
	}
	dana := identity.Claims{Subject: "u_dana", Name: "Dana", Email: "dana@acme.com", Roles: []string{"Sales"}}
	w := ask("GET", "/api/me", dana)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"number":1`) || !strings.Contains(w.Body.String(), `"roles":["Sales"]`) || w.Header().Get("X-Manager") != "" {
		t.Fatalf("Dana's first visit: %d %s", w.Code, w.Body)
	}
	if w := ask("POST", "/api/deals", dana); w.Code != 200 {
		t.Fatalf("a deal owned by Dana's number: %d %s", w.Code, w.Body)
	}
	// Only llocal's list says who is here: until one names her, Dana has a number for the app's
	// rows and her identity's roles, and is none of the people an app may pick.
	if ids := here(); len(ids) != 0 {
		t.Fatalf("before llocal's list, People = %v", ids)
	}
	first := `{"people": [{"id": "u_dana", "name": "Dana", "email": "dana@acme.com", "roles": ["Sales"], "groups": []}], "groups": [], "forgotten": []}`
	if code := send(first, signed(first)); code != 204 || !slices.Equal(here(), []string{"u_dana"}) {
		t.Fatalf("llocal's first list: %d, People = %v", code, here())
	}

	// Once known, a request writes nothing; a change at llocal is written once.
	was := turns.Load()
	ask("GET", "/api/me", dana)
	if turns.Load() != was {
		t.Error("a second visit with nothing changed took the writer's turn")
	}
	dana.Roles = []string{"Sales", "Manager"}
	if w := ask("GET", "/api/me", dana); w.Header().Get("X-Manager") != "yes" || !strings.Contains(w.Body.String(), `"number":1`) {
		t.Errorf("Dana made a manager: %s", w.Body)
	}
	var held string
	a.DB.QueryRow(`SELECT group_concat(role) FROM (SELECT role FROM _user_role WHERE user_id = 1 ORDER BY role)`).Scan(&held)
	if held != "Manager,Sales" {
		t.Errorf("_user_role holds %q", held)
	}

	// llocal's call: Dana stays, Lee arrives in a group, Sam was here and is gone, Kim's account was deleted.
	ask("GET", "/api/me", identity.Claims{Subject: "u_sam", Name: "Sam", Email: "sam@acme.com", Outside: true})
	var outside bool
	if a.DB.QueryRow(`SELECT outside FROM _user WHERE llocal_id = 'u_sam'`).Scan(&outside); !outside {
		t.Error("Sam, from outside, isn't until llocal's list says so")
	}
	ask("GET", "/api/me", identity.Claims{Subject: "u_kim", Name: "Kim", Email: "kim@acme.com"})
	body := `{"people": [
	    {"id": "u_dana", "name": "Dana", "email": "dana@acme.com", "owner": true, "roles": ["Manager", "Sales"], "groups": ["g_sales"]},
	    {"id": "u_lee", "name": "Lee", "email": "lee@acme.com", "roles": ["Sales"], "groups": ["g_sales"]}],
	  "groups": [{"id": "g_sales", "name": "Sales team"}],
	  "forgotten": ["u_kim"]}`
	if code := send(body, signed(`{"people": []}`)); code != 403 {
		t.Errorf("a call signed for another body: %d", code)
	}
	if code := send(body, signed(body)); code != 204 {
		t.Fatalf("llocal's call: %d", code)
	}
	people, err := a.People(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(people) != 2 || people[0].Name != "Dana" || !people[0].Owner || !people[0].Has("Manager") || people[1].Name != "Lee" ||
		!slices.Equal(people[1].Groups, []string{"Sales team"}) || people[1].Number == 0 {
		t.Errorf("People = %+v", people)
	}
	for _, tc := range []struct {
		id, name, email string
		gone            bool
	}{{"u_sam", "Sam", "sam@acme.com", true}, {"u_kim", "", "", true}, {"u_dana", "Dana", "dana@acme.com", false}} {
		var name, email string
		var gone bool
		var roles int
		if err := a.DB.QueryRow(`SELECT name, email, gone_at IS NOT NULL, (SELECT count(*) FROM _user_role WHERE user_id = _user.id) FROM _user WHERE llocal_id = ?`, tc.id).Scan(&name, &email, &gone, &roles); err != nil {
			t.Fatalf("%s: %v", tc.id, err)
		}
		if name != tc.name || email != tc.email || gone != tc.gone || gone && roles != 0 {
			t.Errorf("%s: %q %q gone %v with %d roles", tc.id, name, email, gone, roles)
		}
	}

	// Someone the list left out, or never named, visits signed in: they keep their number and
	// their identity's roles, and stay gone.
	for _, c := range []identity.Claims{{Subject: "u_sam", Name: "Sam", Email: "sam@acme.com", Roles: []string{"Manager"}}, {Subject: "u_pat", Name: "Pat", Email: "pat@else.com", Guest: true, Roles: []string{"Sales"}}} {
		w := ask("GET", "/api/me", c)
		var got User
		json.Unmarshal(w.Body.Bytes(), &got)
		var number int64
		a.DB.QueryRow(`SELECT id FROM _user WHERE llocal_id = ? AND gone_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM _user_role WHERE user_id = _user.id)`, c.Subject).Scan(&number)
		if got.Number == 0 || got.Number != number || got.Name != c.Name || !slices.Equal(got.Roles, c.Roles) || slices.Contains(here(), c.Subject) {
			t.Errorf("%s on no list: %s, row %d, People %v", c.Subject, w.Body, number, here())
		}
	}

	// llocal's look, which only reads, is never one of the app's people: not on a visit, which
	// takes no turn at the writer, and not on llocal's call.
	was = turns.Load()
	if w := ask("GET", "/api/me", identity.Claims{Subject: identity.LookSubject, Name: "llocal look", Email: "look@llocal.app", Guest: true}); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"number":0`) || turns.Load() != was {
		t.Errorf("the look's visit: %d %s, wrote %v", w.Code, w.Body, turns.Load() != was)
	}
	look := strings.Replace(body, `"people": [`, `"people": [{"id": "`+identity.LookSubject+`", "name": "llocal look", "email": "look@llocal.app", "roles": [], "groups": []},`, 1)
	if code := send(look, signed(look)); code != 204 {
		t.Fatalf("llocal's call naming the look: %d", code)
	}
	var looks int
	a.DB.QueryRow(`SELECT count(*) FROM _user WHERE llocal_id = ?`, identity.LookSubject).Scan(&looks)
	if looks != 0 {
		t.Error("the look was kept as one of the app's people")
	}

	// The group goes: it is marked, and nobody is in it.
	body = `{"people": [{"id": "u_dana", "name": "Dana", "email": "dana@acme.com", "owner": true, "roles": ["Manager", "Sales"], "groups": []}], "groups": [], "forgotten": []}`
	if code := send(body, signed(body)); code != 204 {
		t.Fatalf("llocal's second call: %d", code)
	}
	var gone bool
	var in, users int
	a.DB.QueryRow(`SELECT gone_at IS NOT NULL, (SELECT count(*) FROM _user_group), (SELECT count(*) FROM _user) FROM _group`).Scan(&gone, &in, &users)
	if !gone || in != 0 || users != 5 {
		t.Errorf("the group gone: %v, %d in it, %d people kept", gone, in, users)
	}
	// Rows never go, so the deal still points at Dana's.
	var owner string
	if err := a.DB.QueryRow(`SELECT u.llocal_id FROM deal d JOIN _user u ON u.id = d.owner_id`).Scan(&owner); err != nil || owner != "u_dana" {
		t.Errorf("the deal's owner: %q, %v", owner, err)
	}
}

// A connection the pool opens later writes nothing to the file: while a write is in hand it
// would wait for the lock and fail, and a request that only reads would be seen to write.
func TestOpeningAConnectionWritesNothing(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	first, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	version := func() (v int64) {
		if err := first.QueryRowContext(t.Context(), "PRAGMA data_version").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	var mode int64
	if err := first.QueryRowContext(t.Context(), "PRAGMA auto_vacuum").Scan(&mode); err != nil || mode != 2 {
		t.Fatalf("a new file's auto_vacuum = %d, want 2 (%v)", mode, err)
	}
	tx, err := first.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	second, err := db.Conn(t.Context())
	if err != nil {
		t.Fatalf("a connection opened during a write: %v", err)
	}
	defer second.Close()
	if err := second.PingContext(t.Context()); err != nil || time.Since(began) > time.Second {
		t.Fatalf("a connection opened during a write took %s (%v)", time.Since(began), err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	before := version()
	for range 4 {
		c, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := c.PingContext(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if after := version(); after != before {
		t.Errorf("opening connections changed the file: data_version %d, then %d", before, after)
	}
}

// A new file is made with the settings the kit promises, on every connection.
func TestDatabaseSettings(t *testing.T) {
	a, _ := newApp(t, `{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`, nil)
	if a.DB.Stats().MaxOpenConnections != 6 {
		t.Errorf("at most %d connections", a.DB.Stats().MaxOpenConnections)
	}
	conns := []*sql.Conn{}
	for range 6 {
		c, err := a.DB.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	for i, c := range conns {
		for pragma, want := range map[string]int64{"auto_vacuum": 2, "synchronous": 1, "journal_size_limit": 67108864, "foreign_keys": 1,
			"busy_timeout": 5000, "secure_delete": 2, "cache_size": -8000} {
			var got int64
			if err := c.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil || got != want {
				t.Errorf("connection %d: %s = %d, want %d (%v)", i, pragma, got, want, err)
			}
		}
		var mode string
		c.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&mode)
		if mode != "wal" {
			t.Errorf("connection %d: journal_mode %s", i, mode)
		}
	}
	for _, c := range conns {
		c.Close()
	}
	if tmp := os.Getenv("SQLITE_TMPDIR"); tmp != filepath.Join(os.Getenv("LLOCAL_DATA"), "tmp") {
		t.Errorf("SQLITE_TMPDIR = %q", tmp)
	}
}

// The tmp folder is emptied at start.
func TestTmpEmptied(t *testing.T) {
	data := t.TempDir()
	os.MkdirAll(filepath.Join(data, "tmp"), 0o755)
	os.WriteFile(filepath.Join(data, "tmp", "etilqs_left"), nil, 0o644)
	t.Setenv("SQLITE_TMPDIR", "")
	if err := tmpDir(data); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(filepath.Join(data, "tmp")); len(left) != 0 || os.Getenv("SQLITE_TMPDIR") != filepath.Join(data, "tmp") {
		t.Errorf("left %v, SQLITE_TMPDIR %q", left, os.Getenv("SQLITE_TMPDIR"))
	}
}

func TestMigrationForeignKeys(t *testing.T) {
	recipe := `{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`
	parent := "CREATE TABLE account (id INTEGER PRIMARY KEY, name TEXT);\n" +
		"CREATE TABLE person (id INTEGER PRIMARY KEY, account_id INTEGER REFERENCES account(id) ON DELETE CASCADE);\n" +
		"CREATE TABLE note (id INTEGER PRIMARY KEY, account_id INTEGER REFERENCES account(id));\n" +
		"INSERT INTO account VALUES (1, 'Acme'); INSERT INTO person VALUES (1, 1); INSERT INTO note VALUES (1, 1);"
	// As today: a migration that asks nothing rebuilds a table others point at and keeps their rows.
	rebuild := "CREATE TABLE account_new (id INTEGER PRIMARY KEY, name TEXT NOT NULL DEFAULT '');\n" +
		"INSERT INTO account_new SELECT id, name FROM account; DROP TABLE account; ALTER TABLE account_new RENAME TO account;"
	a, _ := newApp(t, recipe, map[string]string{"001.sql": parent, "002.sql": rebuild})
	var n int
	a.DB.QueryRow(`SELECT count(*) FROM person`).Scan(&n)
	if n != 1 {
		t.Errorf("a rebuild asking nothing left %d people of 1", n)
	}
	// As today: it checks the whole file after.
	if _, _, err := openWith(t, recipe, map[string]string{"001.sql": parent, "002.sql": "INSERT INTO note VALUES (2, 9);"}); err == nil ||
		!strings.Contains(err.Error(), "left rows in note") {
		t.Errorf("a broken note: %v", err)
	}
	// foreign_keys=on: the migration's own delete cascades, and nothing is checked after it.
	a, _ = newApp(t, recipe, map[string]string{"001.sql": parent, "002.sql": "-- kit: foreign_keys=on\nDELETE FROM person; DELETE FROM note; DELETE FROM account;"})
	a.DB.QueryRow(`SELECT count(*) FROM person`).Scan(&n)
	if n != 0 {
		t.Errorf("foreign keys on: %d people left", n)
	}
	if _, _, err := openWith(t, recipe, map[string]string{"001.sql": parent, "002.sql": "-- kit: foreign_keys=on\nINSERT INTO note VALUES (2, 9);"}); err == nil ||
		!strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
		t.Errorf("a broken note with foreign keys on: %v", err)
	}
	// foreign_key_check: only the tables named, here by both migrations of a first start.
	checked := "-- kit: foreign_key_check=person\n" + parent
	broken := "-- A note that points at nothing.\n-- kit: foreign_key_check=person\nINSERT INTO note VALUES (2, 9);"
	if _, _, err := openWith(t, recipe, map[string]string{"001.sql": checked, "002.sql": broken}); err != nil {
		t.Errorf("a check of person alone: %v", err)
	}
	broken = strings.Replace(broken, "=person", "=person, note", 1)
	if _, _, err := openWith(t, recipe, map[string]string{"001.sql": checked, "002.sql": broken}); err == nil || !strings.Contains(err.Error(), "left rows in note") {
		t.Errorf("a check of note: %v", err)
	}
	if _, _, err := openWith(t, recipe, map[string]string{"001.sql": "-- kit: foreign_keys=off\nSELECT 1;"}); err == nil || !strings.Contains(err.Error(), "kit: line") {
		t.Errorf("an unknown kit: line: %v", err)
	}
}

// openWith is open in a folder of its own with these migrations.
func openWith(t *testing.T, recipe string, migrations map[string]string) (*App, ed25519.PrivateKey, error) {
	dir := t.TempDir()
	t.Chdir(dir)
	os.WriteFile("llocal.json", []byte(recipe), 0o644)
	os.MkdirAll("db/migrations", 0o755)
	for name, body := range migrations {
		os.WriteFile(filepath.Join("db/migrations", name), []byte(body), 0o644)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "https://crm.acme.llocal.app")
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"k": pub}.JWKS()))
	t.Setenv("LLOCAL_DATA", filepath.Join(dir, "data"))
	a, err := open()
	if err == nil {
		t.Cleanup(func() { a.DB.Close() })
	}
	return a, key, err
}

// An app that has a table of its own named like one of the kit's stops with a sentence, never
// writing the kit's people into it.
func TestAnAppsOwnUserTable(t *testing.T) {
	recipe := `{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "data"), 0o755)
	db, err := sql.Open("sqlite", filepath.Join(dir, "data", "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE _user (id INTEGER PRIMARY KEY, email TEXT)`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	t.Chdir(dir)
	os.WriteFile("llocal.json", []byte(recipe), 0o644)
	pub, _, _ := ed25519.GenerateKey(nil)
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "https://crm.acme.llocal.app")
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"k": pub}.JWKS()))
	t.Setenv("LLOCAL_DATA", filepath.Join(dir, "data"))
	if _, err := open(); err == nil || !strings.Contains(err.Error(), "rename the app's table") {
		t.Errorf("an existing file with the app's own _user: %v", err)
	}
	if _, _, err := openWith(t, recipe, map[string]string{"001.sql": "CREATE TABLE _group (id INTEGER PRIMARY KEY, title TEXT);"}); err == nil ||
		!strings.Contains(err.Error(), "name the app's table otherwise") {
		t.Errorf("a migration that makes _group: %v", err)
	}
	// The same tables made as the kit makes them, as an app that stood in for the kit did, are the kit's.
	if _, _, err := openWith(t, recipe, map[string]string{"001.sql": peopleTables}); err != nil {
		t.Errorf("the kit's own shape: %v", err)
	}
}

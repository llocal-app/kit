package kit

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"llocal.app/kit/identity"
)

const notesHost = "notes.acme.llocal.app"

// notesApp is an app with notes and a tool on each of its routes, and the key its people
// are signed with.
func notesApp(t *testing.T) (*App, ed25519.PrivateKey) {
	t.Chdir(t.TempDir())
	os.WriteFile("llocal.json", []byte(`{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`), 0o644)
	os.MkdirAll("db/migrations", 0o755)
	os.WriteFile("db/migrations/001_notes.sql", []byte(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL, by_name TEXT NOT NULL, via TEXT NOT NULL);`), 0o644)
	pub, key, _ := ed25519.GenerateKey(nil)
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "https://"+notesHost)
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"k": pub}.JWKS()))
	t.Setenv("LLOCAL_DATA", t.TempDir())
	t.Setenv("LLOCAL_CHECK", "1")
	a, err := open()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.DB.Close() })
	fail := func(w http.ResponseWriter, err error) { http.Error(w, err.Error(), http.StatusInternalServerError) }
	type note struct {
		ID   int64  `json:"id"`
		Body string `json:"body"`
		By   string `json:"by"`
		Via  string `json:"via"`
	}
	a.Get("/api/notes", func(w http.ResponseWriter, r *http.Request) {
		// A route may read its body whatever its method: a tool's request has one, as a browser's has.
		io.Copy(io.Discard, r.Body)
		rows, err := a.DB.QueryContext(r.Context(), `SELECT id, body, by_name, via FROM notes WHERE body LIKE '%' || ? || '%' ORDER BY id`, r.URL.Query().Get("q"))
		if err != nil {
			fail(w, err)
			return
		}
		defer rows.Close()
		notes := []note{}
		for rows.Next() {
			var n note
			rows.Scan(&n.ID, &n.Body, &n.By, &n.Via)
			notes = append(notes, n)
		}
		JSON(w, http.StatusOK, notes)
	})
	a.Post("/api/notes", func(w http.ResponseWriter, r *http.Request) {
		var n note
		if json.NewDecoder(r.Body).Decode(&n) != nil || n.Body == "" {
			http.Error(w, "Give the note some words.", http.StatusBadRequest)
			return
		}
		u := CurrentUser(r)
		err := a.DB.QueryRowContext(r.Context(), `INSERT INTO notes (body, by_name, via) VALUES (?, ?, ?) RETURNING id, body, by_name, via`,
			n.Body, u.Name, u.Agent).Scan(&n.ID, &n.Body, &n.By, &n.Via)
		if err != nil {
			fail(w, err)
			return
		}
		JSON(w, http.StatusCreated, n)
	})
	a.Patch("/api/notes/{id}", func(w http.ResponseWriter, r *http.Request) {
		var n note
		json.NewDecoder(r.Body).Decode(&n)
		res, err := a.DB.ExecContext(r.Context(), `UPDATE notes SET body = ? WHERE id = ?`, n.Body, r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		if changed, _ := res.RowsAffected(); changed == 0 {
			http.Error(w, "There’s no such note.", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	managers := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !slices.Contains(CurrentUser(r).Groups, "managers") {
				http.Error(w, "Only managers can clear the notes.", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	a.With(managers).Delete("/api/notes", func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.DB.ExecContext(r.Context(), `DELETE FROM notes`); err != nil {
			fail(w, err)
		}
	})
	// A read that records who looked, which a request that only reads must not.
	a.Get("/api/notes/count", func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.DB.ExecContext(r.Context(), `INSERT INTO notes (body, by_name, via) VALUES ('counted', ?, '')`, CurrentUser(r).Name); err != nil {
			fail(w, err)
			return
		}
		w.Write([]byte("1"))
	})
	// The same, as a query with no RETURNING.
	a.Get("/api/notes/seen", func(w http.ResponseWriter, r *http.Request) {
		if err := a.DB.QueryRowContext(r.Context(), `INSERT INTO notes (body, by_name, via) VALUES ('seen', ?, '')`, CurrentUser(r).Name).Err(); err != nil {
			fail(w, err)
		}
	})
	long := func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strings.Repeat("0123456789", toolCap/10+1)))
	}
	a.Get("/api/long", long)
	a.Post("/api/long", long)
	a.Post("/api/import", long)

	type body struct {
		Body string `json:"body" jsonschema:"the note's words"`
	}
	a.Tool("GET /api/notes", Tool{Name: "list_notes", Title: "List notes", Description: "Every note, oldest first, or those with q in them.", Input: struct {
		Q string `json:"q,omitempty" jsonschema:"words to look for"`
	}{}})
	a.Tool("POST /api/notes", Tool{Name: "add_note", Title: "Add a note", Description: "Adds a note, signed with the person's name.", Input: body{}})
	a.Tool("PATCH /api/notes/{id}", Tool{Name: "change_note", Description: "Changes a note's words.", Input: struct {
		ID int64 `json:"id"`
		body
	}{}})
	a.Tool("DELETE /api/notes", Tool{Name: "clear_notes", Description: "Removes every note. Only managers can."})
	a.Tool("GET /api/notes/count", Tool{Name: "count_notes", Description: "How many notes there are."})
	a.Tool("GET /api/notes/seen", Tool{Name: "see_notes", Description: "Notes that the person saw them."})
	a.Tool("GET /api/long", Tool{Name: "read_long", Description: "A long answer."})
	a.Tool("POST /api/long", Tool{Name: "write_long", Description: "A change with a long answer."})
	if err := a.bind(); err != nil {
		t.Fatal(err)
	}
	a.mount()
	return a, key
}

// ask sends the door one MCP request as the claims' person, and answers its HTTP status and
// what it said.
func ask(a *App, key ed25519.PrivateKey, c identity.Claims, header map[string]string, body string) (int, string) {
	r := httptest.NewRequest(http.MethodPost, "/_mcp", strings.NewReader(body))
	if c.Subject != "" {
		c.Audience, c.Expires = notesHost, time.Now().Add(time.Minute).Unix()
		r.Header.Set(identity.Header, identity.Sign("k", key, c))
	}
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	return w.Code, strings.TrimSpace(w.Body.String())
}

var danasAgent = identity.Claims{Subject: "u_1", Name: "Dana", Agent: "Claude Code"}

// use calls a tool as Dana's agent, in the protocol's newest form, and answers what the tool
// said and whether it failed.
func use(t *testing.T, a *App, key ed25519.PrivateKey, c identity.Claims, name, arguments string) (string, bool) {
	t.Helper()
	status, body := ask(a, key, c, map[string]string{"Mcp-Protocol-Version": protocol, "Mcp-Method": "tools/call", "Mcp-Name": name},
		fmt.Sprintf(`{"jsonrpc": "2.0", "id": 7, "method": "tools/call", "params": {"name": %q, "arguments": %s, "_meta": {"io.modelcontextprotocol/protocolVersion": %q}}}`, name, arguments, protocol))
	var out struct {
		Result struct {
			Type    string `json:"resultType"`
			Content []struct{ Type, Text string }
			IsError bool
		}
	}
	if err := json.Unmarshal([]byte(body), &out); status != 200 || err != nil || out.Result.Type != "complete" || len(out.Result.Content) != 1 || out.Result.Content[0].Type != "text" {
		t.Fatalf("%s: %d %s", name, status, body)
	}
	return out.Result.Content[0].Text, out.Result.IsError
}

// The door answers only a person's AI agent, in the protocol as it is now and as a client
// that still opens with initialize speaks it, and llocal's words, each with one tool.
func TestTheDoor(t *testing.T) {
	a, key := notesApp(t)
	alone := map[string]string{"Mcp-Protocol-Version": protocol}
	meta := `"_meta": {"io.modelcontextprotocol/protocolVersion": "2026-07-28"}`
	word := func(w string) identity.Claims { return identity.Claims{Subject: "u_1", Word: w} }
	call := func(tool string) string {
		return `{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "` + tool + `"}}`
	}
	for _, tc := range []struct {
		what   string
		who    identity.Claims
		header map[string]string
		body   string
		status int
		said   string
	}{
		{"nobody", identity.Claims{}, nil, `{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}`, 403, "only a person's AI agent"},
		{"a browser's request", identity.Claims{Subject: "u_1", Owner: true}, nil, `{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}`, 403, "only a person's AI agent"},
		{"another site's page", danasAgent, map[string]string{"Origin": "https://evil.example"}, `{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}`, 403, "Another site"},
		{"the app's own page", danasAgent, map[string]string{"Origin": "https://" + notesHost}, `{"jsonrpc": "2.0", "id": 1, "method": "ping"}`, 200, `"result":{`},
		{"no request", danasAgent, nil, `[]`, 400, `"code":-32600`},
		{"a notification", danasAgent, nil, `{"jsonrpc": "2.0", "method": "notifications/initialized"}`, 202, ""},
		{"initialize", danasAgent, nil, `{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "c", "version": "1"}}}`,
			200, `"protocolVersion":"2025-06-18","resultType":"complete","serverInfo":{"name":"notes.acme.llocal.app","version":"1"}`},
		{"initialize, at a version the door doesn't open with", danasAgent, nil, `{"jsonrpc": "2.0", "id": "a", "method": "initialize", "params": {"protocolVersion": "2026-07-28"}}`, 200, `"id":"a","result":{"_meta":{"io.modelcontextprotocol/serverInfo":{"name":"notes.acme.llocal.app","version":"1"}},"capabilities":{"tools":{}},"protocolVersion":"2025-11-25"`},
		{"its tools, after initialize", danasAgent, map[string]string{"Mcp-Protocol-Version": "2025-06-18"}, `{"jsonrpc": "2.0", "id": 2, "method": "tools/list"}`, 200, `"name":"add_note","title":"Add a note"`},
		{"an unknown method, after initialize", danasAgent, nil, `{"jsonrpc": "2.0", "id": 2, "method": "resources/list"}`, 200, `"error":{"code":-32601,"message":"Method not found: resources/list"}`},
		{"discover", danasAgent, map[string]string{"Mcp-Protocol-Version": protocol, "Mcp-Method": "server/discover"}, `{"jsonrpc": "2.0", "id": 1, "method": "server/discover", "params": {` + meta + `}}`,
			200, `"cacheScope":"public","capabilities":{"tools":{}},"resultType":"complete","supportedVersions":["2026-07-28","2025-11-25","2025-06-18","2025-03-26"],"ttlMs":300000`},
		{"its tools", danasAgent, map[string]string{"Mcp-Protocol-Version": protocol, "Mcp-Method": "tools/list"}, `{"jsonrpc": "2.0", "id": 1, "method": "tools/list", "params": {` + meta + `}}`,
			200, `{"name":"list_notes","title":"List notes","description":"Every note, oldest first, or those with q in them.","inputSchema":{"additionalProperties":false,"properties":{"q":{"description":"words to look for","type":"string"}},"required":[],"type":"object"},"annotations":{"readOnlyHint":true},"_meta":{"app.llocal/route":"GET /api/notes"}}`},
		{"a header that says another method", danasAgent, map[string]string{"Mcp-Protocol-Version": protocol, "Mcp-Method": "tools/list"}, `{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "clear_notes", ` + meta + `}}`, 400, `"code":-32020`},
		{"a header that names another tool", danasAgent, map[string]string{"Mcp-Protocol-Version": protocol, "Mcp-Method": "tools/call", "Mcp-Name": "list_notes"}, `{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "clear_notes", ` + meta + `}}`, 400, `"code":-32020`},
		{"a tool's name in base64", danasAgent, map[string]string{"Mcp-Protocol-Version": protocol, "Mcp-Method": "tools/call", "Mcp-Name": "=?base64?bGlzdF9ub3Rlcw==?="}, `{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "list_notes", ` + meta + `}}`, 200, `"text":"[]"`},
		{"no version in the body", danasAgent, alone, `{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}`, 400, `"code":-32020`},
		{"no version in the headers", danasAgent, map[string]string{"Mcp-Method": "tools/list"}, `{"jsonrpc": "2.0", "id": 1, "method": "tools/list", "params": {` + meta + `}}`, 400, `"code":-32020`},
		{"a version to come", danasAgent, map[string]string{"Mcp-Protocol-Version": "2027-01-01", "Mcp-Method": "tools/list"}, `{"jsonrpc": "2.0", "id": 1, "method": "tools/list", "params": {"_meta": {"io.modelcontextprotocol/protocolVersion": "2027-01-01"}}}`,
			400, `"error":{"code":-32022,"message":"Unsupported protocol version","data":{"requested":"2027-01-01","supported":["2026-07-28","2025-11-25","2025-06-18","2025-03-26"]}}`},
		{"an unknown method", danasAgent, map[string]string{"Mcp-Protocol-Version": protocol, "Mcp-Method": "prompts/list"}, `{"jsonrpc": "2.0", "id": 1, "method": "prompts/list", "params": {` + meta + `}}`, 404, `"code":-32601`},
		{"an unknown tool", danasAgent, nil, `{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": {"name": "drop_tables"}}`, 200, `"error":{"code":-32602,"message":"Unknown tool: drop_tables"}`},
		{"a word", word("list_notes"), nil, call("list_notes"), 200, `"text":"[]"`},
		{"a word that opens another tool", word("list_notes"), nil, call("read_long"), 200, "Unknown tool: read_long"},
		{"a word for a tool that changes things", word("add_note"), nil, call("add_note"), 200, "Unknown tool: add_note"},
		{"a word whose tool writes", word("count_notes"), nil, call("count_notes"), 200, "it tried to write to the app's database, which was refused"},
		{"a search as llocal before words signs it", identity.Claims{Subject: "u_1", Search: true}, nil, call("list_notes"), 200, "Unknown tool: list_notes"},
	} {
		status, body := ask(a, key, tc.who, tc.header, tc.body)
		if status != tc.status || !strings.Contains(body, tc.said) {
			t.Errorf("%s: %d %s, want %d with %s", tc.what, status, body, tc.status, tc.said)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/_mcp", nil)
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "POST" {
		t.Errorf("GET: %d, Allow %q", w.Code, w.Header().Get("Allow"))
	}
}

// A tool is its route, as the person: it does what they may do and no more, its arguments
// reach the route as a browser would send them, and what the route says is what it says.
func TestAToolIsItsRoute(t *testing.T) {
	a, key := notesApp(t)
	lee := identity.Claims{Subject: "u_2", Name: "Lee", Agent: "Codex", Groups: []string{"managers"}}
	for _, tc := range []struct {
		what, tool, arguments string
		who                   identity.Claims
		said                  string
		failed                bool
		// turn: it takes the writer's turn, or, for a tool that reads, tries to.
		turn bool
	}{
		{"a change", "add_note", `{"body": "Order paper"}`, danasAgent, `{"id":1,"body":"Order paper","by":"Dana","via":"Claude Code"}`, false, true},
		{"another person's", "add_note", `{"body": "Fix the sign"}`, lee, `{"id":2,"body":"Fix the sign","by":"Lee","via":"Codex"}`, false, true},
		{"what the route refuses, in its words", "add_note", `{}`, danasAgent, "Give the note some words.", true, false},
		{"an argument in the path", "change_note", `{"id": 2, "body": "Fix the big sign"}`, danasAgent, "Done.", false, true},
		{"a path with nothing to fill it", "change_note", `{"body": "x"}`, danasAgent, "change_note needs id.", true, false},
		{"a record that isn't there", "change_note", `{"id": 12345678901, "body": "x"}`, danasAgent, "There’s no such note.", true, true},
		{"a read", "list_notes", `{}`, danasAgent, `[{"id":1,"body":"Order paper","by":"Dana","via":"Claude Code"},{"id":2,"body":"Fix the big sign","by":"Lee","via":"Codex"}]`, false, false},
		{"an argument in the query", "list_notes", `{"q": "sign & more"}`, danasAgent, `[]`, false, false},
		{"an argument a query can't carry", "list_notes", `{"q": {"text": "sign"}}`, danasAgent, "list_notes takes q as text", true, false},
		{"another", "list_notes", `{"q": "big sign"}`, danasAgent, `[{"id":2,"body":"Fix the big sign","by":"Lee","via":"Codex"}]`, false, false},
		{"what only a manager may do", "clear_notes", `{}`, danasAgent, "Only managers can clear the notes.", true, false},
		{"a read too long to take in", "read_long", `{}`, danasAgent, "Narrow the ask", true, false},
		{"a change with an answer too long to pass on", "write_long", `{}`, danasAgent, "Done. The app's answer is left out", false, false},
		{"a read that writes", "count_notes", `{}`, danasAgent, "count_notes only reads, and it tried to write to the app's database, which was refused.", true, true},
		{"a read that writes with a query", "see_notes", `{}`, danasAgent, "see_notes only reads, and it tried to write", true, true},
		{"what a manager may do", "clear_notes", `{}`, lee, "Done.", false, true},
		{"nothing left", "list_notes", `{}`, danasAgent, `[]`, false, false},
	} {
		before := turns.Load()
		said, failed := use(t, a, key, tc.who, tc.tool, tc.arguments)
		if !strings.Contains(said, tc.said) || failed != tc.failed {
			t.Errorf("%s: %s said %q, failed %v; want %q, failed %v", tc.what, tc.tool, said, failed, tc.said, tc.failed)
		}
		if turn := turns.Load() != before; turn != tc.turn {
			t.Errorf("%s: took the writer's turn: %v", tc.what, turn)
		}
	}
	// The read that writes wrote nothing: the manager's clear left no note.
	var n int
	if err := a.DB.QueryRow(`SELECT count(*) FROM notes`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d notes left, %v", n, err)
	}
	// In a browser the same route is free to: only a tool that reads is held to it.
	r := httptest.NewRequest(http.MethodGet, "/api/notes/count", nil)
	r.Header.Set(identity.Header, identity.Sign("k", key, identity.Claims{Subject: "u_1", Audience: notesHost, Expires: time.Now().Add(time.Minute).Unix()}))
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Errorf("the route in a browser: %d %s", w.Code, w.Body)
	}
	// llocal's checker is told which routes change things with no tool.
	r = httptest.NewRequest(http.MethodPost, "/_mcp", strings.NewReader(`{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}`))
	r.Header.Set(identity.Header, identity.Sign("k", key, identity.Claims{Subject: "u_1", Audience: notesHost, Expires: time.Now().Add(time.Minute).Unix(), Agent: "llocal-check"}))
	w = httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if got := w.Header().Get("X-LLocal-Untooled"); got != "POST /api/import" {
		t.Errorf("routes with no tool: %q", got)
	}
}

func TestAToolThatIsWrongStopsTheApp(t *testing.T) {
	a, _ := notesApp(t)
	for want, tc := range map[string]struct {
		route string
		tool  Tool
	}{
		"its name must be":           {"GET /api/notes", Tool{Name: "List Notes", Description: "x"}},
		"another tool has that name": {"GET /api/notes", Tool{Name: "list_notes", Description: "x"}},
		"it needs a description":     {"GET /api/notes", Tool{Name: "notes"}},
		"a method and a path":        {"/api/notes", Tool{Name: "notes", Description: "x"}},
		"must be a struct":           {"GET /api/notes", Tool{Name: "notes", Description: "x", Input: "q"}},
		`"type": "object"`:           {"GET /api/notes", Tool{Name: "notes", Description: "x", Input: json.RawMessage(`{"type": "string"}`)}},
		"needs a field named id":     {"PATCH /api/notes/{id}", Tool{Name: "notes", Description: "x"}},
	} {
		if err := a.addTool(tc.route, tc.tool); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s %+v: %v, want %q", tc.route, tc.tool, err, want)
		}
	}
	a.Tool("PATCH /api/notes/{note}", Tool{Name: "rename_note", Description: "x", Input: json.RawMessage(`{"type": "object", "properties": {"note": {"type": "integer"}}}`)})
	if err := a.bind(); err == nil || !strings.Contains(err.Error(), `tool "rename_note": the app has no route PATCH /api/notes/{note}`) {
		t.Errorf("a tool with no route: %v", err)
	}
}

func TestInputSchema(t *testing.T) {
	type place struct {
		City string `json:"city"`
	}
	type base struct {
		Note *string `json:"note" jsonschema:"what to say"`
	}
	s, err := inputSchema(&struct {
		base
		ID      int64             `json:"id"`
		Price   float64           `json:"price,omitempty"`
		Done    bool              `json:"done"`
		Tags    []string          `json:"tags"`
		Places  []place           `json:"places,omitempty"`
		Labels  map[string]string `json:"labels,omitzero"`
		Due     time.Time         `json:"due"`
		Any     any               `json:"any"`
		Skipped string            `json:"-"`
		Plain   string
		hidden  string
	}{})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(s)
	want := `{"additionalProperties":false,"properties":{"Plain":{"type":"string"},"any":{},"done":{"type":"boolean"},"due":{"format":"date-time","type":"string"},"id":{"type":"integer"},` +
		`"labels":{"additionalProperties":{"type":"string"},"type":"object"},"note":{"description":"what to say","type":"string"},` +
		`"places":{"items":{"properties":{"city":{"type":"string"}},"required":["city"],"type":"object"},"type":"array"},"price":{"type":"number"},"tags":{"items":{"type":"string"},"type":"array"}},` +
		`"required":["id","done","tags","due","any","Plain"],"type":"object"}`
	if string(got) != want {
		t.Errorf("schema:\n%s\nwant:\n%s", got, want)
	}
}

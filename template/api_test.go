package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"llocal.app/kit"
	"llocal.app/kit/identity"
)

// The template's own tests: llocal hands an app the template without them.

// sample is the template's app on an empty database, and a token for Dana, an Editor unless
// roles say otherwise: her browser's, or, with agent, her AI agent's.
func sample(t *testing.T) (*kit.App, func(agent string, roles ...string) string) {
	pub, key, _ := ed25519.GenerateKey(nil)
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "https://team.example.llocal.app")
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"k": pub}.JWKS()))
	t.Setenv("LLOCAL_DATA", t.TempDir())
	app := kit.New()
	t.Cleanup(func() { app.DB.Close() })
	routes(app, newHub())
	return app, func(agent string, roles ...string) string {
		if roles == nil {
			roles = []string{"Editor"}
		}
		return identity.Sign("k", key, identity.Claims{Subject: "u_1", Audience: "team.example.llocal.app", Expires: time.Now().Add(time.Minute).Unix(), Name: "Dana", Agent: agent, Roles: roles})
	}
}

// A Viewer reads the items and changes none.
func TestOnlyEditorsChange(t *testing.T) {
	app, dana := sample(t)
	for _, tc := range []struct {
		method, path string
		status       int
	}{{"POST", "/api/items", 403}, {"GET", "/api/items", 200}} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"title": "Fix the sign"}`))
		r.Header.Set(identity.Header, dana("", "Viewer"))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != tc.status {
			t.Errorf("a Viewer's %s %s: %d %s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}

func TestAFileWaitsForItsRecord(t *testing.T) {
	app, dana := sample(t)
	var photo bytes.Buffer
	jpeg.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil)
	send := func(method, path, body string, signed bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if signed {
			r.Header.Set(identity.Header, dana(""))
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		return w
	}
	stored := func() int {
		entries, _ := os.ReadDir(app.Files.Name())
		return len(entries)
	}
	for _, tc := range []struct {
		what, method, path, body string
		signed                   bool
		status, files            int
		said                     string
	}{
		{"a write with no one signed in", "POST", "/api/items", `{"title": "Fix the sign"}`, false, 401, 0, "Sign in to make changes."},
		{"an item", "POST", "/api/items", `{"title": "Fix the sign"}`, true, 201, 0, `"title":"Fix the sign"`},
		{"a photo for no item", "PUT", "/api/items/9/photo", photo.String(), true, 404, 0, "There’s no such item."},
		{"a file for no item", "POST", "/api/item-files?item=9&name=quote.pdf", "%PDF-1.7\n", true, 404, 0, "There’s no such item."},
		{"a photo with no one signed in", "PUT", "/api/items/1/photo", photo.String(), false, 401, 0, "Sign in"},
		{"a photo for the item", "PUT", "/api/items/1/photo?name=sign.jpg", photo.String(), true, 200, 1, `"photo":"`},
		{"a file for the item", "POST", "/api/item-files?item=1&name=quote.pdf", "%PDF-1.7\n", true, 201, 2, `"name":"quote.pdf"`},
		{"its files", "GET", "/api/item-files?item=1", "", true, 200, 2, `"name":"quote.pdf"`},
		{"another item's files", "GET", "/api/item-files?item=2", "", true, 200, 2, `[]`},
		{"everyone's files", "GET", "/api/item-files", "", true, 200, 2, `"name":"quote.pdf"`},
	} {
		w := send(tc.method, tc.path, tc.body, tc.signed)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.said) || stored() != tc.files {
			t.Errorf("%s: %d %q, %d files stored; want %d %q, %d", tc.what, w.Code, w.Body.String(), stored(), tc.status, tc.said, tc.files)
		}
	}
}

// What a person does with the items on a screen, their AI agent does through the tools, as
// them.
func TestAnAgentUsesTheItems(t *testing.T) {
	app, dana := sample(t)
	use := func(method, params string) (text string, failed bool, body string) {
		r := httptest.NewRequest("POST", "/_mcp", strings.NewReader(fmt.Sprintf(`{"jsonrpc": "2.0", "id": 1, "method": %q, "params": %s}`, method, params)))
		r.Header.Set(identity.Header, dana("Claude Code"))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		var out struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		json.Unmarshal(w.Body.Bytes(), &out)
		if len(out.Result.Content) > 0 {
			text = out.Result.Content[0].Text
		}
		return text, out.Result.IsError, w.Body.String()
	}
	_, _, listed := use("tools/list", `{}`)
	for _, name := range []string{"list_items", "add_item", "change_item", "delete_item", "remove_item_photo", "list_item_files", "delete_item_file"} {
		if !strings.Contains(listed, `"name":"`+name+`"`) {
			t.Errorf("no tool %s in %s", name, listed)
		}
	}
	if want := `"name":"change_item","title":"Change an item"`; !strings.Contains(listed, want) || !strings.Contains(listed, `"required":["id"]`) || strings.Count(listed, `"readOnlyHint":true`) != 2 {
		t.Errorf("the tools as listed: %s", listed)
	}
	for _, tc := range []struct {
		what, tool, arguments, said string
		failed                      bool
	}{
		{"nothing yet", "list_items", `{}`, `[]`, false},
		{"an item with no title", "add_item", `{"note": "by the door"}`, "Give the item a title.", true},
		{"an item", "add_item", `{"title": "Fix the sign", "due": "2026-12-31"}`, `{"id":1,"title":"Fix the sign","note":"","due":"2026-12-31","done":false,"photo":"","by":"Dana"`, false},
		{"another", "add_item", `{"title": "Order paper", "note": "A4, two boxes"}`, `{"id":2,`, false},
		{"a change", "change_item", `{"id": 1, "done": true}`, `{"id":1,"title":"Fix the sign","note":"","due":"2026-12-31","done":true`, false},
		{"a change with nothing in it", "change_item", `{"id": 1}`, "Send what changed", true},
		{"a change to no item", "change_item", `{"id": 9, "done": true}`, "There’s no such item.", true},
		{"the items, by a word", "list_items", `{"q": "boxes"}`, `[{"id":2,"title":"Order paper"`, false},
		{"its photo", "remove_item_photo", `{"id": 2}`, `{"id":2,`, false},
		{"its files", "list_item_files", `{"item": 2}`, `[]`, false},
		{"a file that isn't there", "delete_item_file", `{"id": 3}`, "There’s no such file.", true},
		{"a delete", "delete_item", `{"id": 2}`, "Done.", false},
		{"what is left", "list_items", `{}`, `[{"id":1,`, false},
	} {
		said, failed, body := use("tools/call", fmt.Sprintf(`{"name": %q, "arguments": %s}`, tc.tool, tc.arguments))
		if !strings.HasPrefix(said, tc.said) || failed != tc.failed {
			t.Errorf("%s: %s said %q, failed %v; want %q, failed %v (%s)", tc.what, tc.tool, said, failed, tc.said, tc.failed, body)
		}
	}
}

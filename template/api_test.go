package main

import (
	"bytes"
	"crypto/ed25519"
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

func TestAFileWaitsForItsRecord(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "https://team.example.llocal.app")
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"k": pub}.JWKS()))
	t.Setenv("LLOCAL_DATA", t.TempDir())
	app := kit.New()
	t.Cleanup(func() { app.DB.Close() })
	routes(app, newHub())

	var photo bytes.Buffer
	jpeg.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil)
	token := identity.Sign("k", key, identity.Claims{Subject: "u_1", Audience: "team.example.llocal.app", Expires: time.Now().Add(time.Minute).Unix(), Name: "Dana"})
	send := func(method, path, body string, signed bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if signed {
			r.Header.Set(identity.Header, token)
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
	} {
		w := send(tc.method, tc.path, tc.body, tc.signed)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.said) || stored() != tc.files {
			t.Errorf("%s: %d %q, %d files stored; want %d %q, %d", tc.what, w.Code, w.Body.String(), stored(), tc.status, tc.said, tc.files)
		}
	}
}

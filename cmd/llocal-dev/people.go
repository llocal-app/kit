package main

import (
	"net/http"
	"slices"

	"llocal.app/kit/identity"
)

// session names a test person's one session, which ends each time they sign out.
func session(c identity.Claims) string { return identity.Digest([]byte("session " + c.Subject))[:32] }

// photo serves a test person's picture where llocal does.
func (f *front) photo(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	i := slices.IndexFunc(f.people, func(p testPerson) bool {
		return p.version != "" && p.id() == q.Get("person") && p.version == q.Get("v")
	})
	if i < 0 {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, f.people[i].Photo)
}

package main

import (
	"crypto/sha256"
	"encoding/base64"
	"log"
	"net/http"
	"slices"

	"llocal.app/kit/cmd/internal/run"
	"llocal.app/kit/identity"
)

// name is what the app knows the session by, which opens nothing.
func (x session) name() string { return identity.Digest(append([]byte("session "), x.hash[:]...))[:32] }

// sid names the session of the browser r came from, signed in.
func (s *server) sid(r *http.Request, from client) string {
	ck, err := r.Cookie(cookieName(from, s.sessionName))
	if err != nil {
		return ""
	}
	token, _ := base64.RawURLEncoding.DecodeString(ck.Value)
	return session{hash: sha256.Sum256(token)}.name()
}

// over ends the sessions that are, and tells the app. The caller holds s.mu.
func (s *server) over(ends func(session) bool) {
	var names []string
	s.sessions = slices.DeleteFunc(s.sessions, func(x session) bool {
		if !ends(x) {
			return false
		}
		names = append(names, x.name())
		return true
	})
	if len(names) == 0 || !s.ready.Load() || s.rec.Shape != "standard" {
		return
	}
	go func() {
		if err := run.Ended(s.app.String(), s.url.Hostname(), kid, s.key, names); err != nil {
			log.Printf("telling the app which sessions ended: %v", err)
		}
	}()
}

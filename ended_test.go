package kit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"llocal.app/kit/identity"
)

// A database made before people had titles, photos and a word on who is from outside takes them
// from llocal's next list, and an app hears of the sessions that ended until it says it did.
func TestWhoPeopleAreAndWhenTheirSessionsEnd(t *testing.T) {
	a, key := newApp(t, withRoles, map[string]string{"001.sql": peopleTables})
	a.mount()
	send := func(path, body, name, token string) int {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set(name, token)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		return w.Code
	}
	now := time.Now()
	list := func(body string) int {
		return send(identity.PeoplePath, body, identity.PeopleHeader, identity.SignPeople("k", key, identity.People{Audience: a.audience, Digest: identity.Digest([]byte(body)), IssuedAt: now.Unix(), Expires: now.Unix() + 60}))
	}
	if code := list(`{"people": [{"id": "u_dana", "name": "Dana", "title": "Buyer", "photo": "abc"}, {"id": "u_pat", "name": "Pat", "outside": true}],
	  "groups": [{"id": "g", "name": "The design team", "handle": "design"}]}`); code != http.StatusNoContent {
		t.Fatal(code)
	}
	people, err := a.People(t.Context())
	if err != nil || len(people) != 2 || people[0].Title != "Buyer" || people[0].Photo != "/_llocal/photo?person=u_dana&v=abc" || people[0].Outside || people[1].Photo != "" || !people[1].Outside {
		t.Fatalf("%+v %v", people, err)
	}
	list(`{"people": [], "forgotten": ["u_dana"]}`)
	var left, handle string
	if err := a.DB.QueryRow(`SELECT name || title || photo, (SELECT handle FROM _group) FROM _user WHERE llocal_id = 'u_dana'`).Scan(&left, &handle); err != nil || left != "" || handle != "design" {
		t.Errorf("of a deleted account %q is left, and @%s, %v", left, handle, err)
	}

	var told []string
	fails := errors.New("not now")
	a.OnEnded(func(_ context.Context, sessions []string) error { told = sessions; return fails })
	end := func(path string) int {
		return send(identity.EndedPath, `{"sessions": ["s1", "s2"]}`, identity.ScheduleHeader, identity.SignSchedule("k", key, identity.Schedule{Audience: a.audience, Path: path, IssuedAt: now.Unix(), Expires: now.Unix() + 60}))
	}
	if code := end("/api/nightly"); code != http.StatusForbidden || told != nil {
		t.Errorf("a schedule's token told the app what ended: %d %v", code, told)
	}
	if code := end(identity.EndedPath); code != http.StatusInternalServerError {
		t.Errorf("an app that couldn't: %d", code)
	}
	fails = nil
	if code := end(identity.EndedPath); code != http.StatusNoContent || !slices.Equal(told, []string{"s1", "s2"}) {
		t.Errorf("told %v, %d", told, code)
	}
}

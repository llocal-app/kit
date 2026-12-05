package main

import (
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"llocal.app/kit/identity"
	"llocal.app/kit/recipe"
)

func TestTestPeople(t *testing.T) {
	rec, err := recipe.Parse([]byte(`{"shape": "standard", "base": "go", "start": "./server", "port": 8080,
	  "roles": [{"name": "Sales", "title": "Sales rep", "default": true}, {"name": "Manager", "title": "Manager"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "people.json")
	os.WriteFile(file, []byte(`[{"name": "Dana", "email": "dana@example.com", "owner": true},
	  {"name": "Lee", "email": "lee@example.com", "roles": ["Manager"]}, {"name": "Sam", "email": "sam@example.com"}]`), 0o644)
	people, err := readPeople(file, rec)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{{"Sales", "Manager"}, {"Manager"}, {"Sales"}} {
		if c := people[i].claims("localhost", rec); !slices.Equal(c.Roles, want) {
			t.Errorf("%s holds %v, want %v", people[i].Name, c.Roles, want)
		}
	}
	os.WriteFile(file, []byte(`[{"name": "Lee", "email": "lee@example.com", "roles": ["Admin"]}]`), 0o644)
	if _, err := readPeople(file, rec); err == nil || !strings.Contains(err.Error(), "doesn't declare") {
		t.Errorf("a role llocal.json doesn't declare: %v", err)
	}
}

// With no llocal, llocal-dev's list makes its test people the app's people: only a list does.
func TestTheTestPeopleAreTold(t *testing.T) {
	rec, err := recipe.Parse([]byte(`{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`))
	if err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	people := []testPerson{{Name: "Dana", Email: "dana@example.com", Owner: true}, {Name: "Sam", Email: "sam@example.com"}}
	told := make(chan []string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != identity.PeoplePath {
			return
		}
		body, _ := io.ReadAll(r.Body)
		if err := identity.VerifyPeople(identity.Keys{"dev": pub}, r.Header.Get(identity.PeopleHeader), "localhost", body, time.Now()); err != nil {
			t.Error(err)
		}
		var in struct{ People []struct{ ID string } }
		json.Unmarshal(body, &in)
		var ids []string
		for _, p := range in.People {
			ids = append(ids, p.ID)
		}
		told <- ids
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	to, _ := url.Parse(srv.URL)
	tell(to, rec, "localhost", key, people)
	want := []string{people[0].claims("localhost", rec).Subject, people[1].claims("localhost", rec).Subject}
	if got := <-told; !slices.Equal(got, want) {
		t.Errorf("told %v, want %v", got, want)
	}
}

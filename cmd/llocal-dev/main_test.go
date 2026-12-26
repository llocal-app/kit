package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"llocal.app/kit/recipe"
)

func TestTestPeople(t *testing.T) {
	rec, err := recipe.Parse([]byte(`{"shape": "standard", "base": "go", "start": "./server", "port": 8080,
	  "roles": [{"name": "Sales", "title": "Sales rep", "default": true}, {"name": "Manager", "title": "Manager"}, {"name": "guest", "title": "Guest"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "people.json")
	os.WriteFile(file, []byte(`[{"name": "Dana", "email": "dana@example.com", "owner": true},
	  {"name": "Lee", "email": "lee@example.com", "roles": ["Manager"]}, {"name": "Sam", "email": "sam@example.com"},
	  {"name": "Pat", "email": "pat@else.example", "outside": true}]`), 0o644)
	people, err := readPeople(file, rec)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{{"Sales", "Manager", "guest"}, {"Manager"}, {"Sales"}, {"guest"}} {
		if c := people[i].claims("localhost", rec); !slices.Equal(c.Roles, want) {
			t.Errorf("%s holds %v, want %v", people[i].Name, c.Roles, want)
		}
	}
	os.WriteFile(file, []byte(`[{"name": "Lee", "email": "lee@example.com", "roles": ["Admin"]}]`), 0o644)
	if _, err := readPeople(file, rec); err == nil || !strings.Contains(err.Error(), "doesn't declare") {
		t.Errorf("a role llocal.json doesn't declare: %v", err)
	}
}

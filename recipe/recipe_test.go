package recipe

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, ok := range []string{
		`{"shape": "standard", "base": "go", "build": "go build -o server .", "start": "./server", "port": 8080, "static": "web"}`,
		`{"shape": "static", "base": "static", "static": "."}`,
		`{"shape": "static", "base": "node", "install": "npm ci", "build": "npm run build", "static": "dist", "build_settings": ["VITE_API"]}`,
		`{"shape": "kept", "base": "python", "install": "pip install -r requirements.txt", "start": "gunicorn -b 0.0.0.0:$PORT app:app", "port": 8000,
		  "persistent": ["uploads"], "secrets": ["STRIPE_KEY"], "services": ["stripe"],
		  "schedules": [{"path": "/tasks/nightly", "cron": "0 6 * * *"}], "machine_paths": ["/webhooks/stripe"], "mcp": "/mcp",
		  "public_paths": ["/help", "/hooks/slack"]}`,
		`{"shape": "static", "base": "static", "static": ".", "public_paths": ["/menu"]}`,
		`{"shape": "standard", "base": "go", "start": "./server", "port": 1, "roles": [{"name": "Sales", "title": "Sales rep", "about": "Works leads", "default": true}, {"name": "Manager", "title": "Manager"}]}`,
	} {
		r, err := Parse([]byte(ok))
		if err != nil {
			t.Errorf("%s: %v", ok, err)
			continue
		}
		if want := map[string]string{"standard": Door, "static": "", "kept": "/mcp"}[r.Shape]; r.DoorPath() != want {
			t.Errorf("%s: its door is %q, want %q", ok, r.DoorPath(), want)
		}
	}
	for want, bad := range map[string]string{
		"shape must be":               `{"shape": "docker", "base": "go"}`,
		"base must be go":             `{"shape": "standard", "base": "node", "start": "x", "port": 1}`,
		"no toolchain":                `{"shape": "static", "base": "static", "build": "make", "static": "."}`,
		"has no server":               `{"shape": "static", "base": "node", "static": "dist", "port": 3000}`,
		"start is required":           `{"shape": "kept", "base": "node", "port": 3000}`,
		"port is required":            `{"shape": "kept", "base": "node", "start": "node ."}`,
		"inside the app":              `{"shape": "static", "base": "static", "static": "../x"}`,
		"cannot be the app's":         `{"shape": "standard", "base": "go", "start": "./server", "port": 1, "static": "."}`,
		"persistent path":             `{"shape": "kept", "base": "node", "start": "x", "port": 1, "persistent": ["/etc"]}`,
		"anything else":               `{"shape": "static", "base": "node", "static": "dist", "build_settings": ["API_URL"]}`,
		"public prefix":               `{"shape": "kept", "base": "node", "start": "x", "port": 1, "secrets": ["VITE_KEY"]}`,
		"llocal sets":                 `{"shape": "kept", "base": "node", "start": "x", "port": 1, "secrets": ["LLOCAL_URL"]}`,
		"five numeric fields":         `{"shape": "kept", "base": "node", "start": "x", "port": 1, "schedules": [{"path": "/t", "cron": "@daily"}]}`,
		"must start with /":           `{"shape": "kept", "base": "node", "start": "x", "port": 1, "machine_paths": ["hook"]}`,
		"a page under the app":        `{"shape": "static", "base": "static", "static": ".", "public_paths": ["/"]}`,
		"llocal's own":                `{"shape": "static", "base": "static", "static": ".", "public_paths": ["/_LLocal/report"]}`,
		"under the app":               `{"shape": "static", "base": "static", "static": ".", "public_paths": ["/*"]}`,
		"door for AI agents":          `{"shape": "standard", "base": "go", "start": "./server", "port": 1, "public_paths": ["/_MCP/"]}`,
		"agents, /api/mcp":            `{"shape": "kept", "base": "node", "start": "x", "port": 1, "mcp": "/api/mcp", "public_paths": ["/api/*"]}`,
		"no server to check":          `{"shape": "static", "base": "static", "static": ".", "roles": [{"name": "Sales", "title": "Sales"}]}`,
		"must be a word":              `{"shape": "kept", "base": "node", "start": "x", "port": 1, "roles": [{"name": "Sales rep", "title": "Sales"}]}`,
		"needs a title":               `{"shape": "kept", "base": "node", "start": "x", "port": 1, "roles": [{"name": "Sales", "title": " "}]}`,
		"named twice":                 `{"shape": "kept", "base": "node", "start": "x", "port": 1, "roles": [{"name": "Sales", "title": "A"}, {"name": "sales", "title": "B"}]}`,
		"at most one role":            `{"shape": "kept", "base": "node", "start": "x", "port": 1, "roles": [{"name": "A", "title": "A", "default": true}, {"name": "B", "title": "B", "default": true}]}`,
		"unknown field":               `{"shape": "static", "base": "static", "static": ".", "image": "ubuntu"}`,
		"more than one":               `{"shape": "static", "base": "static", "static": "."} {}`,
		"a standard app's tools":      `{"shape": "kept", "base": "node", "start": "x", "port": 1, "own_apps": "post"}`,
		"own server answers at":       `{"shape": "kept", "base": "node", "start": "x", "port": 1, "called_back": "/_LLocal/people"}`,
		"like /hooks/chat":            `{"shape": "standard", "base": "go", "start": "./server", "port": 1, "called_back": "/*"}`,
		"and not its door":            `{"shape": "kept", "base": "node", "start": "x", "port": 1, "mcp": "/api/mcp", "called_back": "/API/"}`,
		"must be one of public_paths": `{"shape": "standard", "base": "go", "start": "./server", "port": 8080, "public_paths": ["/help"], "keyed_paths": [{"path": "/in", "key": "path"}]}`,
	} {
		if _, err := Parse([]byte(bad)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", bad, err, want)
		}
	}
}

// Roles for linked apps are read as one list or an app at a time, and written so that who read
// the list before still reads it.
func TestLinkRoles(t *testing.T) {
	const app = `{"shape": "standard", "base": "go", "start": "./server", "port": 1, "roles": [{"name": "Support", "title": "Support"}, {"name": "Member", "title": "Member"}], "link_roles": %s}`
	read := func(roles string) LinkRoles {
		r, err := Parse(fmt.Appendf(nil, app, roles))
		if err != nil {
			t.Fatalf("%s: %v", roles, err)
		}
		return r.LinkedRoles
	}
	for roles, holds := range map[string][2]string{
		`["Support"]`:                {"[Support]", "[Support]"},
		`[]`:                         {"[]", "[]"},
		`{"crm":["Support"]}`:        {"[Support]", "[]"},
		`{"*":[],"crm":["Support"]}`: {"[Support]", "[]"},
		`{"*":["Member"],"crm":[]}`:  {"[]", "[Member]"},
	} {
		l := read(roles)
		if got := [2]string{fmt.Sprint(l.For("crm")), fmt.Sprint(l.For("chat"))}; got != holds {
			t.Errorf("%s: crm and chat hold %v, want %v", roles, got, holds)
		}
		if again, _ := json.Marshal(l); string(again) != roles {
			t.Errorf("%s was written as %s", roles, again)
		}
	}
	for _, c := range [][3]string{
		{`["Support"]`, `{"crm":["Support"],"*":[]}`, "[]"},
		{`{"crm":["Support"],"*":[]}`, `["Support"]`, "[Support]"},
		{`{"crm":[],"*":["Member"]}`, `["Member"]`, "[Member]"},
		{`["Member"]`, `{"crm":["Member","Support"],"*":["Member"]}`, "[Support]"},
	} {
		if more := fmt.Sprint(read(c[1]).Beyond(read(c[0]))); more != c[2] {
			t.Errorf("%s after %s gives %s more, want %s", c[1], c[0], more, c[2])
		}
	}
	for roles, want := range map[string]string{`["Sales"]`: "isn't one of roles", `{"crm":["Sales"]}`: "isn't one of roles", `{"The CRM":[]}`: "a linked app's slug", `"Support"`: "cannot unmarshal"} {
		if _, err := Parse(fmt.Appendf(nil, app, roles)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", roles, err, want)
		}
	}
}

func TestSchemaMatchesRecipe(t *testing.T) {
	data, err := os.ReadFile("llocal.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	var fields []string
	for _, f := range reflect.VisibleFields(reflect.TypeFor[Recipe]()) {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		fields = append(fields, name)
	}
	props := slices.Sorted(maps.Keys(schema.Properties))
	slices.Sort(fields)
	if !slices.Equal(fields, props) {
		t.Errorf("schema properties %v, Recipe fields %v", props, fields)
	}
}

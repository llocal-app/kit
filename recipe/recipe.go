// Package recipe reads llocal.json, the file at an app's root that says how to build it,
// start it and what it needs. llocal.schema.json describes the same fields for editors;
// Parse is the authority.
package recipe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

// StartWait is how long an app has, once started, to answer its health check: the runner
// waits this long for a real start and llocal's checker for its own, so they agree.
const StartWait = time.Minute

// BuildEnv is what llocal adds to the environment of an app's install and build, and its
// checker to its own: pnpm lays node_modules out flat, as npm does, rather than as links
// into its store. pnpm reads npm_config_ before version 11 and pnpm_config_ since; npm
// warns that it doesn't know node-linker, which is pnpm's.
var BuildEnv = []string{"npm_config_node_linker=hoisted", "pnpm_config_node_linker=hoisted"}

// SkipDirs are folders that hold installed packages, build output or caches, not the app's
// own code: an upload leaves them out, and the survey doesn't read them. mockup-sandbox is
// the design scratch space Replit Agent adds beside every app.
var SkipDirs = []string{
	".git", "node_modules", "bower_components", "dist", "build", "out", ".next", ".nuxt", ".output", ".nitro", ".vercel",
	".netlify", ".wrangler", ".svelte-kit", ".turbo", ".cache", ".parcel-cache", ".expo", ".tanstack",
	"coverage", "__pycache__", ".venv", "venv", ".tox", ".mypy_cache", ".pytest_cache", ".ruff_cache",
	"site-packages", "vendor", "target", "mockup-sandbox",
}

type Recipe struct {
	Schema        string     `json:"$schema,omitempty"`
	Shape         string     `json:"shape"`
	Base          string     `json:"base"`
	Install       string     `json:"install,omitempty"`
	Build         string     `json:"build,omitempty"`
	Start         string     `json:"start,omitempty"`
	Migrate       string     `json:"migrate,omitempty"`
	Port          int        `json:"port,omitempty"`
	Static        string     `json:"static,omitempty"`
	Persistent    []string   `json:"persistent,omitempty"`
	BuildSettings []string   `json:"build_settings,omitempty"`
	Secrets       []string   `json:"secrets,omitempty"`
	Services      []string   `json:"services,omitempty"`
	Schedules     []Schedule `json:"schedules,omitempty"`
	MachinePaths  []string   `json:"machine_paths,omitempty"`
	PublicPaths   []string   `json:"public_paths,omitempty"`
	// MCP is the path of a kept app's own door (DoorPath).
	MCP string `json:"mcp,omitempty"`
	// Roles are what a person may be in the app. llocal gives them out, and the identity
	// carries the ones each person holds.
	Roles       []Role    `json:"roles,omitempty"`
	LinkedRoles LinkRoles `json:"link_roles,omitempty"`
	// LinkRoles are those every linked app is given. Apps built before roles went by app read them here.
	LinkRoles []string `json:"-"`
	// Signals are paths whose small requests llocal counts and doesn't list in its log, like
	// "somebody is typing".
	Signals []string `json:"signals,omitempty"`
	// KeyedPaths are public paths whose callers carry a key of the app's own.
	KeyedPaths Keyed `json:"keyed_paths,omitempty"`
	// OwnApps is the one tool the company's own apps, those llocal's catalog doesn't vouch for,
	// may call with nobody present, once someone at the app has let each in, "" for none.
	OwnApps string `json:"own_apps,omitempty"`
	// CalledBack is the path, and below it, where an app that let this one in by its OwnApps may
	// call it with nobody present, "" for nowhere.
	CalledBack string `json:"called_back,omitempty"`
	// CarriesNotices: the app rings for its people's other ready-made apps, so llocal tells it
	// when one of them has a notice.
	CarriesNotices bool `json:"carries_notices,omitempty"`
	// AllGroups: the app is told every group of its company, not only those its rules name.
	AllGroups bool `json:"all_groups,omitempty"`
	// ClearOnSignOut: signing out clears what a browser keeps for the app.
	ClearOnSignOut bool `json:"clear_on_sign_out,omitempty"`
}

// Role is one thing a person may be in an app, like Sales or Manager.
type Role struct {
	// Name is what the identity carries and the app checks, like Sales.
	Name string `json:"name"`
	// Title is its name for people, like "Sales rep".
	Title string `json:"title"`
	// About is a line on what it is for.
	About string `json:"about,omitempty"`
	// Default: a person given no role holds this one. At most one role is.
	Default bool `json:"default,omitempty"`
}

// Door is where a standard app answers people's AI agents: the kit serves its tools there,
// as MCP.
const Door = "/_mcp"

// hole is a name in a route's path, like {id} or {id:[0-9]+}.
var hole = regexp.MustCompile(`\{([^}:]+)[^}]*\}`)

// Holes are the names in a route's path, in order.
func Holes(pattern string) []string {
	var names []string
	for _, h := range hole.FindAllStringSubmatch(pattern, -1) {
		names = append(names, h[1])
	}
	return names
}

// Fill is the path a tool's call is a request to: its route's path, like /api/items/{id},
// with each name's argument in its place, escaped as one segment, and the arguments it
// didn't use. missing names a name whose argument isn't text, a number, true or false, or
// is empty. The kit routes the call to this path, and llocal checks the person against it,
// so the two are one.
func Fill(pattern string, args map[string]any) (path string, rest map[string]any, missing string) {
	rest = maps.Clone(args)
	if rest == nil {
		rest = map[string]any{}
	}
	path = hole.ReplaceAllStringFunc(pattern, func(h string) string {
		name := hole.FindStringSubmatch(h)[1]
		v := Plain(rest[name])
		delete(rest, name)
		if v == "" {
			missing = name
		}
		return url.PathEscape(v)
	})
	return path, rest, missing
}

// Plain is an argument as a path or a query string carries it: a string, a number, true or
// false. Anything else is "".
func Plain(v any) string {
	switch v.(type) {
	case string, json.Number, bool:
		return fmt.Sprint(v)
	}
	return ""
}

type Schedule struct {
	Path string `json:"path"`
	Cron string `json:"cron"`
}

var (
	publicPrefixes = []string{"VITE_", "NEXT_PUBLIC_", "PUBLIC_", "REACT_APP_"}
	reserved       = []string{"PORT", "HOST", "TZ", "PATH", "HOME", "TMPDIR"}
	envName        = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	cronField      = regexp.MustCompile(`^[0-9*,/-]+$`)
	toolName       = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
	roleName       = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,39}$`)
)

func Load(path string) (*Recipe, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("llocal.json: %w", err)
	}
	return Parse(data)
}

func Parse(data []byte) (*Recipe, error) {
	var r Recipe
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("llocal.json: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("llocal.json: more than one JSON value")
	}
	if err := r.validate(); err != nil {
		return nil, fmt.Errorf("llocal.json: %w", err)
	}
	r.LinkRoles = r.LinkedRoles["*"]
	return &r, nil
}

func (r *Recipe) validate() error {
	switch {
	case !slices.Contains([]string{"standard", "kept", "static"}, r.Shape):
		return fmt.Errorf("shape must be standard, kept or static, not %q", r.Shape)
	case !slices.Contains([]string{"go", "node", "python", "static"}, r.Base):
		return fmt.Errorf("base must be go, node, python or static, not %q", r.Base)
	case r.Shape == "standard" && r.Base != "go":
		return fmt.Errorf("a standard app is a Go server on the kit, so base must be go")
	case r.Base == "static" && (r.Install != "" || r.Build != ""):
		return fmt.Errorf("base static has no toolchain: remove install and build, or pick base node")
	case r.Shape == "static" && r.Static == "":
		return fmt.Errorf("a static app needs static, the folder its files are in")
	case r.Shape == "static" && (r.Start != "" || r.Migrate != "" || r.Port != 0 ||
		len(r.Persistent)+len(r.Secrets)+len(r.Schedules)+len(r.MachinePaths) > 0):
		return fmt.Errorf("a static app has no server: remove start, migrate, port, persistent, secrets, schedules and machine_paths")
	case r.Shape != "static" && r.Start == "":
		return fmt.Errorf("start is required: the command that runs the server")
	case r.Shape != "static" && (r.Port < 1 || r.Port > 65535):
		return fmt.Errorf("port is required: the port the server listens on, which it gets in $PORT")
	case r.Static != "" && !fs.ValidPath(r.Static):
		return fmt.Errorf("static %q must be a folder inside the app, like dist", r.Static)
	case r.Shape == "standard" && r.Static == ".":
		return fmt.Errorf("a standard app's static folder cannot be the app's root, which would serve its code and settings: build the front end into a folder like dist")
	case r.OwnApps != "" && (r.Shape != "standard" || !toolName.MatchString(r.OwnApps)):
		return fmt.Errorf("own_apps %q must be one of a standard app's tools, like post_message", r.OwnApps)
	case r.MCP != "" && r.Shape != "kept":
		return fmt.Errorf("mcp names a kept app's own MCP path: remove it (a standard app's tools are at %s, from the kit, and a static app has none)", Door)
	case r.MCP != "" && (!strings.HasPrefix(r.MCP, "/") || r.MCP == "/" || strings.HasPrefix(r.MCP, "/_llocal")):
		return fmt.Errorf("mcp %q must be the path the app's MCP server answers at, like /mcp", r.MCP)
	}
	for _, p := range r.Persistent {
		if p == "." || !fs.ValidPath(p) {
			return fmt.Errorf("persistent path %q must be a folder or file inside the app, like uploads", p)
		}
	}
	for _, n := range r.BuildSettings {
		if !envName.MatchString(n) || PublicPrefix(n) == "" {
			return fmt.Errorf("build setting %q must start with one of %s; anything else is a secret", n, strings.Join(publicPrefixes, ", "))
		}
	}
	for _, n := range r.Secrets {
		switch {
		case !envName.MatchString(n):
			return fmt.Errorf("secret %q must be an environment variable name like STRIPE_KEY", n)
		case PublicPrefix(n) != "":
			return fmt.Errorf("secret %q has a public prefix, so a front-end build would put it in the browser", n)
		case slices.Contains(reserved, n) || strings.HasPrefix(n, "LLOCAL_"):
			return fmt.Errorf("secret %q is a name llocal sets itself", n)
		}
	}
	for _, s := range r.Schedules {
		f := strings.Fields(s.Cron)
		if !strings.HasPrefix(s.Path, "/") || len(f) != 5 || slices.ContainsFunc(f, func(x string) bool { return !cronField.MatchString(x) }) {
			return fmt.Errorf("schedule %q %q: path must start with / and cron must be five numeric fields, like \"0 6 * * *\"", s.Path, s.Cron)
		}
	}
	for _, p := range r.MachinePaths {
		if !strings.HasPrefix(p, "/") {
			return fmt.Errorf("machine path %q must start with /", p)
		}
	}
	defaults := 0
	for i, role := range r.Roles {
		switch {
		case r.Shape == "static":
			return fmt.Errorf("a static app has no server to check a role: remove roles")
		case !roleName.MatchString(role.Name):
			return fmt.Errorf("role %q: its name must be a word of letters, digits, _ or -, like Sales, up to 40", role.Name)
		case strings.TrimSpace(role.Title) == "":
			return fmt.Errorf("role %q needs a title, its name for people, like \"Sales rep\"", role.Name)
		case slices.ContainsFunc(r.Roles[:i], func(o Role) bool { return strings.EqualFold(o.Name, role.Name) }):
			return fmt.Errorf("role %q is named twice", role.Name)
		}
		if role.Default {
			defaults++
		}
	}
	if defaults > 1 {
		return fmt.Errorf("at most one role is the default, which a person given none holds")
	}
	if err := r.LinkedRoles.validate(r.Roles); err != nil {
		return err
	}
	for _, p := range r.Signals {
		if !strings.HasPrefix(p, "/") || strings.Trim(p, "/*") == "" {
			return fmt.Errorf("signal %q must be a path of the app, like /api/typing", p)
		}
	}
	for _, k := range r.KeyedPaths {
		if k.Key != "path" && k.Key != "authorization" {
			return fmt.Errorf("keyed path %q: key must be path or authorization, where its callers show their key", k.Path)
		}
		if !slices.ContainsFunc(r.PublicPaths, func(p string) bool { return under(k.Path, strings.TrimRight(p, "/*")) }) {
			return fmt.Errorf("keyed path %q must be one of public_paths, or below one", k.Path)
		}
	}
	door := strings.ToLower(r.DoorPath())
	if back := strings.TrimRight(strings.ToLower(r.CalledBack), "/*"); r.CalledBack != "" && (r.Shape == "static" || !strings.HasPrefix(back, "/") || len(back) > 200 ||
		under(back, "/_llocal") || door != "" && (under(back, door) || under(door, back))) {
		return fmt.Errorf("called_back %q must be a path the app's own server answers at, and not its door for AI agents, like /hooks/chat", r.CalledBack)
	}
	for _, p := range r.PublicPaths {
		lp := strings.TrimRight(strings.ToLower(p), "/*")
		switch {
		case !strings.HasPrefix(p, "/") || strings.Trim(p, "/*") == "":
			return fmt.Errorf("public path %q must be a page under the app, like /help", p)
		case strings.EqualFold(p, "/_llocal") || strings.HasPrefix(strings.ToLower(p), "/_llocal/"):
			return fmt.Errorf("public path %q is llocal's own", p)
		case door != "" && (under(lp, door) || under(door, lp)):
			return fmt.Errorf("public path %q would open the app's door for AI agents, %s, which only llocal's calls for a person's agent reach", p, r.DoorPath())
		}
	}
	return nil
}

// under: p is d or a path below it.
func under(p, d string) bool { return p == d || strings.HasPrefix(p, d+"/") }

// HealthPath is the path that answers below 500 once the app is up.
func (r *Recipe) HealthPath() string {
	if r.Shape == "standard" {
		return "/healthz"
	}
	return "/"
}

// CallsBack: p is where the app may be called back.
func (r *Recipe) CallsBack(p string) bool {
	return r.CalledBack != "" && under(strings.ToLower(p), strings.TrimRight(strings.ToLower(r.CalledBack), "/*"))
}

// DoorPath is the path the app answers people's AI agents at, as MCP: the kit's for a
// standard app, the one a kept app names, or "" for an app with none. It opens only to calls
// llocal sends for a person's agent.
func (r *Recipe) DoorPath() string {
	if r.Shape == "standard" {
		return Door
	}
	return r.MCP
}

// RoleNames are the names of the app's roles, in order, and the default's, "" for none.
func (r *Recipe) RoleNames() (names []string, def string) {
	for _, role := range r.Roles {
		names = append(names, role.Name)
		if role.Default {
			def = role.Name
		}
	}
	return names, def
}

// GuestRole is the role named guest, in any case, "" for none: at a company, someone from
// outside it who was given no role holds it, not the default.
func (r *Recipe) GuestRole() string {
	for _, role := range r.Roles {
		if strings.EqualFold(role.Name, "guest") {
			return role.Name
		}
	}
	return ""
}

// PublicPrefix is the public prefix a setting's name starts with, like VITE_, which puts its
// value in the pages a front-end build makes, or "" for a name the browser never sees.
func PublicPrefix(name string) string {
	i := slices.IndexFunc(publicPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
	if i < 0 {
		return ""
	}
	return publicPrefixes[i]
}

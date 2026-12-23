// llocal-dev runs an app on this computer for development, behind a stand-in for llocal's
// sign-in that signs every request in as one test person. Anyone who can reach its address
// is that person, so it listens on this computer only and is never a way to run an app for
// real. In the app's folder, with its dependencies installed, it runs llocal.json's build,
// migrate and start with the settings llocal gives (a key set of its own in LLOCAL_JWKS),
// and serves the app at -addr with /_llocal/me answered. A POST to a schedule's path goes as
// llocal's schedule sends it: with the schedule's token, and no one signed in. A request to
// the app's door for AI agents (/_mcp, or the path a kept app names) goes as llocal sends an
// agent's: as the test person's agent, so an AI tool on this computer can try the app's tools.
//
// The test person holds the roles llocal.json declares as llocal would give them: every one
// for an owner, the default for someone given none. -people names a JSON file of several test
// people, to try the app as each, switching between them at /_llocal/switch:
//
//	[{"name": "Dana", "email": "dana@example.com", "owner": true},
//	 {"name": "Lee", "email": "lee@example.com", "roles": ["Sales"], "groups": ["Sales team"]}]
//
// Once a kit app is up, it is told about them all, as llocal tells it everyone who may open it.
//
// Two apps, each behind its own llocal-dev with the same people, are linked by naming each
// other (-link), as llocal links them: each calls the other's tools as the same test person, or
// with nobody present, and GET /_llocal/apps and /_llocal/search answer for both. A message the
// app sends a person is kept in the data folder's mail.jsonl, a line each, and sent nowhere.
//
//	llocal-dev [-addr localhost:8000] [-data dir] [-email a@b.c] [-name "Dev Person"] [-groups a,b] [-owner=false] [-people people.json]
//	           [-slug notes] [-link crm=localhost:8001]
package main

import (
	"crypto/ed25519"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"llocal.app/kit/cmd/internal/run"
	"llocal.app/kit/cmd/internal/siblings"
	"llocal.app/kit/identity"
	"llocal.app/kit/recipe"
)

func main() {
	addr := flag.String("addr", "localhost:8000", "where to serve the app")
	data := flag.String("data", "", "the app's data folder (default: llocal-dev/<folder name> in your cache folder)")
	email := flag.String("email", "dev@example.com", "the test person's email")
	name := flag.String("name", "Dev Person", "the test person's name")
	groups := flag.String("groups", "", "the test person's groups, comma-separated")
	owner := flag.Bool("owner", true, "the test person owns the app; -owner=false to try it as someone who doesn't")
	slug := flag.String("slug", "", "what linked apps call this one (default: the folder's name)")
	var linked []siblings.Sibling
	flag.Func("link", "an app linked to this one, another llocal-dev on this computer, like crm=localhost:8001; may be given again", func(v string) error {
		name, at, ok := strings.Cut(v, "=")
		if !ok {
			return fmt.Errorf("it is a slug and an address, like crm=localhost:8001")
		}
		linked = append(linked, siblings.Sibling{Slug: name, Address: "http://" + at})
		return nil
	})
	file := flag.String("people", "", "a JSON file of test people to switch between, each a name, an email, owner, roles and groups")
	flag.Parse()

	rec, err := recipe.Load("llocal.json")
	if err != nil {
		log.Fatal(err)
	}
	if rec.Shape == "static" {
		log.Fatal("a static app has no server to run: open its files in a browser, or serve its folder with any web server")
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil {
		log.Fatal(err)
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		log.Fatalf("-addr %q: llocal-dev signs in everyone who reaches it, so it listens only on this computer, like localhost:8000", *addr)
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		log.Fatal(err)
	}
	if *slug == "" {
		*slug = filepath.Base(wd)
	}
	if *data == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			log.Fatal(err)
		}
		*data = filepath.Join(cache, "llocal-dev", filepath.Base(wd))
	}
	if err := os.MkdirAll(*data, 0o755); err != nil {
		log.Fatal(err)
	}

	people := []testPerson{{Name: *name, Email: *email, Owner: *owner, Groups: []string{}}}
	if *groups != "" {
		people[0].Groups = strings.Split(*groups, ",")
	}
	if *file != "" {
		if people, err = readPeople(*file, rec); err != nil {
			log.Fatal(err)
		}
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	door := newDoor(*slug, *addr, host, *data, pub, people, linked)
	app := run.Start([]string{rec.Build, rec.Migrate, rec.Start},
		"LLOCAL_URL=http://"+*addr,
		"LLOCAL_DATA="+*data,
		"LLOCAL_JWKS="+string(identity.Keys{"dev": pub}.JWKS()),
		"LLOCAL_LINK="+door.Listen(),
	)

	to := &url.URL{Scheme: "http", Host: app.Addr}
	f := &front{rec: rec, key: key, host: host, app: to, people: people, links: door}
	go func() {
		app.Ready(rec)
		if rec.Shape != "standard" {
			return
		}
		var all []identity.Claims
		for _, p := range people {
			all = append(all, p.claims(host, rec))
		}
		if err := run.Tell(to.String(), host, "dev", key, all); err != nil {
			log.Printf("telling the app its test people: %v", err)
		}
	}()
	first := people[0]
	log.Printf("the app is at http://%s, signed in as %s <%s>, with its data in %s (development only)", *addr, first.Name, first.Email, *data)
	if len(people) > 1 {
		log.Printf("switch to another of the %d test people at http://%s/_llocal/switch", len(people), *addr)
	}
	if at := rec.DoorPath(); at != "" {
		log.Printf("its tools, for an AI agent to use as the test person, are at http://%s%s (MCP). To add them to Claude Code: claude mcp add --transport http dev http://%s%s", *addr, at, *addr, at)
	}
	log.Fatal(http.Serve(ln, f.handler()))
}

// testPerson is one of the people llocal-dev signs in as.
type testPerson struct {
	Name   string   `json:"name"`
	Email  string   `json:"email"`
	Owner  bool     `json:"owner"`
	Roles  []string `json:"roles"`
	Groups []string `json:"groups"`
}

func (p testPerson) id() string { return "u_dev_" + p.Email }

func readPeople(file string, rec *recipe.Recipe) ([]testPerson, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var people []testPerson
	if err := json.Unmarshal(data, &people); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	names, _ := rec.RoleNames()
	for _, p := range people {
		for _, role := range p.Roles {
			if !slices.Contains(names, role) {
				return nil, fmt.Errorf("%s: %s holds %q, which llocal.json doesn't declare", file, p.Name, role)
			}
		}
	}
	if len(people) == 0 {
		return nil, fmt.Errorf("%s names nobody", file)
	}
	return people, nil
}

// claims are who p is, as llocal says it: an owner holds every role, and someone given none
// the default.
func (p testPerson) claims(host string, rec *recipe.Recipe) identity.Claims {
	names, def := rec.RoleNames()
	roles := append([]string{}, p.Roles...)
	switch {
	case p.Owner:
		roles = names
	case len(roles) == 0 && def != "":
		roles = []string{def}
	}
	return identity.Claims{Subject: p.id(), Audience: host, Email: p.Email, Name: p.Name, Groups: append([]string{}, p.Groups...),
		Company: "c_dev", Owner: p.Owner, Roles: roles}
}

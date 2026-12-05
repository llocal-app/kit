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
//	llocal-dev [-addr localhost:8000] [-data dir] [-email a@b.c] [-name "Dev Person"] [-groups a,b] [-owner=false] [-people people.json]
package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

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
	if *data == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			log.Fatal(err)
		}
		wd, err := os.Getwd()
		if err != nil {
			log.Fatal(err)
		}
		*data = filepath.Join(cache, "llocal-dev", filepath.Base(wd))
	}
	if err := os.MkdirAll(*data, 0o755); err != nil {
		log.Fatal(err)
	}

	pub, key, _ := ed25519.GenerateKey(nil)
	steps := slices.DeleteFunc([]string{"set -e", rec.Build, rec.Migrate, rec.Start}, func(s string) bool { return s == "" })
	app := exec.Command("/bin/sh", "-c", strings.Join(steps, "\n"))
	app.Stdout, app.Stderr = os.Stdout, os.Stderr
	app.Env = append(os.Environ(),
		"PORT="+strconv.Itoa(rec.Port),
		"HOST=127.0.0.1",
		"LLOCAL_URL=http://"+*addr,
		"LLOCAL_DATA="+*data,
		"LLOCAL_JWKS="+string(identity.Keys{"dev": pub}.JWKS()),
	)
	if err := app.Start(); err != nil {
		log.Fatal(err)
	}
	go func() {
		app.Wait()
		log.Fatalf("the app stopped: %v", app.ProcessState)
	}()

	people := []testPerson{{Name: *name, Email: *email, Owner: *owner, Groups: []string{}}}
	if *groups != "" {
		people[0].Groups = strings.Split(*groups, ",")
	}
	if *file != "" {
		if people, err = readPeople(*file, rec); err != nil {
			log.Fatal(err)
		}
	}
	// as is the test person a request comes from: the one the switch's cookie names.
	as := func(r *http.Request) identity.Claims {
		i := 0
		if c, err := r.Cookie("llocal_dev_as"); err == nil {
			i, _ = strconv.Atoi(c.Value)
		}
		return people[min(max(i, 0), len(people)-1)].claims(host, rec)
	}
	door := rec.DoorPath()
	to := &url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(rec.Port))}
	mux := http.NewServeMux()
	mux.Handle("/", &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(to)
		for name := range r.Out.Header {
			if strings.HasPrefix(name, "X-Llocal-") {
				r.Out.Header.Del(name)
			}
		}
		now := time.Now()
		p := r.In.URL.Path
		if r.In.Method == http.MethodPost && slices.ContainsFunc(rec.Schedules, func(s recipe.Schedule) bool { return s.Path == p }) {
			r.Out.Header.Set(identity.ScheduleHeader, identity.SignSchedule("dev", key, identity.Schedule{Audience: host, Path: p, IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}))
			return
		}
		c := as(r.In)
		c.IssuedAt, c.Expires = now.Unix(), now.Add(time.Minute).Unix()
		if door != "" && (p == door || strings.HasPrefix(p, door+"/")) {
			c.Agent = "llocal-dev"
		}
		identity.Set(r.Out.Header, "dev", key, c)
	}})
	mux.HandleFunc("/_llocal/", http.NotFound)
	mux.HandleFunc("GET /_llocal/me", func(w http.ResponseWriter, r *http.Request) {
		p := as(r)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": p.Subject, "email": p.Email, "name": p.Name, "groups": p.Groups, "company": p.Company, "guest": p.Guest, "owner": p.Owner, "roles": p.Roles})
	})
	mux.HandleFunc("/_llocal/logout", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("llocal-dev keeps everyone signed in as " + as(r).Name + ". On llocal, this signs the person out; here, switch person at /_llocal/switch.\n"))
	})
	mux.HandleFunc("GET /_llocal/switch", func(w http.ResponseWriter, r *http.Request) {
		if to := r.URL.Query().Get("to"); to != "" {
			http.SetCookie(w, &http.Cookie{Name: "llocal_dev_as", Value: to, Path: "/"})
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html><meta name=viewport content='width=device-width'><title>Switch person</title><ul>")
		for i, p := range people {
			c := p.claims(host, rec)
			fmt.Fprintf(w, "<li><a href='?to=%d'>%s</a> %s</li>", i, html.EscapeString(p.Name), html.EscapeString(strings.Join(c.Roles, ", ")))
		}
		fmt.Fprint(w, "</ul>")
	})
	if rec.Shape == "standard" {
		go tell(to, rec, host, key, people)
	}
	first := people[0]
	log.Printf("the app is at http://%s, signed in as %s <%s>, with its data in %s (development only)", *addr, first.Name, first.Email, *data)
	if len(people) > 1 {
		log.Printf("switch to another of the %d test people at http://%s/_llocal/switch", len(people), *addr)
	}
	if door != "" {
		log.Printf("its tools, for an AI agent to use as the test person, are at http://%s%s (MCP). To add them to Claude Code: claude mcp add --transport http dev http://%s%s", *addr, door, *addr, door)
	}
	log.Fatal(http.Serve(ln, mux))
}

// testPerson is one of the people llocal-dev signs in as.
type testPerson struct {
	Name   string   `json:"name"`
	Email  string   `json:"email"`
	Owner  bool     `json:"owner"`
	Roles  []string `json:"roles"`
	Groups []string `json:"groups"`
}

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
	return identity.Claims{Subject: "u_dev_" + p.Email, Audience: host, Email: p.Email, Name: p.Name, Groups: append([]string{}, p.Groups...),
		Company: "c_dev", Owner: p.Owner, Roles: roles}
}

// tell sends the app the test people once it answers, as llocal sends it everyone who may open it.
func tell(to *url.URL, rec *recipe.Recipe, host string, key ed25519.PrivateKey, people []testPerson) {
	type group struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	type person struct {
		ID     string   `json:"id"`
		Name   string   `json:"name"`
		Email  string   `json:"email"`
		Owner  bool     `json:"owner"`
		Roles  []string `json:"roles"`
		Groups []string `json:"groups"`
	}
	var in struct {
		People    []person `json:"people"`
		Groups    []group  `json:"groups"`
		Forgotten []string `json:"forgotten"`
	}
	in.Forgotten = []string{}
	for _, p := range people {
		c := p.claims(host, rec)
		ids := []string{}
		for _, g := range c.Groups {
			ids = append(ids, "g_"+g)
			if !slices.ContainsFunc(in.Groups, func(x group) bool { return x.Name == g }) {
				in.Groups = append(in.Groups, group{"g_" + g, g})
			}
		}
		in.People = append(in.People, person{c.Subject, c.Name, c.Email, c.Owner, c.Roles, ids})
	}
	body, _ := json.Marshal(in)
	for {
		if resp, err := http.Get(to.String() + rec.HealthPath()); err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	now := time.Now()
	req, _ := http.NewRequest(http.MethodPost, to.String()+identity.PeoplePath, bytes.NewReader(body))
	req.Header.Set(identity.PeopleHeader, identity.SignPeople("dev", key, identity.People{Audience: host, Digest: identity.Digest(body), IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Printf("telling the app its test people: %v", err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		log.Printf("telling the app its test people: it answered %d", resp.StatusCode)
	}
}

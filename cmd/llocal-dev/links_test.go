package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"llocal.app/kit"
	"llocal.app/kit/cmd/internal/run"
	"llocal.app/kit/cmd/internal/siblings"
	"llocal.app/kit/identity"
	"llocal.app/kit/link"
	"llocal.app/kit/recipe"
)

var testPeople = []testPerson{{Name: "Dana", Email: "dana@example.com", Owner: true}, {Name: "Lee", Email: "lee@example.com"}, {Name: "Sam", Email: "sam@example.com"}}

// linkedApp is a kit app behind llocal-dev, whose tools say who called and which of its people
// it is for.
type linkedApp struct {
	*kit.App
	addr, data string
	causes     []string
}

func startLinked(t *testing.T, ln net.Listener, slug, roles string, people []testPerson, sibling siblings.Sibling) *linkedApp {
	t.Chdir(t.TempDir())
	os.WriteFile("llocal.json", []byte(`{"shape": "standard", "base": "go", "start": "./server", "port": 8080,
	  "roles": [{"name": "Seller", "title": "Seller", "default": true}, {"name": "Reporter", "title": "Reporter"}]`+roles+`}`), 0o644)
	os.MkdirAll("db/migrations", 0o755)
	rec, err := recipe.Load("llocal.json")
	if err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	a := &linkedApp{addr: ln.Addr().String(), data: t.TempDir()}
	door := newDoor(slug, a.addr, "127.0.0.1", a.data, pub, people, []siblings.Sibling{sibling})
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "http://"+a.addr)
	t.Setenv("LLOCAL_DATA", a.data)
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"dev": pub}.JWKS()))
	t.Setenv("LLOCAL_LINK", door.Listen())
	a.App = kit.New()
	t.Cleanup(func() { a.DB.Close() })

	a.Get("/api/who", func(w http.ResponseWriter, r *http.Request) {
		if m := kit.CurrentMachine(r); m != nil {
			kit.JSON(w, 200, map[string]any{"machine": m, "person": kit.CurrentUser(r) != nil})
			return
		}
		u := kit.CurrentUser(r)
		if !u.Has("Seller") {
			http.Error(w, "Only a seller may.", http.StatusForbidden)
			return
		}
		kit.JSON(w, 200, map[string]string{"name": u.Name, "via": u.Via, "agent": u.Agent})
	})
	a.Get("/api/search", func(w http.ResponseWriter, r *http.Request) {
		kit.JSON(w, 200, []link.Result{{Title: r.URL.Query().Get("q") + " for " + kit.CurrentUser(r).Name, Address: "/deals/7", Kind: "Deal"}, {Title: "Elsewhere", Address: "https://evil.example/"}})
	})
	a.Get("/api/cards", func(w http.ResponseWriter, r *http.Request) {
		cards := []*link.Card{}
		for _, address := range r.URL.Query()["addresses"] {
			cards = append(cards, &link.Card{Address: address, Title: "For " + kit.CurrentUser(r).Name, Acts: []link.Act{{Tool: "tell"}, {Tool: "drop"}}})
		}
		kit.JSON(w, 200, cards)
	})
	a.Post("/api/tell", func(w http.ResponseWriter, r *http.Request) { a.causes = append(a.causes, kit.Cause(r.Context())) })
	a.Get("/ask/{tool}", func(w http.ResponseWriter, r *http.Request) {
		said, err := a.Link(sibling.Slug).Call(r.Context(), r, r.PathValue("tool"), nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		io.WriteString(w, said.Text)
	})
	a.Tool("GET /api/who", kit.Tool{Name: "who", Description: "Who is calling."})
	a.Tool("POST /api/tell", kit.Tool{Name: "tell", Description: "Something happened."})
	a.Tool("GET /api/search", kit.Tool{Name: "search", Description: "Finds things.", Input: struct {
		Q     string `json:"q"`
		Limit int    `json:"limit"`
	}{}})
	a.Tool("GET /api/cards", kit.Tool{Name: "cards", Description: "What links show.", Input: struct {
		Addresses []string `json:"addresses"`
	}{}})
	app := httptest.NewServer(a)
	t.Cleanup(app.Close)
	to, _ := url.Parse(app.URL)
	f := &front{rec: rec, key: key, host: "127.0.0.1", app: to, people: people, links: door}
	srv := &http.Server{Handler: f.handler()}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	var all []run.Person
	for _, p := range people {
		all = append(all, run.Person{Claims: p.claims("127.0.0.1", rec)})
	}
	if err := run.Tell(app.URL, "127.0.0.1", "dev", key, all); err != nil {
		t.Fatal(err)
	}
	return a
}

// get is what the app answers at path to the test person of that number.
func (a *linkedApp) get(t *testing.T, path, person string) string {
	t.Helper()
	req, _ := http.NewRequest("GET", "http://"+a.addr+path, nil)
	req.AddCookie(&http.Cookie{Name: "llocal_dev_as", Value: person})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return strings.TrimSpace(string(b))
}

func TestTwoLinkedApps(t *testing.T) {
	var ln [2]net.Listener
	for i := range ln {
		ln[i], _ = net.Listen("tcp", "127.0.0.1:0")
	}
	crmPeople := []testPerson{testPeople[0], testPeople[1]}
	crmPeople[1].Roles = []string{"Reporter"}
	crm := startLinked(t, ln[0], "crm", `, "link_roles": ["Reporter"]`, crmPeople, siblings.Sibling{Slug: "projects", Address: "http://" + ln[1].Addr().String()})
	projects := startLinked(t, ln[1], "projects", "", testPeople, siblings.Sibling{Slug: "crm", Address: "http://" + crm.addr})
	ctx := context.Background()

	if _, err := projects.CallAt(ctx, "http://"+crm.addr, nil); !errors.Is(err, kit.NotHere) {
		t.Errorf("a call of an app of the company's own, where there is no company: %v", err)
	}
	links, err := projects.Links(ctx)
	if err != nil || len(links) != 1 || links[0] != (link.App{Slug: "crm", Name: "crm", Address: "http://" + crm.addr}) {
		t.Fatalf("its links: %v %v", links, err)
	}
	machine := func(from *linkedApp, to, tool string) string {
		said, err := from.Link(to).Call(ctx, nil, tool, nil)
		if err != nil {
			return err.Error()
		}
		return said.Text
	}
	for what, c := range map[string][2]string{
		"as a person":             {projects.get(t, "/ask/who", "0"), `"name":"Dana","via":"projects"`},
		"one their roles refuse":  {projects.get(t, "/ask/who", "1"), "Only a seller may."},
		"someone not in the crm":  {projects.get(t, "/ask/who", "2"), "sam@example.com isn't one of its test people"},
		"nobody present":          {machine(projects, "crm", "who"), `{"machine":{"app":"projects","roles":["Reporter"]},"person":false}`},
		"nobody, no link_roles":   {machine(crm, "projects", "who"), "names no link_roles"},
		"an app that isn't there": {machine(crm, "books", "who"), "No app named books is linked"},
		"a search":                {projects.get(t, "/_llocal/search?q=acme", "1"), `"results":[{"title":"acme for Lee","address":"http://` + crm.addr + `/deals/7","kind":"Deal","line":""}]`},
		"cards": {projects.get(t, "/_llocal/cards?address=https://example.com/&address=http://"+crm.addr+"/deals/7", "1"),
			`{"http://` + crm.addr + `/deals/7":{"address":"http://` + crm.addr + `/deals/7","kind":"","key":"","title":"For Lee","status":"","tone":"","whose":null,"facts":[],"acts":[{"tool":"tell","title":"","args":null,"asks":[]}]},"https://example.com/":null}`},
		"a word it has no tool for": {projects.get(t, "/_llocal/bell", "1"), `[]`},
		"the apps":                  {projects.get(t, "/_llocal/apps", "1"), `"here":true`},
	} {
		if !strings.Contains(c[0], c[1]) {
			t.Errorf("%s: %s, want %s", what, c[0], c[1])
		}
	}

	// Each call is a job the one before left, so nothing but its cause ties them together.
	var refused *kit.Refused
	calls := 0
	for cause := ""; calls < 50; calls++ {
		if _, err := projects.Link("crm").Call(kit.WithCause(ctx, cause), nil, "tell", nil); err != nil {
			if !errors.As(err, &refused) || refused.Status != http.StatusLoopDetected {
				t.Fatal(err)
			}
			break
		}
		cause = crm.causes[len(crm.causes)-1]
	}
	if calls != link.Deepest {
		t.Errorf("a loop through jobs stopped after %d calls", calls)
	}

	if err := projects.Mail(ctx, testPeople[1].id(), "issue-7", "Moved", "It moved."); err != nil {
		t.Error(err)
	}
	if err := projects.Mail(ctx, "lee@example.com", "issue-7", "Moved", "It moved."); !errors.As(err, &refused) {
		t.Errorf("mail to an address: %v", err)
	}
	kept, _ := os.ReadFile(projects.data + "/mail.jsonl")
	var m struct {
		Email string
		At    time.Time
		link.Mail
	}
	if err := json.Unmarshal(kept, &m); err != nil || m.Email != "lee@example.com" || m.Text != "It moved." {
		t.Errorf("the mail kept: %s %v", kept, err)
	}

	os.Unsetenv("LLOCAL_LINK")
	alone := kit.New()
	defer alone.DB.Close()
	if links, err := alone.Links(ctx); len(links) != 0 || err != nil {
		t.Errorf("a copy with no door: %v %v", links, err)
	}
	if err := alone.Mail(ctx, "u", "", "", ""); !errors.As(err, &refused) {
		t.Errorf("mail from a copy with no door: %v", err)
	}
}

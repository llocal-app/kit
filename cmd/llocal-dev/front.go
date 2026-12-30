package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"llocal.app/kit/cmd/internal/run"
	"llocal.app/kit/cmd/internal/siblings"
	"llocal.app/kit/identity"
	"llocal.app/kit/link"
	"llocal.app/kit/recipe"
)

// front stands in for llocal in front of the app at app, on host, signing people in with key.
type front struct {
	rec    *recipe.Recipe
	key    ed25519.PrivateKey
	host   string
	app    *url.URL
	people []testPerson
	links  *siblings.Door
}

func newDoor(slug, addr, host, data string, pub ed25519.PublicKey, people []testPerson, linked []siblings.Sibling) *siblings.Door {
	return &siblings.Door{
		Here:     link.App{Slug: slug, Name: slug, Address: "http://" + addr},
		Siblings: func() []siblings.Sibling { return linked },
		Keys:     identity.Keys{"dev": pub},
		Audience: host,
		Mail:     func(m link.Mail) error { return keepMail(filepath.Join(data, "mail.jsonl"), people, m) },
		Own:      &siblings.Own{},
	}
}

// keepMail adds a message to file, a JSON object a line, in place of sending it.
func keepMail(file string, people []testPerson, m link.Mail) error {
	i := slices.IndexFunc(people, func(p testPerson) bool { return p.id() == m.Person })
	if i < 0 {
		return &link.Refused{Status: http.StatusForbidden, Say: "That person isn't one of the app's."}
	}
	line, _ := json.Marshal(struct {
		At    time.Time `json:"at"`
		Email string    `json:"email"`
		link.Mail
	}{time.Now(), people[i].Email, m})
	f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// as is the test person a request comes from: the one the switch's cookie names.
func (f *front) as(r *http.Request) identity.Claims { return f.person(r).claims(f.host, f.rec) }

func (f *front) person(r *http.Request) testPerson {
	i := 0
	if c, err := r.Cookie("llocal_dev_as"); err == nil {
		i, _ = strconv.Atoi(c.Value)
	}
	return f.people[min(max(i, 0), len(f.people)-1)]
}

func (f *front) handler() http.Handler {
	door := f.rec.DoorPath()
	app := &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(f.app)
		run.Strip(r.Out.Header)
		run.Whole(r)
		p := r.In.URL.Path
		if r.In.Method == http.MethodPost && slices.ContainsFunc(f.rec.Schedules, func(s recipe.Schedule) bool { return s.Path == p }) {
			now := time.Now()
			r.Out.Header.Set(identity.ScheduleHeader, identity.SignSchedule("dev", f.key, identity.Schedule{Audience: f.host, Path: p, IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}))
			return
		}
		c := f.as(r.In)
		if door != "" && (p == door || strings.HasPrefix(p, door+"/")) {
			c.Agent = "llocal-dev"
		} else {
			c.Session = session(c)
		}
		f.sign(r.Out.Header, c)
	}}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		who, back := siblings.From(r.Header)
		switch {
		case !back:
			app.ServeHTTP(w, r)
		case !f.rec.CallsBack(r.URL.Path):
			http.Error(w, "it is called back only where its llocal.json says, in called_back", http.StatusForbidden)
		default:
			f.passes(w, r, func(h http.Header) { who.SignMachine(h, "dev", f.key, f.host, nil) })
		}
	})
	mux.HandleFunc("POST "+siblings.OwnPath, f.ownCall)
	if door != "" {
		mux.HandleFunc("POST "+door, func(w http.ResponseWriter, r *http.Request) {
			if who, linked := siblings.From(r.Header); linked {
				f.linked(w, r, who)
				return
			}
			app.ServeHTTP(w, r)
		})
	}
	mux.HandleFunc("/_llocal/", http.NotFound)
	mux.HandleFunc("GET /_llocal/me", func(w http.ResponseWriter, r *http.Request) {
		p := f.as(r)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"id": p.Subject, "email": p.Email, "name": p.Name, "groups": p.Groups, "company": p.Company, "guest": p.Guest, "owner": p.Owner, "roles": p.Roles})
	})
	mux.HandleFunc("GET /_llocal/apps", func(w http.ResponseWriter, r *http.Request) { f.links.Apps(w) })
	for _, word := range link.Words {
		mux.HandleFunc("GET /_llocal/"+word, func(w http.ResponseWriter, r *http.Request) {
			f.links.Ask(w, r, word, siblings.Caller{Email: f.as(r).Email})
		})
	}
	mux.HandleFunc("GET "+identity.PhotoPath, f.photo)
	mux.HandleFunc("/_llocal/logout", func(w http.ResponseWriter, r *http.Request) {
		if err := run.Ended(f.app.String(), f.host, "dev", f.key, []string{session(f.as(r))}); err != nil {
			log.Printf("telling the app a session ended: %v", err)
		}
		w.Write([]byte("llocal-dev keeps everyone signed in as " + f.as(r).Name + ". On llocal, this signs the person out; here, switch person at /_llocal/switch.\n"))
	})
	mux.HandleFunc("GET /_llocal/switch", func(w http.ResponseWriter, r *http.Request) {
		if to := r.URL.Query().Get("to"); to != "" {
			http.SetCookie(w, &http.Cookie{Name: "llocal_dev_as", Value: to, Path: "/"})
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<!doctype html><meta name=viewport content='width=device-width'><title>Switch person</title><ul>")
		for i, p := range f.people {
			fmt.Fprintf(w, "<li><a href='?to=%d'>%s</a> %s</li>", i, html.EscapeString(p.Name), html.EscapeString(strings.Join(p.claims(f.host, f.rec).Roles, ", ")))
		}
		fmt.Fprint(w, "</ul>")
	})
	return mux
}

func (f *front) sign(h http.Header, c identity.Claims) {
	now := time.Now()
	c.IssuedAt, c.Expires = now.Unix(), now.Add(time.Minute).Unix()
	identity.Set(h, "dev", f.key, c)
}

// linked passes on a call from a linked app's llocal-dev: as this app's test person with the
// same email, or with nobody present as llocal.json's link_roles.
func (f *front) linked(w http.ResponseWriter, r *http.Request, who siblings.Caller) {
	i := slices.IndexFunc(f.people, func(p testPerson) bool { return p.Email == who.Email })
	switch {
	case who.Nobody && len(f.rec.LinkedRoles.For(who.Via)) == 0:
		http.Error(w, "it takes no calls with nobody present: its llocal.json names no link_roles for "+who.Via, http.StatusForbidden)
		return
	case !who.Nobody && i < 0:
		http.Error(w, who.Email+" isn't one of its test people", http.StatusForbidden)
		return
	}
	f.passes(w, r, func(h http.Header) {
		if who.Nobody {
			who.SignMachine(h, "dev", f.key, f.host, f.rec.LinkedRoles.For(who.Via))
			return
		}
		f.sign(h, who.Claims(f.people[i].claims(f.host, f.rec)))
	})
}

// ownCall passes on a call from an app of the company's own to the one tool llocal.json opens to
// such apps, once somebody here has let it in.
func (f *front) ownCall(w http.ResponseWriter, r *http.Request) {
	who, is := siblings.From(r.Header)
	var args map[string]any
	switch {
	case !is || f.rec.OwnApps == "":
		http.Error(w, "it takes no calls from the company's own apps: its llocal.json names no own_apps", http.StatusForbidden)
		return
	case !f.links.Own.Lets(who):
		http.Error(w, f.links.Here.Name+" hasn't let "+who.Via+" in. Someone who decides that in "+f.links.Here.Name+" can.", http.StatusForbidden)
		return
	case json.NewDecoder(r.Body).Decode(&args) != nil:
		http.Error(w, "send JSON", http.StatusBadRequest)
		return
	}
	body := link.CallTool(f.rec.OwnApps, args)
	r.URL.Path, r.Body, r.ContentLength = f.rec.DoorPath(), io.NopCloser(bytes.NewReader(body)), int64(len(body))
	f.passes(w, r, func(h http.Header) { who.SignMachine(h, "dev", f.key, f.host, nil) })
}

// passes sends r on to the app, with who it is from as sign puts it there.
func (f *front) passes(w http.ResponseWriter, r *http.Request, sign func(http.Header)) {
	(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(f.app)
		run.Strip(r.Out.Header)
		run.Whole(r)
		sign(r.Out.Header)
	}}).ServeHTTP(w, r)
}

// Package siblings links apps run by llocal-serve or llocal-dev, as llocal links the ones it
// hosts: the door each app reaches the others through (package link), and the list of apps and
// the words (link.Words) their addresses answer.
package siblings

import (
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"llocal.app/kit/identity"
	"llocal.app/kit/link"
	"llocal.app/kit/recipe"
)

// Sibling is an app linked to the one served, at Address, whose door takes Token, if it has one.
type Sibling struct {
	Slug    string `json:"slug"`
	Address string `json:"address"`
	Token   string `json:"token,omitempty"`
}

func (s Sibling) app() link.App { return link.App{Slug: s.Slug, Name: s.Slug, Address: s.Address} }

// Header carries who a linked app's call is for, as JSON, from one app's server to another's.
const Header = "X-LLocal-Linked"

// Caller is who a linked app's call is for.
type Caller struct {
	// Via is the calling app's slug, and Cause what set the call off (link.Next).
	Via   string `json:"via"`
	Cause string `json:"cause"`
	// Nobody: the call is the app's own, with nobody present. Else it is for the person whose
	// email is Email, through their agent Agent if one asked.
	Nobody bool   `json:"nobody,omitempty"`
	Email  string `json:"email,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Search bool   `json:"search,omitempty"`
	Word   string `json:"word,omitempty"`
	// Own: the calling app is one of the company's own. Address is where it is, given by one such
	// app and by the app that calls it back.
	Own     bool   `json:"own,omitempty"`
	Address string `json:"address,omitempty"`
}

// From is the caller a request to an app's door names, and false when it names none.
func From(h http.Header) (Caller, bool) {
	var c Caller
	err := json.Unmarshal([]byte(h.Get(Header)), &c)
	return c, err == nil
}

// Claims are person's identity for a call c makes as them.
func (c Caller) Claims(person identity.Claims) identity.Claims {
	person.Via, person.Agent, person.Cause, person.Search, person.Word = c.Via, c.Agent, c.Cause, c.Search, c.Word
	return person
}

// SignMachine puts on a request to the app at audience the token of a call with nobody
// present, holding roles.
func (c Caller) SignMachine(h http.Header, kid string, key ed25519.PrivateKey, audience string, roles []string) {
	now := time.Now()
	m := identity.Machine{Audience: audience, App: c.Via, Roles: roles, Cause: c.Cause, IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}
	if c.Address != "" {
		m.ID, m.Address = c.Via, c.Address
	}
	if c.Own {
		m.App = ""
	}
	h.Set(identity.MachineHeader, identity.SignMachine(kid, key, m))
}

// Door answers one app's calls to its siblings.
type Door struct {
	// Here is the app itself, and Siblings those linked to it now.
	Here     link.App
	Siblings func() []Sibling
	// Keys and Audience check the identity an app sends back to call as its person.
	Keys     identity.Keys
	Audience string
	// Mail sends a message to one of the app's people.
	Mail func(link.Mail) error
	// Wake keeps when the app asks to be called.
	Wake func(link.Wake) error
	// Own are the company's own apps that asked to call it, or nil where there is no company.
	Own *Own
}

// Listen serves d on this machine only, and answers the address for the app's LLOCAL_LINK,
// which holds a word only the app is told.
func (d *Door) Listen() string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	word := "/" + rand.Text()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /links", func(w http.ResponseWriter, r *http.Request) {
		links := []link.App{}
		for _, s := range d.Siblings() {
			links = append(links, s.app())
		}
		answer(w, links, nil)
	})
	mux.HandleFunc("POST /call", func(w http.ResponseWriter, r *http.Request) {
		var c link.Call
		if read(w, r, &c) {
			said, err := d.call(r.Context(), c)
			answer(w, said, err)
		}
	})
	mux.HandleFunc("POST /mail", func(w http.ResponseWriter, r *http.Request) {
		var m link.Mail
		if read(w, r, &m) {
			answer(w, struct{}{}, d.Mail(m))
		}
	})
	mux.HandleFunc("POST /wake", func(w http.ResponseWriter, r *http.Request) {
		var in link.Wake
		if read(w, r, &in) {
			answer(w, struct{}{}, d.Wake(in))
		}
	})
	if d.Own != nil {
		d.listenOwn(mux)
	}
	srv := &http.Server{Handler: http.StripPrefix(word, mux), ReadHeaderTimeout: 10 * time.Second}
	go func() { log.Fatal(srv.Serve(ln)) }()
	return "http://" + ln.Addr().String() + word
}

func read(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, link.Longest))
	dec.UseNumber()
	err := dec.Decode(v)
	if err != nil {
		answer(w, nil, &link.Refused{Status: http.StatusBadRequest, Say: "Send JSON of up to 64 KB."})
	}
	return err == nil
}

func answer(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		refused := &link.Refused{Status: http.StatusBadGateway, Say: err.Error()}
		errors.As(err, &refused)
		w.WriteHeader(refused.Status)
		v = refused
	}
	json.NewEncoder(w).Encode(v)
}

func (d *Door) call(ctx context.Context, c link.Call) (link.Answer, error) {
	siblings := d.Siblings()
	i := slices.IndexFunc(siblings, func(s Sibling) bool { return s.Slug == c.Slug })
	if i < 0 {
		return link.Answer{}, &link.Refused{Status: http.StatusNotFound, Say: "No app named " + c.Slug + " is linked to this one."}
	}
	who := Caller{Via: d.Here.Slug, Nobody: c.For == ""}
	if c.For != "" {
		person, err := identity.Verify(d.Keys, c.For, d.Audience, time.Now())
		if err != nil || person.Word != "" {
			return link.Answer{}, &link.Refused{Status: http.StatusForbidden, Say: "The request this call is for is over, or was another app's."}
		}
		who.Email, who.Agent, c.Cause = person.Email, person.Agent, cmp.Or(person.Cause, c.Cause)
	}
	var ok bool
	if who.Cause, ok = link.Next(c.Cause); !ok {
		return link.Answer{}, &link.Refused{Status: http.StatusLoopDetected, Say: "The two apps keep setting each other off, so this call was stopped."}
	}
	return siblings[i].call(ctx, link.CallTool(c.Tool, c.Args), who)
}

var client = &http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (s Sibling) call(ctx context.Context, body []byte, who Caller) (link.Answer, error) {
	said, err := s.ask(ctx, body, who)
	if err != nil {
		return link.Answer{}, err
	}
	return link.Said(said)
}

func (s Sibling) ask(ctx context.Context, body []byte, who Caller) ([]byte, error) {
	return s.read(ctx, recipe.Door, body, who)
}

func (s Sibling) post(ctx context.Context, path string, header http.Header, body []byte, who Caller) (*link.Backed, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.Address+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	caller, _ := json.Marshal(who)
	req.Header = header
	req.Header.Set(Header, string(caller))
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s didn't answer", s.Slug)
	}
	defer res.Body.Close()
	said, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%s didn't answer", s.Slug)
	}
	return &link.Backed{Status: res.StatusCode, Type: res.Header.Get("Content-Type"), Body: string(said)}, nil
}

func (s Sibling) read(ctx context.Context, path string, body []byte, who Caller) ([]byte, error) {
	said, err := s.post(ctx, path, http.Header{"Content-Type": {"application/json"}}, body, who)
	if err != nil {
		return nil, err
	}
	if said.Status != http.StatusOK {
		why := &link.Refused{Say: strings.TrimSpace(said.Body)}
		json.Unmarshal([]byte(said.Body), why)
		return nil, &link.Refused{Status: http.StatusForbidden, Say: s.Slug + " refused the call: " + why.Say}
	}
	return []byte(said.Body), nil
}

// Apps answers GET /_llocal/apps: the app itself, then its siblings.
func (d *Door) Apps(w http.ResponseWriter) {
	places := []link.Place{{App: d.Here, Here: true}}
	for _, s := range d.Siblings() {
		places = append(places, link.Place{App: s.app()})
	}
	answer(w, places, nil)
}

// Ask answers GET /_llocal/ and word, one of link.Words, for who: what each sibling says to it, in
// two seconds.
func (d *Door) Ask(w http.ResponseWriter, r *http.Request, word string, who Caller) {
	args, err := link.Args(word, r.URL.Query())
	if err != nil {
		answer(w, nil, &link.Refused{Status: http.StatusBadRequest, Say: err.Error()})
		return
	}
	who.Word, who.Search = word, word == "search"
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	has := func(s Sibling, address string) bool {
		u, err := url.Parse(address)
		return err == nil && u.Scheme+"://"+u.Host == s.Address
	}
	answer(w, link.Gather(word, args, d.Siblings(), has, func(s Sibling, args map[string]any) *link.Found {
		return s.find(ctx, word, args, who)
	}), nil)
}

// find is what s says to args by its tool named word, or nil for one without it.
func (s Sibling) find(ctx context.Context, word string, args map[string]any, who Caller) *link.Found {
	f := link.NewFound(word, link.Place{App: s.app()})
	var tools map[string]link.Tool
	var said link.Answer
	body, err := s.ask(ctx, link.ListTools(), who)
	if err == nil {
		tools, err = link.Tools(body)
	}
	if err == nil && !tools[word].Reads {
		return nil
	}
	if err == nil {
		said, err = s.call(ctx, link.CallTool(word, args), who)
	}
	if err != nil {
		f.Failed = true
		return f
	}
	f.Take(word, args, said, tools)
	return f
}

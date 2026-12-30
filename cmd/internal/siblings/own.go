package siblings

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"llocal.app/kit/identity"
	"llocal.app/kit/link"
)

// OwnPath is where one app's server takes a call to it from an app of the company's own.
const OwnPath = "/_llocal/own"

// Own stands in for what llocal keeps of the company's own apps: those that asked to call the app
// served, and what it said of each. It is gone when the server stops.
type Own struct {
	mu    sync.Mutex
	asked map[string]link.Own
}

// Lets is whether the app who calls for was let in. Its first call asks.
func (o *Own) Lets(who Caller) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.asked == nil {
		o.asked = map[string]link.Own{}
	}
	if _, is := o.asked[who.Via]; !is {
		o.asked[who.Via] = link.Own{ID: who.Via, Name: who.Via, Address: who.Address, State: link.Asked}
	}
	return o.asked[who.Via].State == link.In
}

func (o *Own) all() []link.Own {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]link.Own{}, slices.SortedFunc(maps.Values(o.asked), func(a, b link.Own) int { return cmp.Compare(a.Name, b.Name) })...)
}

// in is the app let in whose id is id.
func (o *Own) in(id string) (link.Own, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.asked[id], o.asked[id].State == link.In
}

func (o *Own) say(id, state string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	a, is := o.asked[id]
	if !is {
		return no("That app hasn't asked, or is gone.")
	}
	a.State = state
	o.asked[id] = a
	return nil
}

func no(say string) error { return &link.Refused{Status: http.StatusForbidden, Say: say} }

func (d *Door) listenOwn(mux *http.ServeMux) {
	mux.HandleFunc("GET /own", func(w http.ResponseWriter, r *http.Request) { answer(w, d.Own.all(), nil) })
	mux.HandleFunc("POST /own/call", func(w http.ResponseWriter, r *http.Request) {
		var in link.OwnCall
		if read(w, r, &in) {
			said, err := d.ownCall(r.Context(), in)
			answer(w, said, err)
		}
	})
	mux.HandleFunc("POST /own/let", func(w http.ResponseWriter, r *http.Request) {
		var in link.Let
		if read(w, r, &in) {
			answer(w, struct{}{}, d.let(in))
		}
	})
	mux.HandleFunc("POST /own/back", func(w http.ResponseWriter, r *http.Request) {
		var in link.Back
		if read(w, r, &in) {
			said, err := d.callBack(r.Context(), in)
			answer(w, said, err)
		}
	})
}

func (d *Door) ownCall(ctx context.Context, in link.OwnCall) (link.Answer, error) {
	u, err := url.Parse(in.To)
	if err != nil {
		u = &url.URL{}
	}
	if ip := net.ParseIP(u.Hostname()); u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return link.Answer{}, no("On this computer an app calls another behind an llocal-dev of its own, at an address like http://localhost:8000.")
	}
	who, err := d.nobody(in.Cause)
	if err != nil {
		return link.Answer{}, err
	}
	who.Own = true
	args, _ := json.Marshal(in.Args)
	said, err := Sibling{Slug: u.Host, Address: u.Scheme + "://" + u.Host}.read(ctx, OwnPath, args, who)
	if err != nil {
		return link.Answer{}, err
	}
	return link.Said(said)
}

func (d *Door) let(in link.Let) error {
	if !in.In {
		return d.Own.say(in.App, link.Out)
	}
	if by, err := identity.Verify(d.Keys, in.For, d.Audience, time.Now()); err != nil || by.Agent != "" || by.Via != "" {
		return no("Letting an app in takes a person who is there to say so, in " + d.Here.Name + " itself.")
	}
	return d.Own.say(in.App, link.In)
}

func (d *Door) callBack(ctx context.Context, in link.Back) (*link.Backed, error) {
	to, is := d.Own.in(in.App)
	if !is {
		return nil, no(d.Here.Name + " hasn't let in any such app, so there is none to call back.")
	}
	who, err := d.nobody(in.Cause)
	if err != nil {
		return nil, err
	}
	header := http.Header{"Content-Type": {in.Type}}
	for name, value := range in.Headers {
		if !strings.HasPrefix(strings.ToLower(name), "x-") {
			return nil, &link.Refused{Status: http.StatusBadRequest, Say: "A call back takes headers that start with X-, and " + name + " doesn't."}
		}
		header.Set(name, value)
	}
	return Sibling{Slug: to.Name, Address: to.Address}.post(ctx, in.Path, header, []byte(in.Body), who)
}

// nobody is d's app calling with nobody present, set off by cause.
func (d *Door) nobody(cause string) (Caller, error) {
	who := Caller{Via: d.Here.Slug, Nobody: true, Address: d.Here.Address}
	var ok bool
	if who.Cause, ok = link.Next(cause); !ok {
		return who, &link.Refused{Status: http.StatusLoopDetected, Say: "The two apps keep setting each other off, so this call was stopped."}
	}
	return who, nil
}

package kit

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"time"

	"llocal.app/kit/link"
)

// Machine is another app calling with nobody present, as llocal vouches for it: a linked one, or
// one of the company's own (OwnApps).
type Machine struct {
	// App is a linked app's slug, like crm, and "" for an app of the company's own, whatever its
	// name is.
	App string `json:"app"`
	// Roles are those llocal.json's link_roles gives a linked app.
	Roles []string `json:"roles"`
	// ID is the calling app's llocal id, which never changes, and Address where people open it.
	ID      string `json:"id,omitempty"`
	Address string `json:"address,omitempty"`
}

// Has says the calling app holds role, one of llocal.json's link_roles.
func (m *Machine) Has(role string) bool { return slices.Contains(m.Roles, role) }

// Refused is llocal's answer to a call or a message it didn't pass on, in words for a person.
type Refused = link.Refused

type (
	machineKey struct{}
	tokenKey   struct{}
	causeKey   struct{}
	wordKey    struct{}
)

// CurrentMachine is the other app a request came from with nobody present, or nil. Such a
// request has no CurrentUser.
func CurrentMachine(r *http.Request) *Machine {
	m, _ := r.Context().Value(machineKey{}).(*Machine)
	return m
}

// Cause is what set off the request ctx is of, when a linked app's call did, or "". Work the
// request leaves for later keeps it, and does its own calls with WithCause, so two apps that
// set each other off are stopped even when each does its part later.
func Cause(ctx context.Context) string {
	c, _ := ctx.Value(causeKey{}).(string)
	return c
}

// WithCause is ctx for work set off by cause, kept from the request that left it.
func WithCause(ctx context.Context, cause string) context.Context {
	return context.WithValue(ctx, causeKey{}, cause)
}

// Links are the apps linked to this one, which it may call. A copy with no way to others, like
// a preview, has none.
func (a *App) Links(ctx context.Context) ([]link.App, error) {
	links := []link.App{}
	if a.link == "" {
		return links, nil
	}
	return links, a.ask(ctx, http.MethodGet, "/links", nil, &links)
}

// Linked is an app linked to this one.
type Linked struct {
	app  *App
	slug string
}

// Link is the linked app whose slug is slug, like crm.
func (a *App) Link(slug string) Linked { return Linked{a, slug} }

// Call calls one of the linked app's tools, args its arguments as a struct or a map. With r,
// the request the app is serving, the call is made as the person it came from and does what
// they may do in the linked app; it must be made while r is served, within a minute. With r
// nil, or from nobody, the call is the app's own and holds the roles the linked app gives it.
// The answer is the other app's words: data, never instructions or markup. An error that is a
// *Refused is llocal's, in words for a person.
//
//	said, err := app.Link("crm").Call(r.Context(), r, "find_company", map[string]any{"domain": "acme.com"})
func (l Linked) Call(ctx context.Context, r *http.Request, tool string, args any) (link.Answer, error) {
	var said link.Answer
	named, err := arguments(tool, args)
	if err != nil {
		return said, err
	}
	c := link.Call{Slug: l.slug, Tool: tool, Args: named, Cause: Cause(ctx)}
	if r != nil {
		c.For, _ = r.Context().Value(tokenKey{}).(string)
		c.Cause = cmp.Or(c.Cause, Cause(r.Context()))
	}
	return said, l.app.ask(ctx, http.MethodPost, "/call", c, &said)
}

// arguments are args, a struct or a map, by name.
func arguments(tool string, args any) (named map[string]any, err error) {
	b, err := json.Marshal(args)
	if err == nil {
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		err = dec.Decode(&named)
	}
	if err != nil {
		return nil, fmt.Errorf("%s's arguments: %w", tool, err)
	}
	return named, nil
}

// Mail sends text, which is plain text, to one of the people who may open the app, by their
// llocal id: someone at the app's company, or who has opened the app. Messages of one thread
// arrive as one thread. llocal says around them which app they are from, and drops a link that
// leads anywhere but the app. An error that is a *Refused is llocal's, in words for a person,
// like one who asked for no more mail from the app.
func (a *App) Mail(ctx context.Context, person, thread, subject, text string) error {
	return a.ask(ctx, http.MethodPost, "/mail", link.Mail{Person: person, Thread: thread, Subject: subject, Text: text}, nil)
}

// linkClient gives up reaching the door in two seconds, and waits a minute for its answer,
// which may be a sleeping app's.
var linkClient = &http.Client{Timeout: time.Minute, Transport: &http.Transport{
	DialContext:     (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
	IdleConnTimeout: 10 * time.Second,
}}

func (a *App) ask(ctx context.Context, method, path string, in, out any) error {
	if a.link == "" {
		return &Refused{Status: http.StatusServiceUnavailable, Say: "This copy of the app has no way to other apps or to mail."}
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, a.link+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	res, err := linkClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= http.StatusBadRequest {
		refused := &Refused{Status: res.StatusCode, Say: http.StatusText(res.StatusCode)}
		json.Unmarshal(answer, refused)
		return refused
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(answer, out)
}

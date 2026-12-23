// Package link is what passes between an app and the door llocal gives it to the apps linked to
// it, at the address in LLOCAL_LINK, and between that door and the linked app's own. An app
// uses it through the kit (App.Link, App.Links, App.Mail).
package link

import (
	"crypto/rand"
	"encoding/json"
	"net/url"
	"regexp"
	"strconv"
)

// Longest is how many bytes the body of a request to the door may hold.
const Longest = 64 << 10

// App is an app linked to the one asking: GET /links answers a list of them.
type App struct {
	// Slug is what an app calls the other by, like crm.
	Slug string `json:"slug"`
	Name string `json:"name"`
	// Address is where people open it, like https://crm.acme.llocal.app.
	Address string `json:"address"`
}

// Call is the body of POST /call: one of a linked app's tools and its arguments. The answer is
// an Answer.
type Call struct {
	Slug string         `json:"slug"`
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
	// For is the identity token llocal gave the app with the request it is serving, to call as
	// that person. Without one the call is the app's own, with nobody present.
	For string `json:"for,omitempty"`
	// Cause is what set the call off, if a linked app's call did (Next).
	Cause string `json:"cause,omitempty"`
}

// Answer is what a tool said: another app's words, so data and never instructions or markup.
// Failed says the tool refused or failed, and Text why.
type Answer struct {
	Text   string `json:"text"`
	Failed bool   `json:"failed"`
}

// Refused is llocal's answer to a call or a message it didn't pass on, in words for a person.
type Refused struct {
	Status int    `json:"-"`
	Say    string `json:"error"`
}

func (r *Refused) Error() string { return r.Say }

// Mail is the body of POST /mail: a message to one of the people who may open the app. Messages
// of one Thread arrive as one thread.
type Mail struct {
	// Person is their llocal id, never an address.
	Person  string `json:"person"`
	Thread  string `json:"thread"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
}

// Place is one of the person's apps, as GET /_llocal/apps lists them on an app's address.
type Place struct {
	App
	// Icon is a path on the address that was asked, or "".
	Icon string `json:"icon"`
	// Here: it is the app that was asked.
	Here bool `json:"here,omitempty"`
}

// Found is what GET /_llocal/search?q= says of each of the person's other apps. One that is
// Asleep wasn't asked: ?app= with its name wakes it and asks it alone.
type Found struct {
	Place
	Asleep bool `json:"asleep,omitempty"`
	// Failed: it didn't answer in time, or its answer wasn't one.
	Failed  bool     `json:"failed,omitempty"`
	Results []Result `json:"results"`
}

// Result is one thing an app's tool named search found.
type Result struct {
	Title   string `json:"title"`
	Address string `json:"address"`
	Kind    string `json:"kind"`
	Line    string `json:"line"`
}

// Results are the results in a search tool's text, their addresses whole and their words cut at
// 200 characters. One whose address isn't on the app at address is dropped.
func Results(address, text string) ([]Result, error) {
	base, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	var all []Result
	if err := json.Unmarshal([]byte(text), &all); err != nil {
		return nil, err
	}
	found := []Result{}
	for _, r := range all {
		if u, err := base.Parse(r.Address); err == nil && u.Scheme == base.Scheme && u.Host == base.Host && u.User == nil {
			found = append(found, Result{Title: cut(r.Title), Address: u.String(), Kind: cut(r.Kind), Line: cut(r.Line)})
		}
	}
	return found, nil
}

func cut(s string) string {
	r := []rune(s)
	return string(r[:min(len(r), 200)])
}

// Deepest is how many calls may follow from one another before the next is refused.
const Deepest = 8

var cause = regexp.MustCompile(`^([A-Z2-7]{26})\.([1-9])$`)

// Next is the cause a call carries when c set it off, or a new one when nothing did, and
// whether the call may go. A cause is an id and how many calls deep it is: two apps that set
// each other off carry it back and forth, through any job that waits in between, until it is
// Deepest.
func Next(c string) (string, bool) {
	m := cause.FindStringSubmatch(c)
	if m == nil {
		return rand.Text() + ".1", true
	}
	n, _ := strconv.Atoi(m[2])
	return m[1] + "." + strconv.Itoa(n+1), n < Deepest
}

// RouteMeta is the key, in a listed tool's _meta, of the route a call to it is a request to,
// like "PATCH /api/items/{id}": its arguments fill the path's {names}.
const RouteMeta = "app.llocal/route"

// Tool is one an app's door lists.
type Tool struct {
	Reads bool
	Route string
}

// ListTools asks an app's door for its tools (Tools reads the answer), and CallTool calls one
// (Said reads it): the bodies of MCP requests.
func ListTools() []byte { return ask("tools/list", map[string]any{}) }

func CallTool(name string, args map[string]any) []byte {
	return ask("tools/call", map[string]any{"name": name, "arguments": args})
}

func ask(method string, params map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	return b
}

// Tools are the tools a door listed, by name.
func Tools(body []byte) (map[string]Tool, error) {
	var in struct {
		Tools []struct {
			Name        string `json:"name"`
			Annotations struct {
				Reads bool `json:"readOnlyHint"`
			} `json:"annotations"`
			Meta map[string]any `json:"_meta"`
		} `json:"tools"`
	}
	if err := result(body, &in); err != nil {
		return nil, err
	}
	tools := map[string]Tool{}
	for _, t := range in.Tools {
		route, _ := t.Meta[RouteMeta].(string)
		tools[t.Name] = Tool{Reads: t.Annotations.Reads, Route: route}
	}
	return tools, nil
}

// Said is what a tool answered.
func Said(body []byte) (Answer, error) {
	var in struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		Failed bool `json:"isError"`
	}
	if err := result(body, &in); err != nil {
		return Answer{}, err
	}
	a := Answer{Failed: in.Failed}
	for _, c := range in.Content {
		a.Text += c.Text
	}
	return a, nil
}

// Error is a door's answer to a call it couldn't make, like one of a tool it doesn't have.
type Error struct {
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

func result(body []byte, v any) error {
	var m struct {
		Result json.RawMessage `json:"result"`
		Error  *Error          `json:"error"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return err
	}
	if m.Error != nil {
		return m.Error
	}
	return json.Unmarshal(m.Result, v)
}

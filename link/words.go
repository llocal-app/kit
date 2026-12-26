package link

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// Words are what llocal asks a person's other apps, as them, for a page of the app they are in,
// which asks its own address at /_llocal/ and the word. An app answers one with its tool of that
// name, on a GET.
var Words = []string{"search", "cards", "talk", "bell", "day", "person"}

// addressMax is how long an address a page asks about may be.
const addressMax = 2000

// Args are the arguments of the tool word for a page's question q, or, as an error, what it lacks.
func Args(word string, q url.Values) (map[string]any, error) {
	fits := func(name string, most int) bool {
		return q.Get(name) != "" && utf8.RuneCountInString(q.Get(name)) <= most
	}
	switch word {
	case "search":
		if !fits("q", 200) {
			return nil, errors.New("search for up to 200 characters")
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		return map[string]any{"q": q.Get("q"), "limit": min(max(cmp.Or(limit, 5), 1), 20)}, nil
	case "cards":
		if n := len(q["address"]); n == 0 || n > 20 {
			return nil, errors.New("ask for the cards of 1 to 20 addresses, each as address=")
		}
		return map[string]any{"addresses": q["address"]}, nil
	case "talk":
		if !fits("address", addressMax) {
			return nil, errors.New("name a page by its whole address, as address=")
		}
		return map[string]any{"address": q.Get("address")}, nil
	case "person":
		if !fits("id", 200) {
			return nil, errors.New("name a person by their llocal id, as id=")
		}
		return map[string]any{"id": q.Get("id")}, nil
	}
	return map[string]any{}, nil
}

// Card is what a page's address shows wherever somebody pasted it, as the person looking may see
// it: an app's tool named cards answers one, or null, for each address it is asked.
type Card struct {
	Address string `json:"address"`
	// Kind is what it is, like Deal, and Key what people call it by, like PAY-12, or "".
	Kind   string `json:"kind"`
	Key    string `json:"key"`
	Title  string `json:"title"`
	Status string `json:"status"`
	// Tone is what Status amounts to: todo, progress, done, out or dropped, or "".
	Tone  string `json:"tone"`
	Whose *Whose `json:"whose"`
	// Facts are up to five names and values.
	Facts [][2]string `json:"facts"`
	// Acts are up to three things the person may do to it now.
	Acts []Act `json:"acts"`
}

// Whose is the person something is with, by their llocal id.
type Whose struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Act is one of the app's tools, to be called as the person with Args and what Asks asks for.
type Act struct {
	Tool  string                     `json:"tool"`
	Title string                     `json:"title"`
	Args  map[string]json.RawMessage `json:"args"`
	Asks  []Ask                      `json:"asks"`
}

// Ask is one more argument of an Act, from the person: one of Values, if there are any.
type Ask struct {
	Name   string   `json:"name"`
	Title  string   `json:"title"`
	Kind   string   `json:"kind"`
	Values []string `json:"values"`
}

// Talk is a conversation about an address, which a tool named talk answers a list of.
type Talk struct {
	Address string `json:"address"`
	Title   string `json:"title"`
	// Kind is channel, thread or direct.
	Kind string `json:"kind"`
	// People are the llocal ids of up to 20 of those in it.
	People []string `json:"people"`
	Count  int      `json:"count"`
	At     string   `json:"at"`
	Line   string   `json:"line"`
}

// Bell is what a tool named bell answers: how many of the person's notices in the app are
// unread, and the newest 20.
type Bell struct {
	Count   int      `json:"count"`
	Notices []Notice `json:"notices"`
}

type Notice struct {
	// ID is the app's own, a number or text.
	ID      json.RawMessage `json:"id"`
	Address string          `json:"address"`
	Title   string          `json:"title"`
	Line    string          `json:"line"`
	At      string          `json:"at"`
	Read    bool            `json:"read"`
}

// Due is something that waits for the person, of which a tool named day answers up to five.
type Due struct {
	Address string `json:"address"`
	Title   string `json:"title"`
	Line    string `json:"line"`
	Act     *Act   `json:"act,omitempty"`
}

// About is a line on who somebody is in an app, of which a tool named person answers up to two.
type About struct {
	Line    string `json:"line"`
	Address string `json:"address"`
}

// Gather asks each of apps word at once, by ask, and is what the page that asked is told: a list
// of what each Found, left out where ask is nil. For cards it is one map from each address to its
// card, asked of the app that has it alone: null where the person has none to see, and without
// the address where that app didn't answer.
func Gather[A any](word string, args map[string]any, apps []A, has func(app A, address string) bool, ask func(app A, args map[string]any) *Found) any {
	addresses, _ := args["addresses"].([]string)
	found, pages := make([]*Found, len(apps)), make([][]string, len(apps))
	var wg sync.WaitGroup
	for i, a := range apps {
		args := args
		if word == "cards" {
			pages[i] = slices.DeleteFunc(slices.Clone(addresses), func(address string) bool { return len(address) > addressMax || !has(a, address) })
			if len(pages[i]) == 0 {
				continue
			}
			args = map[string]any{"addresses": pages[i]}
		}
		wg.Go(func() { found[i] = ask(a, args) })
	}
	wg.Wait()
	if word != "cards" {
		return slices.DeleteFunc(found, func(f *Found) bool { return f == nil })
	}
	cards := map[string]*Card{}
	for _, address := range addresses {
		cards[address] = nil
	}
	for i, f := range found {
		for j, address := range pages[i] {
			switch {
			case f == nil:
			case f.Failed:
				delete(cards, address)
			default:
				cards[address] = f.Answer.([]*Card)[j]
			}
		}
	}
	return cards
}

// longest is how much of an answer to a word llocal reads: as much as a kit app's tool gives.
const longest = 32 << 10

// NewFound is what the app at p says to word before it has said anything.
func NewFound(word string, p Place) *Found {
	f := &Found{Place: p}
	if word == "search" {
		f.Results = []Result{}
	}
	return f
}

// Take reads into f what the app's tool named word said, asked with args. It takes the app for a
// hostile one: words that are too long are cut, what leads off the app is dropped, as is an act
// of a tool that isn't one of tools, and an answer that isn't the word's is a failure.
func (f *Found) Take(word string, args map[string]any, said Answer, tools map[string]Tool) {
	base, err := url.Parse(f.Address)
	var answer any
	if err == nil {
		answer, err = reader{base, tools}.read(word, args, said.Text)
	}
	switch {
	case said.Failed || err != nil:
		f.Failed = true
	case word == "search":
		f.Results = answer.([]Result)
	default:
		f.Answer = answer
	}
}

type reader struct {
	base  *url.URL
	tools map[string]Tool
}

func (r reader) read(word string, args map[string]any, text string) (any, error) {
	if len(text) > longest {
		return nil, errors.New("the answer is too long")
	}
	switch word {
	case "search":
		return list(text, args["limit"].(int), func(f *Result) bool {
			trim(&f.Title, &f.Kind, &f.Line)
			return r.on(&f.Address)
		})
	case "cards":
		var cards []*Card
		err := json.Unmarshal([]byte(text), &cards)
		if err == nil && len(cards) != len(args["addresses"].([]string)) {
			err = errors.New("it isn't a card, or null, for each address")
		}
		for i, c := range cards {
			if c != nil && !r.card(c) {
				cards[i] = nil
			}
		}
		return cards, err
	case "talk":
		return list(text, 20, func(t *Talk) bool {
			trim(&t.Title, &t.At, &t.Line)
			t.Count = max(t.Count, 0)
			t.People = some(t.People, 20, func(id *string) bool { trim(id); return true })
			return slices.Contains([]string{"channel", "thread", "direct"}, t.Kind) && r.on(&t.Address)
		})
	case "bell":
		var b Bell
		if err := json.Unmarshal([]byte(text), &b); err != nil {
			return nil, err
		}
		b.Count = max(b.Count, 0)
		b.Notices = some(b.Notices, 20, func(n *Notice) bool {
			trim(&n.Title, &n.Line, &n.At)
			return len(n.ID) > 0 && strings.ContainsRune(`"-0123456789`, rune(n.ID[0])) && r.on(&n.Address)
		})
		return b, nil
	case "day":
		return list(text, 5, func(d *Due) bool {
			trim(&d.Title, &d.Line)
			if d.Act != nil && !r.act(d.Act) {
				d.Act = nil
			}
			return r.on(&d.Address)
		})
	case "person":
		return list(text, 2, func(a *About) bool {
			trim(&a.Line)
			return r.on(&a.Address)
		})
	}
	return nil, errors.New("no such word: " + word)
}

func (r reader) card(c *Card) bool {
	trim(&c.Kind, &c.Key, &c.Title, &c.Status)
	if !slices.Contains([]string{"todo", "progress", "done", "out", "dropped"}, c.Tone) {
		c.Tone = ""
	}
	if c.Whose != nil {
		trim(&c.Whose.ID, &c.Whose.Name)
	}
	c.Facts = some(c.Facts, 5, func(f *[2]string) bool { trim(&f[0], &f[1]); return true })
	c.Acts = some(c.Acts, 3, r.act)
	return r.on(&c.Address)
}

func (r reader) act(a *Act) bool {
	trim(&a.Title)
	a.Asks = some(a.Asks, 5, func(k *Ask) bool {
		trim(&k.Name, &k.Title, &k.Kind)
		k.Values = some(k.Values, 50, func(v *string) bool { trim(v); return true })
		return true
	})
	_, ok := r.tools[a.Tool]
	return ok
}

// on makes address whole, and is false for one that isn't a page of the app.
func (r reader) on(address *string) bool {
	u, err := r.base.Parse(*address)
	if err != nil || u.Scheme != r.base.Scheme || u.Host != r.base.Host || u.User != nil {
		return false
	}
	*address = u.String()
	return true
}

func list[T any](text string, most int, keep func(*T) bool) ([]T, error) {
	var all []T
	err := json.Unmarshal([]byte(text), &all)
	return some(all, most, keep), err
}

// some are the first most of all that keep keeps, as it leaves them.
func some[T any](all []T, most int, keep func(*T) bool) []T {
	kept := []T{}
	for _, v := range all {
		if len(kept) < most && keep(&v) {
			kept = append(kept, v)
		}
	}
	return kept
}

// trim cuts words at 200 characters, without those that turn the direction of what is around
// them.
func trim(words ...*string) {
	for _, w := range words {
		r := slices.DeleteFunc([]rune(*w), func(c rune) bool { return unicode.Is(unicode.Bidi_Control, c) })
		*w = string(r[:min(len(r), 200)])
	}
}

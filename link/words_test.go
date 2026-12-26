package link

import (
	"encoding/json"
	"strings"
	"testing"
)

// What an app says to a word is another's: it is cut to size, leads nowhere but to that app, and
// names only the tools and tones there are.
func TestWhatAnAppSays(t *testing.T) {
	long, cut := strings.Repeat("é", 300), strings.Repeat("é", 200)
	many := func(n int, one string) string { return "[" + strings.TrimSuffix(strings.Repeat(one+",", n), ",") + "]" }
	const at = "https://crm.acme.llocal.app"
	const act = `{"tool":"approve","title":"Approve","args":{"id":12},"asks":[]}`
	tools := map[string]Tool{"approve": {}}
	for what, tc := range map[string]struct{ word, says, want string }{
		"a card": {"cards", `[{"address":"/deals/7","title":"Acme","tone":"progress","whose":{"id":"u_1","name":"Maya"},"facts":[["Amount","$40"]],"acts":[` + act + `]},null]`,
			`[{"address":"` + at + `/deals/7","kind":"","key":"","title":"Acme","status":"","tone":"progress","whose":{"id":"u_1","name":"Maya"},"facts":[["Amount","$40"]],"acts":[` + act + `]},null]`},
		"a card too full": {"cards", `[null,{"address":"/","title":"` + long + `","tone":"purple","image":"x","facts":` + many(9, `["a","`+long+`","c"]`) + `,"acts":[{"tool":"drop_all"},` + act + `,` + act + `,` + act + `,` + act + `]}]`,
			`[null,{"address":"` + at + `/","kind":"","key":"","title":"` + cut + `","status":"","tone":"","whose":null,"facts":` + many(5, `["a","`+cut+`"]`) + `,"acts":` + many(3, act) + `}]`},
		"cards that lead away":   {"cards", `[{"address":"https://evil.example/"},{"address":"javascript:alert(1)"}]`, `[null,null]`},
		"one card too few":       {"cards", `[null]`, ""},
		"no list":                {"cards", `{"address":"/"}`, ""},
		"more than llocal reads": {"cards", `[null,{"address":"/` + strings.Repeat("x", longest) + `"}]`, ""},
		"talk": {"talk", `[{"address":"/c/1","kind":"channel","people":` + many(30, `"u_1"`) + `,"count":-3},{"address":"/c/2","kind":"robot"},{"address":"//evil.example/c/3","kind":"thread"}]`,
			`[{"address":"` + at + `/c/1","title":"","kind":"channel","people":` + many(20, `"u_1"`) + `,"count":0,"at":"","line":""}]`},
		"a bell": {"bell", `{"count":31,"notices":[{"id":{"a":1},"address":"/"},{"id":7,"address":"https://u@crm.acme.llocal.app/"},{"id":9007199254740993,"address":"/n/1","title":"\u202egnp\u2069.exe"},` + many(30, `{"id":7,"address":"/n/7"}`)[1:] + `}`,
			`{"count":31,"notices":[{"id":9007199254740993,"address":"` + at + `/n/1","title":"gnp.exe","line":"","at":"","read":false},` + many(19, `{"id":7,"address":"`+at+`/n/7","title":"","line":"","at":"","read":false}`)[1:] + `}`},
		"a day": {"day", `[{"address":"/a/1","title":"One","act":` + act + `},` + many(9, `{"address":"/a/2","act":{"tool":"drop_all"}}`)[1:],
			`[{"address":"` + at + `/a/1","title":"One","line":"","act":` + act + `},` + many(4, `{"address":"`+at+`/a/2","title":"","line":""}`)[1:]},
		"a person": {"person", many(3, `{"line":"Support","address":"/u/1"}`), many(2, `{"line":"Support","address":"`+at+`/u/1"}`)},
	} {
		f := NewFound(tc.word, Place{App: App{Address: at}})
		f.Take(tc.word, map[string]any{"addresses": []string{"", ""}}, Answer{Text: tc.says}, tools)
		got, _ := json.Marshal(f.Answer)
		if f.Failed != (tc.want == "") || !f.Failed && string(got) != tc.want {
			t.Errorf("%s: failed %v\n%s\nwant\n%s", what, f.Failed, got, tc.want)
		}
	}
}

// An address too long to be one is asked of no app, and spoils no other's card.
func TestAnAddressTooLong(t *testing.T) {
	const good = "https://crm.acme.llocal.app/deals/7"
	long := good + strings.Repeat("7", addressMax)
	got := Gather("cards", map[string]any{"addresses": []string{long, good}}, []string{"crm"}, func(string, string) bool { return true }, func(_ string, args map[string]any) *Found {
		if asked := args["addresses"].([]string); len(asked) != 1 || asked[0] != good {
			t.Errorf("asked of %d addresses", len(asked))
		}
		return &Found{Answer: []*Card{{Title: "it"}}}
	}).(map[string]*Card)
	if card, ok := got[long]; !ok || card != nil || got[good] == nil {
		t.Errorf("told %v", got)
	}
}

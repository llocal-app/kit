package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"llocal.app/kit/identity"
	"llocal.app/kit/link"
	"llocal.app/kit/recipe"
)

// An app linked with llocal-serve connect is called with the token its own llocal-serve made:
// as its one person, or as a machine holding link_roles, and never more.
func TestALinkedApp(t *testing.T) {
	var crm *server
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { crm.ServeHTTP(w, r) }))
	defer front.Close()
	token, kept := newSecret("projects")
	crm = testServer(t, func(c *config) { c.URL, c.Tokens = front.URL, []secret{kept} })
	crm.rec.LinkedRoles = recipe.LinkRoles{"projects": {"Sales"}}
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		who, err := identity.Verify(crm.keys(), r.Header.Get(identity.Header), "127.0.0.1", time.Now())
		var said any = map[string]any{"owner": who.Owner, "via": who.Via, "agent": who.Agent, "word": who.Word}
		if err != nil {
			said, _ = identity.VerifyMachine(crm.keys(), r.Header.Get(identity.MachineHeader), "127.0.0.1", time.Now())
		}
		text, _ := json.Marshal(said)
		if who.Word != "" {
			text = []byte(`[{"title":"` + who.Word + ` for ` + who.Via + `"}]`)
		}
		json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"content": []map[string]string{{"text": string(text)}},
			"tools": []map[string]any{{"name": "cards", "annotations": map[string]bool{"readOnlyHint": true}}}}})
	}))
	defer app.Close()
	to, _ := url.Parse(app.URL)
	*crm.app = *to

	projects := testServer(t, withPassword)
	run := func(asked string, args ...string) error {
		return update(projects.file, func(c *config) error { return command(projects.file, c, args, asked) })
	}
	if err := run(token, "connect", "crm", "http://crm.example.com"); err == nil {
		t.Error("a token would go over plain HTTP")
	}
	door := projects.links.Listen()
	call := func(path string, body any) string {
		b, _ := json.Marshal(body)
		res, err := http.Post(door+path, "application/json", strings.NewReader(string(b)))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		return string(out)
	}
	mine := projects.owner(projects.config(), "Claude")
	mine.Expires = time.Now().Add(time.Minute).Unix()
	theirs := mine
	theirs.Audience = "other.example.com"
	sign := func(c identity.Claims) string { return identity.Sign(kid, projects.key, c) }
	check := func(what, got, want string) {
		t.Helper()
		if !strings.Contains(got, want) {
			t.Errorf("%s: %s, want %s", what, got, want)
		}
	}
	who := link.Call{Slug: "crm", Tool: "who"}
	check("not linked yet", call("/call", who), "No app named crm is linked")
	if err := run(token, "connect", "crm", front.URL+"/"); err != nil {
		t.Fatal(err)
	}
	check("nobody present", call("/call", who), `\"app\":\"projects\",\"roles\":[\"Sales\"]`)
	who.For = sign(mine)
	check("the person's agent", call("/call", who), `\"agent\":\"Claude\",\"owner\":true,\"via\":\"projects\",\"word\":\"\"`)
	card := req("GET", "/_llocal/cards?address="+front.URL+"/deals/7", here)
	check("a card, signed out", projects.do(card).Body.String(), "signed out")
	check("a card", projects.do(withCookie(card, signIn(t, projects, here))).Body.String(), `"title":"cards for projects"`)
	asked := mine
	asked.Word = "bell"
	who.For = sign(asked)
	check("the identity a word came with", call("/call", who), "is over, or was another app's")
	who.For = sign(theirs)
	check("another app's identity", call("/call", who), "another app's")
	who.For, crm.rec.LinkedRoles = "", recipe.LinkRoles{"projects": {}, "*": {"Sales"}}
	check("nobody, no link_roles", call("/call", who), "names no link_roles for projects")
	check("mail with no sender", call("/mail", link.Mail{Person: mine.Subject}), "There is no sender")
	check("mail to someone else", call("/mail", link.Mail{Person: "u_2"}), "isn't one of the app's")
	run("wrong", "connect", "crm", front.URL)
	check("a wrong token", call("/call", who), "take a token")
	run("", "forget", "crm")
	check("forgotten", call("/call", who), "No app named crm is linked")
	if w := projects.do(req("GET", "/_llocal/apps", elsewhere)); w.Code != http.StatusUnauthorized {
		t.Errorf("the apps, signed out: %d", w.Code)
	}
}

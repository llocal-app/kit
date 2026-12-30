package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"llocal.app/kit"
	"llocal.app/kit/cmd/internal/siblings"
	"llocal.app/kit/link"
)

// An app of the company's own calls the one tool another opens to such apps once somebody there
// let it in, and is called back where its llocal.json says, neither with anybody present.
func TestAnAppOfTheCompanysOwn(t *testing.T) {
	var ln [2]net.Listener
	for i := range ln {
		ln[i], _ = net.Listen("tcp", "127.0.0.1:0")
	}
	chat := startLinked(t, ln[0], "chat", `, "own_apps": "who"`, testPeople, siblings.Sibling{})
	stock := startLinked(t, ln[1], "stock", `, "called_back": "/hooks/chat"`, testPeople, siblings.Sibling{})
	ctx, chats, stocks := context.Background(), "http://"+chat.addr, "http://"+stock.addr
	stock.Post("/hooks/chat", func(w http.ResponseWriter, r *http.Request) {
		m := kit.CurrentMachine(r)
		if m == nil {
			http.Error(w, "Only the chat calls this.", http.StatusForbidden)
			return
		}
		said, _ := io.ReadAll(r.Body)
		fmt.Fprint(w, m.App, " at ", m.Address, " says ", string(said), " ", r.Header.Get("X-Try"))
	})
	chat.Get("/let", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, chat.LetIn(r.Context(), r, "stock", true))
	})
	calls := func(to string) string {
		said, err := stock.CallAt(ctx, to, map[string]any{})
		return fmt.Sprint(said.Text, err)
	}
	back := func(app, path string) string {
		said, err := chat.CallBack(ctx, link.Back{App: app, Path: path, Type: "text/plain", Headers: map[string]string{"X-Try": "2"}, Body: "hello"})
		return fmt.Sprint(said.Status, said.Body, err)
	}
	asked := func() string { all, err := chat.OwnApps(ctx); return fmt.Sprint(all, err) }

	for _, x := range []struct {
		what string
		does func() string
		want string
	}{
		{"nobody asked", asked, "[]"},
		{"an app that asks", func() string { return calls(chats) }, "chat hasn't let stock in"},
		{"it is on the list", asked, "[{stock stock " + stocks + " asked}]"},
		{"called back before", func() string { return back("stock", "/hooks/chat") }, "hasn't let in any such app"},
		{"let in with nobody there", func() string {
			r, _ := http.NewRequest("GET", "/", nil)
			return fmt.Sprint(chat.LetIn(ctx, r, "stock", true))
		}, "takes a person"},
		{"let in by a person", func() string { return chat.get(t, "/let", "0") }, "<nil>"},
		{"let in", func() string { return calls(chats) }, `{"machine":{"app":"","roles":null,"id":"stock","address":"` + stocks + `"},"person":false}`},
		{"called back", func() string { return back("stock", "/hooks/chat") }, "200chat at " + chats + " says hello 2"},
		{"called back elsewhere", func() string { return back("stock", "/api/tell") }, "403it is called back only where"},
		{"a person at that path", func() string {
			res, err := http.Post(stocks+"/hooks/chat", "text/plain", strings.NewReader("hello"))
			return fmt.Sprint(res.StatusCode, err)
		}, "403"},
		{"an app that opens nothing", func() string { return calls(stocks) }, "names no own_apps"},
		{"one beyond this computer", func() string { return calls("https://chat.acme.llocal.app") }, "On this computer"},
		{"sent away", func() string { return fmt.Sprint(chat.LetIn(ctx, nil, "stock", false), calls(chats)) }, "hasn't let stock in"},
		{"and called back no more", func() string { return back("stock", "/hooks/chat") }, "hasn't let in any such app"},
	} {
		if got := x.does(); !strings.Contains(got, x.want) {
			t.Errorf("%s: %s, want %s", x.what, got, x.want)
		}
	}
}

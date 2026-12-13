package main

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The notes starter, run by llocal-serve as a person would run it: the kit takes who it says
// the person is, their roles and their agent's calls.
func TestTheStarter(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the starter")
	}
	kit, _ := filepath.Abs("../..")
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "llocal-serve")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	app := filepath.Join(tmp, "notes")
	if err := os.CopyFS(app, os.DirFS(filepath.Join(kit, "starter"))); err != nil {
		t.Fatal(err)
	}
	mod, _ := os.ReadFile(filepath.Join(kit, "go.mod"))
	sum, _ := os.ReadFile(filepath.Join(kit, "go.sum"))
	head, requires, _ := strings.Cut(string(mod), "\nrequire")
	os.WriteFile(filepath.Join(app, "go.mod"), []byte(strings.Replace(head, "llocal.app/kit", "notes", 1)+"\nrequire llocal.app/kit v0.0.0\n\nreplace llocal.app/kit => "+kit+"\n\nrequire"+requires), 0o644)
	os.WriteFile(filepath.Join(app, "go.sum"), sum, 0o644)
	os.WriteFile(filepath.Join(app, "llocal.json"), []byte(`{"shape": "standard", "base": "go", "build": "go build -o server .", "start": "./server", "port": 8080, "static": "web",
	  "roles": [{"name": "Sales", "title": "Sales rep", "default": true}, {"name": "Manager", "title": "Manager"}]}`), 0o644)
	dir := filepath.Join(tmp, "serve")
	serve := func(stdin string, args ...string) string {
		cmd := exec.Command(bin, append([]string{"-dir", dir}, args...)...)
		cmd.Dir, cmd.Stdin = app, strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("llocal-serve %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	token := strings.Fields(serve("", "token", "ci"))[0]

	cmd := exec.Command(bin, "-dir", dir, "-addr", "127.0.0.1:0")
	cmd.Dir = app
	logs, _ := cmd.StderrPipe()
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var said strings.Builder
	var mu sync.Mutex
	t.Cleanup(func() {
		cmd.Process.Kill()
		mu.Lock()
		defer mu.Unlock()
		if t.Failed() {
			t.Log(said.String())
		}
	})
	at := make(chan string, 2)
	go func() {
		lines := bufio.NewScanner(logs)
		for lines.Scan() {
			if m := regexp.MustCompile(`http://(localhost:\d+)(/_llocal/login\?link=\S+)`).FindStringSubmatch(lines.Text()); m != nil {
				at <- m[1]
				at <- m[2]
			}
			mu.Lock()
			said.WriteString(lines.Text() + "\n")
			mu.Unlock()
		}
	}()
	var host, link string
	select {
	case host = <-at:
		link = <-at
	case <-time.After(2 * time.Minute):
		t.Fatal("llocal-serve didn't start")
	}
	jar := map[string]string{}
	do := func(method, path, body string, headers ...string) (int, string) {
		r, _ := http.NewRequest(method, "http://127.0.0.1:"+strings.Split(host, ":")[1]+path, strings.NewReader(body))
		r.Host = host
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		for k, v := range jar {
			r.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		resp, err := (&http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		for _, ck := range resp.Cookies() {
			jar[ck.Name] = ck.Value
		}
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, _ := do("GET", "/api/notes", ""); code != http.StatusUnauthorized {
		t.Errorf("with no password and no session, this machine got %d", code)
	}
	if code, _ := do("GET", link, ""); code != http.StatusSeeOther {
		t.Fatalf("the printed link: %d", code)
	}
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if code, _ := do("GET", "/api/notes", ""); code == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the app never answered")
		}
	}
	if code, body := do("POST", "/api/notes", `{"body": "from the browser"}`); code != http.StatusCreated || !strings.Contains(body, `"by":"Owner"`) {
		t.Errorf("a note: %d %s", code, body)
	}
	if _, body := do("GET", "/_llocal/me", ""); !strings.Contains(body, `"roles":["Sales","Manager"]`) || !strings.Contains(body, `"owner":true`) {
		t.Errorf("/_llocal/me: %s", body)
	}
	mcp := func(token, body string) (int, string) {
		return do("POST", "/_mcp", body, "Authorization", "Bearer "+token, "Content-Type", "application/json", "Accept", "application/json, text/event-stream")
	}
	if code, body := mcp(token, `{"jsonrpc": "2.0", "id": 1, "method": "tools/list"}`); code != http.StatusOK || !strings.Contains(body, "add_note") {
		t.Errorf("tools/list: %d %s", code, body)
	}
	if code, body := mcp(token, `{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": {"name": "add_note", "arguments": {"body": "from an agent"}}}`); code != http.StatusOK || strings.Contains(body, `"isError":true`) {
		t.Errorf("tools/call: %d %s", code, body)
	}
	if code, _ := mcp("nope", `{"jsonrpc": "2.0", "id": 3, "method": "tools/list"}`); code != http.StatusUnauthorized {
		t.Errorf("tools/list without the token: %d", code)
	}
	if _, body := do("GET", "/api/notes", ""); !strings.Contains(body, "from an agent") {
		t.Errorf("the agent's note isn't there: %s", body)
	}

	serve("a password long enough\n", "passwd")
	clear(jar)
	if code, _ := do("GET", "/api/notes", ""); code != http.StatusUnauthorized {
		t.Errorf("with a password set, signed out: %d", code)
	}
	if code, _ := do("POST", "/_llocal/login", url.Values{"password": {"a password long enough"}}.Encode(), "Content-Type", "application/x-www-form-urlencoded"); code != http.StatusSeeOther {
		t.Errorf("signing in: %d", code)
	}
	if code, body := do("GET", "/api/notes", ""); code != http.StatusOK {
		t.Errorf("signed in: %d %s", code, body)
	}
	var notes []struct{ By string }
	_, body := do("GET", "/api/notes", "")
	json.Unmarshal([]byte(body), &notes)
	if len(notes) != 2 {
		t.Errorf("notes: %s", body)
	}

	cmd.Process.Signal(syscall.SIGTERM)
	if err := cmd.Wait(); err != nil {
		t.Errorf("stopping: %v", err)
	}
}

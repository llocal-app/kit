package run

import (
	"crypto/ed25519"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"llocal.app/kit/identity"
	"llocal.app/kit/recipe"
)

// The app gets a free port of its own, whatever llocal.json says, and when it exits, so does
// whatever started it, loudly.
func TestStart(t *testing.T) {
	if os.Getenv("RUN_START") != "" {
		Start([]string{`echo "$PORT $HOST $EXTRA ${LLOCAL_SERVE_DIR:-unset}"`, "sleep 0.2", "exit 3"}, "EXTRA=given")
		time.Sleep(10 * time.Second)
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestStart$")
	cmd.Env = append(os.Environ(), "RUN_START=1", "LLOCAL_SERVE_DIR=/secret/config")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "the app stopped") {
		t.Fatalf("the app exited and this didn't stop loudly: %v\n%s", err, out)
	}
	f := strings.Fields(string(out))
	if len(f) < 4 || f[0] == "8080" || f[0] == "0" || f[1] != "127.0.0.1" || f[2] != "given" || f[3] != "unset" {
		t.Errorf("the app got %q", out)
	}
}

// An app that answers beyond loopback is found, so nothing serves it.
func TestBeyond(t *testing.T) {
	inside, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer inside.Close()
	if at := Beyond(inside.Addr().String()); at != "" {
		t.Errorf("an app on loopback answers at %s", at)
	}
	everywhere, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer everywhere.Close()
	_, port, _ := net.SplitHostPort(everywhere.Addr().String())
	if Beyond("127.0.0.1:"+port) == "" {
		t.Error("an app on every address wasn't found")
	}
}

// An app that starts answering beyond loopback after it is up is found the next time round,
// and everything stops.
func TestReadyKeepsChecking(t *testing.T) {
	switch {
	case os.Getenv("RUN_APP") != "":
		port := os.Getenv("PORT")
		go http.ListenAndServe("127.0.0.1:"+port, http.NotFoundHandler())
		time.Sleep(500 * time.Millisecond)
		http.ListenAndServe(os.Getenv("LAN")+":"+port, http.NotFoundHandler())
		return
	case os.Getenv("RUN_READY") != "":
		every = 200 * time.Millisecond
		rec, _ := recipe.Parse([]byte(`{"shape": "kept", "base": "python", "start": "x", "port": 8080}`))
		a := Start([]string{`exec "$TEST_BIN" -test.run='^TestReadyKeepsChecking$'`}, "RUN_APP=1")
		a.Ready(rec)
		time.Sleep(3 * time.Second)
		syscall.Kill(-a.pid, syscall.SIGKILL)
		os.Exit(0)
	}
	lan := ""
	all, _ := net.InterfaceAddrs()
	for _, ia := range all {
		if n, ok := ia.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
			lan = n.IP.String()
			break
		}
	}
	if lan == "" {
		t.Skip("this machine has no address but loopback")
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestReadyKeepsChecking$")
	cmd.Env = append(os.Environ(), "RUN_READY=1", "TEST_BIN="+os.Args[0], "LAN="+lan)
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "beyond this machine") {
		t.Errorf("an app that opened beyond loopback later kept being served: %v\n%s", err, out)
	}
}

func TestStrip(t *testing.T) {
	h := http.Header{}
	for _, name := range []string{"X_LLocal_Owner", "X-LLocal-User-Id", "x-llocal-roles", "X_Real_IP", "Forwarded", "X-Real-Ip", "True-Client-Ip", "Cf-Connecting-Ip", "X-Client-Ip", "X-Forwarded-For", "Accept"} {
		h[name] = []string{"forged"}
	}
	Strip(h)
	if len(h) != 1 || h.Get("Accept") == "" {
		t.Errorf("left %v", h)
	}
}

func TestTell(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	people := []Person{{Claims: identity.Claims{Subject: "u_1", Name: "Dana", Owner: true, Roles: []string{"Sales"}, Groups: []string{"Ops"}}, Title: "Buyer"},
		{Claims: identity.Claims{Subject: "u_2", Name: "Sam", Guest: true}}}
	told := make(chan []byte, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := identity.VerifyPeople(identity.Keys{"k": pub}, r.Header.Get(identity.PeopleHeader), "notes.example.com", body, time.Now()); err != nil || r.URL.Path != identity.PeoplePath {
			t.Error(r.URL.Path, err)
		}
		told <- body
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	if err := Tell(srv.URL, "notes.example.com", "k", key, people); err != nil {
		t.Fatal(err)
	}
	var in struct {
		People []struct {
			ID, Title string
			Groups    []string
			Outside   bool
		}
		Groups []struct{ ID, Name string }
	}
	json.Unmarshal(<-told, &in)
	if len(in.People) != 2 || in.People[0].ID != "u_1" || !slices.Equal(in.People[0].Groups, []string{"g_Ops"}) || len(in.Groups) != 1 || in.Groups[0].Name != "Ops" ||
		in.People[0].Title != "Buyer" || in.People[0].Outside || !in.People[1].Outside {
		t.Errorf("told %+v", in)
	}
}

// What goes on to the app ends at its length: Go's transport reads once more past the end, which fails if
// the app's answer has begun by then, and cuts the answer off.
func TestARequestEndsAtItsLength(t *testing.T) {
	in := httptest.NewRequest("POST", "/api/notes", &sent{Reader: strings.NewReader("a note")})
	in.ContentLength = 6
	out := in.Clone(in.Context())
	Whole(&httputil.ProxyRequest{In: in, Out: out})
	b := make([]byte, 6)
	if _, err := io.ReadFull(out.Body, b); err != nil || string(b) != "a note" {
		t.Fatal(string(b), err)
	}
	in.Body.Close()
	if _, err := out.Body.Read(make([]byte, 1)); err != io.EOF {
		t.Error("the read past the end says", err)
	}
}

// sent is a body as Go's server gives it: once closed, a read fails.
type sent struct {
	io.Reader
	closed bool
}

func (s *sent) Read(b []byte) (int, error) {
	if s.closed {
		return 0, http.ErrBodyReadAfterClose
	}
	return s.Reader.Read(b)
}

func (s *sent) Close() error { s.closed = true; return nil }

func TestScript(t *testing.T) {
	sh := func(steps ...string) (string, error) {
		cmd := exec.Command("/bin/sh", "-c", Script(steps...))
		cmd.Dir = t.TempDir()
		out, err := cmd.Output()
		return string(out), err
	}
	if out, err := sh("mkdir web && cd web", "", "cd web && echo built"); err != nil || out != "built\n" {
		t.Errorf("a step after one that went elsewhere: %q, %v", out, err)
	}
	if out, err := sh("false", "echo on"); err == nil || out != "" {
		t.Errorf("after a step that failed: %q, %v", out, err)
	}
}

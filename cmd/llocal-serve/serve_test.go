package main

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"llocal.app/kit/identity"
	"llocal.app/kit/recipe"
)

const notes = `{"shape": "standard", "base": "go", "start": "./server", "port": 8080,
  "public_paths": ["/help"], "keyed_paths": [{"path": "/help/in", "key": "path"}], "machine_paths": ["/hooks/*"], "schedules": [{"path": "/api/nightly", "cron": "0 3 * * *"}],
  "roles": [{"name": "Sales", "title": "Sales rep", "default": true}, {"name": "Manager", "title": "Manager"}]}`

// seen is what the app was sent.
type seen struct {
	Path, Host, Cookie, Auth, Forged, XFF, Proto, ClientIP string
	Underscored                                            []string
	Claims                                                 *identity.Claims
	Bad                                                    string
}

// ended is what the last testServer's app was told of sessions that ended.
var ended chan string

// testServer is llocal-serve in front of an app that answers with what it was sent, its
// config as edit leaves it, at https://notes.example.com.
func testServer(t *testing.T, edit func(*config)) *server {
	t.Helper()
	file := filepath.Join(t.TempDir(), "llocal-serve.json")
	c, err := readConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	c.URL = "https://notes.example.com"
	if edit != nil {
		edit(c)
	}
	if err := c.write(file); err != nil {
		t.Fatal(err)
	}
	key, _ := c.key()
	keys := identity.Keys{kid: key.Public().(ed25519.PublicKey)}
	told := make(chan string, 16)
	ended = told
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.URL.Path == identity.EndedPath {
			told <- string(body)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		s := seen{Path: r.URL.Path, Host: r.Host, Cookie: r.Header.Get("Cookie"), Auth: r.Header.Get("Authorization"), Forged: r.Header.Get("X-Llocal-User-Email") + r.Header.Get("X-Llocal-Key"),
			XFF: r.Header.Get("X-Forwarded-For"), Proto: r.Header.Get("X-Forwarded-Proto"), ClientIP: r.Header.Get("True-Client-Ip") + r.Header.Get("Cf-Connecting-Ip")}
		for name := range r.Header {
			if strings.Contains(name, "_") {
				s.Underscored = append(s.Underscored, name)
			}
		}
		if tok := r.Header.Get(identity.Header); tok != "" {
			c, err := identity.Verify(keys, tok, "notes.example.com", time.Now())
			if err != nil {
				s.Bad = err.Error()
			}
			s.Claims = &c
		}
		if r.URL.Path == "/help/in/k1" {
			w.Header().Set(keyHeader, "good")
		}
		json.NewEncoder(w).Encode(s)
	}))
	t.Cleanup(app.Close)
	rec, err := recipe.Parse([]byte(notes))
	if err != nil {
		t.Fatal(err)
	}
	c, err = readConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := c.url()
	to, _ := url.Parse(app.URL)
	s := newServer(file, c, rec, u, to, true)
	s.ready.Store(true)
	return s
}

// req is a request from addr, a browser's from the app's own page unless headers say else.
func req(method, target, addr string, headers ...string) *http.Request {
	var body *strings.Reader
	if method == http.MethodPost && strings.Contains(target, "/_llocal/login") {
		u, _ := url.Parse(target)
		body = strings.NewReader(u.RawQuery)
		target = u.Path
	} else {
		body = strings.NewReader("")
	}
	r := httptest.NewRequest(method, target, body)
	r.Host, r.RemoteAddr = "notes.example.com", addr
	if method == http.MethodPost {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	for i := 0; i < len(headers); i += 2 {
		if headers[i+1] == "" {
			r.Header.Del(headers[i])
		} else {
			r.Header.Set(headers[i], headers[i+1])
		}
	}
	return r
}

func (s *server) do(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func sent(t *testing.T, w *httptest.ResponseRecorder) seen {
	t.Helper()
	var s seen
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil || w.Code != http.StatusOK {
		t.Fatalf("the app wasn't reached: %d %s", w.Code, w.Body)
	}
	if s.Bad != "" {
		t.Fatalf("the app refused the identity: %s", s.Bad)
	}
	return s
}

const (
	here      = "127.0.0.1:50000"
	elsewhere = "203.0.113.7:50000"
	proxy     = "10.0.0.2:50000"
	password  = "correct horse battery"
)

func withPassword(c *config) { c.Password = passwordHash(password) }

// signIn signs in from addr and returns the session's cookie.
func signIn(t *testing.T, s *server, addr string, headers ...string) *http.Cookie {
	t.Helper()
	return cookies(t, s.do(req(http.MethodPost, "/_llocal/login?"+url.Values{"password": {password}, "next": {"/notes"}}.Encode(), addr, headers...)))[0]
}

// cookies are a sign-in's session cookie, then its device cookie if it set one.
func cookies(t *testing.T, w *httptest.ResponseRecorder) []*http.Cookie {
	t.Helper()
	cks := w.Result().Cookies()
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/notes" || len(cks) == 0 || strings.HasSuffix(cks[0].Name, "_device") {
		t.Fatalf("sign-in: %d %v %s", w.Code, cks, w.Body)
	}
	return cks
}

func withCookie(r *http.Request, ck *http.Cookie) *http.Request {
	r.AddCookie(&http.Cookie{Name: ck.Name, Value: ck.Value})
	return r
}

// TestMain makes passwords quick to check: TestTheConfig checks the count a password is kept with.
func TestMain(m *testing.M) {
	iterations = 1000
	os.Exit(m.Run())
}

func TestTheConfig(t *testing.T) {
	file := filepath.Join(t.TempDir(), "dir", "llocal-serve.json")
	c, err := readConfig(file)
	if err != nil || c.write(file) != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o600 {
		t.Errorf("the config is %v", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(file)); fi.Mode().Perm() != 0o700 {
		t.Errorf("its folder is %v", fi.Mode().Perm())
	}
	os.Chmod(file, 0o640)
	if _, err := readConfig(file); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Errorf("a config others can read: %v", err)
	}
	os.Chmod(file, 0o600)
	c.Proxy = "127.0.0.1"
	if err := c.validate(file); err == nil {
		t.Error("a proxy with no password: anyone it lets in would be the person")
	}
	iterations = 600_000
	h := passwordHash(password)
	iterations = 1000
	if !strings.HasPrefix(h, "pbkdf2-sha256$600000$") || !passwordIs(h, password) || passwordIs(h, password+" ") || passwordIs(h, "") {
		t.Errorf("the password's hash %q doesn't hold it", h)
	}
	if passwordHash(password) == h {
		t.Error("two hashes of one password are the same: no salt")
	}
	shown, sec := newSecret("ci")
	if _, ok := match([]secret{{"x", strings.Repeat("0", 64)}, sec}, shown); !ok || strings.Contains(sec.Hash, shown) {
		t.Error("a key doesn't match what was shown")
	}
	if _, ok := match([]secret{sec}, shown[1:]); ok {
		t.Error("another key matches")
	}
	if _, ok := match([]secret{sec}, ""); ok {
		t.Error("no key matches")
	}
}

// With no password, being on this machine is not enough: a browser signs in through a
// one-time link llocal-serve prints, once, before it lapses.
func TestNoPassword(t *testing.T) {
	s := testServer(t, nil)
	if w := s.do(req(http.MethodPost, "/api/x", here, "Sec-Fetch-Site", "")); w.Code != http.StatusUnauthorized {
		t.Errorf("a request from this machine with no session (a tunnel, another user): %d", w.Code)
	}
	if w := s.do(req(http.MethodGet, "/_llocal/login", here)); w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "llocal-serve link") {
		t.Errorf("the sign-in page with no password: %d %s", w.Code, w.Body)
	}
	link := func(now time.Time) string {
		s.mu.Lock()
		c := *s.c
		s.mu.Unlock()
		shown := c.newLink(now)
		c.write(s.file)
		time.Sleep(10 * time.Millisecond)
		return "/_llocal/login?" + url.Values{"link": {shown}, "next": {"/notes"}}.Encode()
	}
	open := link(time.Now())
	ck := cookies(t, s.do(req(http.MethodGet, open, here)))[0]
	got := sent(t, s.do(withCookie(req(http.MethodGet, "/api/notes", here, "X-LLocal-User-Email", "boss@example.com"), ck)))
	if c := got.Claims; c == nil || !c.Owner || !slices.Equal(c.Roles, []string{"Sales", "Manager"}) || c.Agent != "" || c.Subject != s.c.ID || got.Forged != "" {
		t.Errorf("the person is %+v, forged %q", c, got.Forged)
	}
	if w := s.do(req(http.MethodGet, open, here)); w.Code != http.StatusForbidden {
		t.Errorf("a link used twice: %d", w.Code)
	}
	if w := s.do(req(http.MethodGet, link(time.Now().Add(-linkLife-time.Second)), here)); w.Code != http.StatusForbidden {
		t.Errorf("a lapsed link: %d", w.Code)
	}
	if w := s.do(req(http.MethodGet, "/_llocal/login?link=", here)); w.Code != http.StatusForbidden {
		t.Errorf("no link: %d", w.Code)
	}
	if w := s.do(req(http.MethodGet, link(time.Now()), elsewhere)); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "HTTPS") {
		t.Errorf("a link over plain HTTP from elsewhere: %d", w.Code)
	}
	r := req(http.MethodGet, "/api/notes", here)
	r.Host = "evil.example"
	if w := s.do(r); w.Code != http.StatusMisdirectedRequest {
		t.Errorf("another host name (a rebinding attack): %d", w.Code)
	}
}

func TestSigningIn(t *testing.T) {
	s := testServer(t, withPassword)
	w := s.do(req(http.MethodGet, "/notes?x=1", here, "Sec-Fetch-Mode", "navigate"))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "/_llocal/login?next=%2Fnotes%3Fx%3D1" {
		t.Fatalf("signed out: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := s.do(req(http.MethodGet, "/api/notes", here)); w.Code != http.StatusUnauthorized {
		t.Errorf("an API call signed out: %d", w.Code)
	}
	if w := s.do(req(http.MethodGet, "/_llocal/login", here)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `type="password"`) {
		t.Errorf("the sign-in page: %d", w.Code)
	}
	w = s.do(req(http.MethodPost, "/_llocal/login?password=nope", here))
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "Wrong password") || len(w.Result().Cookies()) != 0 {
		t.Errorf("a wrong password: %d", w.Code)
	}
	ck := signIn(t, s, here)
	if ck.Name != s.sessionName || ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode {
		t.Errorf("on this machine over HTTP, the cookie is %+v", ck)
	}
	got := sent(t, s.do(withCookie(req(http.MethodGet, "/api/notes", here), ck)))
	if !got.Claims.Owner || !slices.Equal(got.Claims.Roles, []string{"Sales", "Manager"}) || strings.Contains(got.Cookie, ck.Value) {
		t.Errorf("signed in, the app was sent %+v", got)
	}
	w = s.do(withCookie(req(http.MethodGet, "/_llocal/me", here), ck))
	var me map[string]any
	json.Unmarshal(w.Body.Bytes(), &me)
	if w.Code != http.StatusOK || me["owner"] != true || fmt.Sprint(me["roles"]) != "[Sales Manager]" {
		t.Errorf("/_llocal/me: %d %v", w.Code, me)
	}
	if w := s.do(req(http.MethodGet, "/_llocal/me", here)); w.Code != http.StatusUnauthorized {
		t.Errorf("/_llocal/me signed out: %d", w.Code)
	}
	for _, next := range []string{"//evil.example", "/\t/evil.example", `/\evil.example`, "https://evil.example", "/_llocal/logout"} {
		if got := nextPath(next); got != "/" {
			t.Errorf("next %q goes to %q", next, got)
		}
	}
	for _, r := range []*http.Request{req(http.MethodGet, "/_llocal/logout", here), req(http.MethodPost, "/_llocal/logout", here, "Sec-Fetch-Site", "cross-site")} {
		if s.do(withCookie(r, ck)); !s.session(withCookie(req(http.MethodGet, "/", here), ck), client{}) {
			t.Errorf("%s %s signed the person out", r.Method, r.Header.Get("Sec-Fetch-Site"))
		}
	}
	name := sent(t, s.do(withCookie(req(http.MethodGet, "/api/notes", here), ck))).Claims.Session
	s.do(withCookie(req(http.MethodPost, "/_llocal/logout", here), ck))
	if told := <-ended; name == "" || told != `{"sessions":["`+name+`"]}` {
		t.Errorf("session %q signed out, and the app was told %s", name, told)
	}
	if w := s.do(withCookie(req(http.MethodGet, "/api/notes", here), ck)); w.Code != http.StatusUnauthorized {
		t.Errorf("after signing out: %d", w.Code)
	}
}

func TestSessionsEnd(t *testing.T) {
	s := testServer(t, withPassword)
	ck := signIn(t, s, here)
	in := func() bool { return s.session(withCookie(req(http.MethodGet, "/", here), ck), client{}) }
	s.sessions[0].used = time.Now().Add(-idle - time.Minute)
	if in() {
		t.Error("an idle session still works")
	}
	ck = signIn(t, s, here)
	s.sessions[0].made = time.Now().Add(-lifetime - time.Minute)
	if in() {
		t.Error("a session past its lifetime still works")
	}
	ck = signIn(t, s, here)
	time.Sleep(10 * time.Millisecond)
	s.mu.Lock()
	c := *s.c
	s.mu.Unlock()
	c.Password = passwordHash("another good password")
	c.write(s.file)
	s.config()
	if in() {
		t.Error("a new password left the session working")
	}
}

// From another machine, the password goes only over HTTPS, as the named proxy says, unless
// plain HTTP is allowed. Only the proxy is believed.
func TestHTTPS(t *testing.T) {
	s := testServer(t, withPassword)
	if w := s.do(req(http.MethodPost, "/_llocal/login?password="+url.QueryEscape(password), elsewhere)); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "HTTPS") {
		t.Errorf("plain HTTP from elsewhere: %d", w.Code)
	}
	if w := s.do(req(http.MethodPost, "/_llocal/login?password="+url.QueryEscape(password), elsewhere, "X-Forwarded-Proto", "https", "X-Forwarded-For", "127.0.0.1")); w.Code != http.StatusForbidden {
		t.Errorf("a forwarded HTTPS from someone not the proxy was believed: %d", w.Code)
	}
	s = testServer(t, func(c *config) { withPassword(c); c.Proxy = "10.0.0.0/24" })
	ck := signIn(t, s, proxy, "X-Forwarded-Proto", "https", "X-Forwarded-For", "198.51.100.1, 203.0.113.9")
	if ck.Name != "__Host-"+s.sessionName || !ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteLaxMode {
		t.Errorf("over HTTPS, the cookie is %+v", ck)
	}
	got := sent(t, s.do(withCookie(req(http.MethodGet, "/api/notes", proxy, "X-Forwarded-Proto", "https", "X-Forwarded-For", "203.0.113.9"), ck)))
	if got.XFF != "203.0.113.9" || got.Proto != "https" || got.Host != "notes.example.com" {
		t.Errorf("the app was told it came from %q over %q to %q", got.XFF, got.Proto, got.Host)
	}
	if w := s.do(withCookie(req(http.MethodGet, "/api/notes", proxy, "X-Forwarded-Proto", "http", "X-Forwarded-For", "203.0.113.9"), ck)); w.Code != http.StatusUnauthorized {
		t.Errorf("the HTTPS cookie worked over plain HTTP: %d", w.Code)
	}
	plain := &http.Cookie{Name: s.sessionName, Value: ck.Value}
	if w := s.do(withCookie(req(http.MethodGet, "/api/notes", proxy, "X-Forwarded-Proto", "http", "X-Forwarded-For", "203.0.113.9"), plain)); w.Code != http.StatusUnauthorized {
		t.Errorf("a session made over HTTPS worked over plain HTTP: %d", w.Code)
	}
	s = testServer(t, func(c *config) { withPassword(c); c.PlainHTTP = true })
	if ck := signIn(t, s, elsewhere); ck.Name != s.sessionName || ck.Secure {
		t.Errorf("with plain_http, the cookie is %+v", ck)
	}
}

func TestPasswordTries(t *testing.T) {
	s := testServer(t, func(c *config) { withPassword(c); c.PlainHTTP = true })
	wrong := func(addr string) int {
		return s.do(req(http.MethodPost, "/_llocal/login?password=wrong", addr)).Code
	}
	for i := range freeEach {
		if code := wrong(elsewhere); code != http.StatusUnauthorized {
			t.Fatalf("try %d: %d", i, code)
		}
	}
	w := s.do(req(http.MethodPost, "/_llocal/login?password="+url.QueryEscape(password), elsewhere))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" || !strings.Contains(w.Body.String(), "Too many tries") {
		t.Fatalf("after %d wrong, the right one: %d", freeEach, w.Code)
	}
	at := "address " + client{ip: netip.MustParseAddr("203.0.113.7")}.limitKey().String()
	s.tries.by[at].last = time.Now().Add(-time.Hour)
	if code := wrong(elsewhere); code != http.StatusUnauthorized {
		t.Fatalf("after the wait: %d", code)
	}
	if w := s.tries.wait(at, false, time.Now()); w < 1900*time.Millisecond || w > 2*time.Second {
		t.Errorf("the next wait is %v, want twice the last", w)
	}
	s.tries.by[at].last = time.Now().Add(-time.Hour)
	known := cookies(t, s.do(req(http.MethodPost, "/_llocal/login?"+url.Values{"password": {password}, "next": {"/notes"}}.Encode(), elsewhere)))
	if s.tries.by[at] != nil || len(known) != 2 || known[1].Name != s.deviceName {
		t.Fatal("signing in left the wrong tries counted, or gave no device cookie")
	}
	// Many addresses, one try each, wait as one does.
	for i := range freeAll {
		wrong(fmt.Sprintf("198.51.100.%d:1", i+1))
	}
	if code := wrong("192.0.2.1:1"); code != http.StatusTooManyRequests {
		t.Errorf("a new address after %d wrong from many: %d", freeAll, code)
	}
	signIn(t, s, here)
	// A browser that signed in before is never held up by strangers' tries.
	if w := s.do(withCookie(req(http.MethodPost, "/_llocal/login?"+url.Values{"password": {password}, "next": {"/notes"}}.Encode(), "192.0.2.9:1"), known[1])); w.Code != http.StatusSeeOther {
		t.Errorf("a known browser, while strangers are held: %d", w.Code)
	}
	forged := &http.Cookie{Name: s.deviceName, Value: "x." + s.deviceMAC("y")}
	if w := s.do(withCookie(req(http.MethodPost, "/_llocal/login?password=wrong", "192.0.2.9:1"), forged)); w.Code != http.StatusTooManyRequests {
		t.Errorf("a device cookie llocal-serve didn't sign: %d", w.Code)
	}
	// An IPv6 address counts with the rest of its /64.
	a := client{ip: netip.MustParseAddr("2001:db8::1")}.limitKey()
	b := client{ip: netip.MustParseAddr("2001:db8::ffff:2")}.limitKey()
	if a != b {
		t.Errorf("%v and %v are counted apart", a, b)
	}
}

func TestOtherSites(t *testing.T) {
	s := testServer(t, withPassword)
	ck := signIn(t, s, here)
	if w := s.do(withCookie(req(http.MethodPost, "/api/notes", here, "Sec-Fetch-Site", "cross-site"), ck)); w.Code != http.StatusForbidden {
		t.Errorf("a post another site started: %d", w.Code)
	}
	if w := s.do(withCookie(req(http.MethodPost, "/api/notes", here, "Sec-Fetch-Site", "same-site"), ck)); w.Code != http.StatusForbidden {
		t.Errorf("a post a sibling site started: %d", w.Code)
	}
	if w := s.do(withCookie(req(http.MethodPost, "/api/notes", here, "Sec-Fetch-Site", "", "Origin", "https://evil.example"), ck)); w.Code != http.StatusForbidden {
		t.Errorf("a post from another origin, without Sec-Fetch-Site: %d", w.Code)
	}
	if w := s.do(withCookie(req(http.MethodGet, "/api/notes", here, "Sec-Fetch-Site", "cross-site"), ck)); w.Code != http.StatusUnauthorized {
		t.Errorf("a read another site started was the person's: %d", w.Code)
	}
	if got := sent(t, s.do(withCookie(req(http.MethodGet, "/notes", here, "Sec-Fetch-Site", "cross-site", "Sec-Fetch-Mode", "navigate", "Sec-Fetch-Dest", "document"), ck))); got.Claims == nil {
		t.Error("a link from another site didn't open the app as the person")
	}
	if got := sent(t, s.do(withCookie(req(http.MethodPost, "/api/notes", here, "Sec-Fetch-Site", "", "Origin", "https://notes.example.com"), ck))); got.Claims == nil {
		t.Error("the app's own post wasn't the person's")
	}
	if got := sent(t, s.do(withCookie(req(http.MethodPost, "/help/form", here, "Sec-Fetch-Site", "cross-site"), ck))); got.Claims != nil {
		t.Error("another site's post to an open page went as the person")
	}
	if w := s.do(req(http.MethodPost, "/_llocal/login?password="+url.QueryEscape(password), here, "Sec-Fetch-Site", "cross-site")); w.Code != http.StatusForbidden {
		t.Errorf("a sign-in another site started: %d", w.Code)
	}
	w := s.do(req(http.MethodGet, "/_llocal/login", here))
	if csp := w.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("the sign-in page can be framed: %q", csp)
	}
}

func TestOpenAndMachinePaths(t *testing.T) {
	var key string
	s := testServer(t, func(c *config) {
		withPassword(c)
		var k secret
		key, k = newSecret("ci")
		c.Keys = []secret{k}
	})
	if got := sent(t, s.do(req(http.MethodGet, "/help/faq", elsewhere))); got.Claims != nil || got.Path != "/help/faq" {
		t.Errorf("an open page: %+v", got)
	}
	if w := s.do(req(http.MethodGet, "/helpers", elsewhere)); w.Code != http.StatusUnauthorized {
		t.Errorf("a page beside an open one: %d", w.Code)
	}
	if got := sent(t, s.do(req(http.MethodPost, "/hooks/stripe", elsewhere, keyHeader, key, "Sec-Fetch-Site", ""))); got.Claims != nil || got.Forged != "" {
		t.Errorf("a machine path with the key: %+v", got)
	}
	if w := s.do(req(http.MethodPost, "/hooks/stripe", elsewhere, "Sec-Fetch-Site", "")); w.Code != http.StatusUnauthorized {
		t.Errorf("a machine path without the key: %d", w.Code)
	}
	if w := s.do(req(http.MethodPost, "/hooks/stripe", elsewhere, keyHeader, key+"x")); w.Code != http.StatusUnauthorized {
		t.Errorf("a machine path with a wrong key: %d", w.Code)
	}
	if w := s.do(req(http.MethodGet, "/api/notes", elsewhere, keyHeader, key)); w.Code != http.StatusForbidden {
		t.Errorf("the key elsewhere: %d", w.Code)
	}
	for _, p := range []string{"/_llocal/people", "/_LLOCAL/people", "/hooks/%2e%2e/api/notes", "/hooks%2fx", "/hooks/../api/notes"} {
		if w := s.do(req(http.MethodPost, p, elsewhere, keyHeader, key)); w.Code == http.StatusOK {
			t.Errorf("%s reached the app", p)
		}
	}
}

func TestTheDoor(t *testing.T) {
	var token string
	s := testServer(t, func(c *config) {
		withPassword(c)
		var k secret
		token, k = newSecret("claude")
		c.Tokens = []secret{k}
	})
	got := sent(t, s.do(req(http.MethodPost, "/_mcp", elsewhere, "Authorization", "Bearer "+token, "Sec-Fetch-Site", "")))
	if got.Claims == nil || got.Claims.Agent != "claude" || !got.Claims.Owner || len(got.Claims.Roles) != 2 || got.Auth != "" {
		t.Errorf("the door with the token: %+v", got)
	}
	w := s.do(req(http.MethodPost, "/_mcp", elsewhere, "Sec-Fetch-Site", ""))
	if w.Code != http.StatusUnauthorized || !strings.HasPrefix(w.Header().Get("WWW-Authenticate"), "Bearer") {
		t.Errorf("the door without: %d", w.Code)
	}
	ck := signIn(t, s, here)
	if w := s.do(withCookie(req(http.MethodPost, "/_MCP", here), ck)); w.Code != http.StatusUnauthorized {
		t.Errorf("the door to a signed-in browser: %d", w.Code)
	}
	if w := s.do(req(http.MethodPost, "/_mcp", elsewhere, "Authorization", "Bearer "+token, "Sec-Fetch-Site", "cross-site")); w.Code != http.StatusForbidden {
		t.Errorf("the door from another site: %d", w.Code)
	}
	if w := s.do(req(http.MethodPost, "/_mcp", elsewhere, "Authorization", token, "Sec-Fetch-Site", "")); w.Code != http.StatusUnauthorized {
		t.Errorf("the token not as a Bearer: %d", w.Code)
	}
}

func TestTheAppDown(t *testing.T) {
	s := testServer(t, nil)
	s.app, _ = url.Parse("http://127.0.0.1:1")
	s.ready.Store(false)
	if w := s.do(req(http.MethodGet, "/help", here, "Sec-Fetch-Mode", "navigate")); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "starting") {
		t.Errorf("starting: %d %s", w.Code, w.Body)
	}
	s.ready.Store(true)
	if w := s.do(req(http.MethodGet, "/help", here, "Sec-Fetch-Mode", "navigate")); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "isn&#39;t answering") {
		t.Errorf("down: %d %s", w.Code, w.Body)
	}
}

func TestTheAppCantTakeTheCookie(t *testing.T) {
	resp := &http.Response{Header: http.Header{"Set-Cookie": {"__Host-llocal_serve=x; Path=/; Secure", "llocal_serve=y", "theme=dark"}}}
	dropOurCookies(resp)
	if got := resp.Header.Values("Set-Cookie"); !slices.Equal(got, []string{"theme=dark"}) {
		t.Errorf("the app set %v", got)
	}
}

func TestSchedules(t *testing.T) {
	s := testServer(t, nil)
	key, _ := s.c.key()
	called := make(chan error, 1)
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called <- identity.VerifySchedule(identity.Keys{kid: key.Public().(ed25519.PublicKey)}, r.Header.Get(identity.ScheduleHeader), "notes.example.com", r.URL.Path, time.Now())
	}))
	defer app.Close()
	s.app, _ = url.Parse(app.URL)
	s.call("/api/nightly")
	if err := <-called; err != nil {
		t.Errorf("the app refused the schedule's call: %v", err)
	}
	c, err := parseCron("*/15 9-17 * * 1-5")
	if err != nil {
		t.Fatal(err)
	}
	monday := time.Date(2026, 12, 7, 9, 30, 0, 0, time.UTC)
	if !c.matches(monday) || c.matches(monday.Add(time.Minute)) || c.matches(monday.AddDate(0, 0, -1)) {
		t.Error("the timetable is read wrong")
	}
	if _, err := parseCron("61 * * * *"); err == nil {
		t.Error("minute 61")
	}
}

// Asking costs nothing to keep, and what is kept is capped.
func TestTheTriesAreBounded(t *testing.T) {
	var l limiter
	l.by = map[string]*tries{}
	now := time.Now()
	for i := range 100 {
		l.wait(fmt.Sprint(i), true, now)
	}
	if len(l.by) != 0 {
		t.Errorf("asking kept %d counts", len(l.by))
	}
	for i := range tracked + 10 {
		l.failed(fmt.Sprint(i), false, now)
	}
	if len(l.by) != tracked {
		t.Errorf("%d counts kept", len(l.by))
	}
	l.failed("new", false, now.Add(2*forgiven))
	if len(l.by) != 1 {
		t.Errorf("lapsed counts weren't dropped: %d", len(l.by))
	}
}

// Signed out, an address gets llocal's own limits on pages open to anyone.
func TestOpenPagesAreLimited(t *testing.T) {
	// The counts begin anew each minute.
	if left := 60 - time.Now().Second(); left < 5 {
		time.Sleep(time.Duration(left) * time.Second)
	}
	s := testServer(t, withPassword)
	for range openReads {
		s.opens.ok("", "203.0.113.7/32", true, time.Now())
	}
	if w := s.do(req(http.MethodGet, "/help", elsewhere)); w.Code != http.StatusTooManyRequests {
		t.Errorf("past %d reads: %d", openReads, w.Code)
	}
	for range openWrites {
		s.opens.ok("", "203.0.113.8/32", false, time.Now())
	}
	if w := s.do(req(http.MethodPost, "/help", "203.0.113.8:1")); w.Code != http.StatusTooManyRequests {
		t.Errorf("past %d writes: %d", openWrites, w.Code)
	}
	if got := sent(t, s.do(req(http.MethodGet, "/help", "203.0.113.8:1"))); got.Path != "/help" {
		t.Error("reads were held up by writes")
	}
	// The good one first: an address that is past its limit is heard no more, whatever key it shows for the first time.
	for _, of := range []struct {
		key  string
		want int
	}{{"k1", http.StatusOK}, {"made-up", http.StatusTooManyRequests}} {
		key, want := of.key, of.want
		var w *httptest.ResponseRecorder
		for range openWrites + 2 {
			if w = s.do(req(http.MethodPost, "/help/in/"+key, "203.0.113.9:1")); w.Header().Get(keyHeader) != "" {
				t.Fatal("the app's word on a key went out")
			}
		}
		if w.Code != want {
			t.Errorf("past an address's limit with the key %s: %d, want %d", key, w.Code, want)
		}
	}
	ck := signIn(t, s, here)
	for range openReads {
		s.opens.ok("", "127.0.0.1/32", true, time.Now())
	}
	sent(t, s.do(withCookie(req(http.MethodGet, "/help", here), ck)))
	var o opens
	for i := range tracked {
		o.ok("", fmt.Sprint(i), true, time.Now())
	}
	o.ok("", "one more", true, time.Now())
	if o.ok("", "and another", false, time.Now()); len(o.n) != tracked {
		t.Errorf("the open-page counts aren't capped: %d", len(o.n))
	}
}

// Headers a client could claim an identity or an address with never reach the app, and what
// the person is shown stays out of shared caches.
func TestWhatTheAppIsSent(t *testing.T) {
	s := testServer(t, withPassword)
	got := sent(t, s.do(req(http.MethodGet, "/help", elsewhere, "X_LLocal_User_Id", "u_owner", "X_LLocal_Owner", "true", "True-Client-Ip", "1.2.3.4", "Cf-Connecting-Ip", "1.2.3.4")))
	if got.Claims != nil || len(got.Underscored) > 0 || got.ClientIP != "" {
		t.Errorf("the app was sent %+v", got)
	}
	if w := s.do(req(http.MethodGet, "/help", elsewhere)); w.Header().Get("Cache-Control") != "" {
		t.Errorf("a signed-out answer was marked %q", w.Header().Get("Cache-Control"))
	}
	ck := signIn(t, s, here)
	if w := s.do(withCookie(req(http.MethodGet, "/api/notes", here), ck)); w.Header().Get("Cache-Control") != "private" {
		t.Errorf("a signed-in answer was marked %q", w.Header().Get("Cache-Control"))
	}
}

// A body that trickles in is cut off.
func TestSlowBodies(t *testing.T) {
	bodyTime = 200 * time.Millisecond
	defer func() { bodyTime = 5 * time.Minute }()
	s := testServer(t, withPassword)
	srv := httptest.NewServer(s)
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprint(c, "POST /_llocal/login HTTP/1.1\r\nHost: notes.example.com\r\nSec-Fetch-Site: same-origin\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 100\r\n\r\npassword=")
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err != nil {
		t.Errorf("a trickling body held the connection: %v", err)
	}
}

// The app's data folder holds nothing of llocal-serve's, and nor does the folder beside it.
func TestTheConfigIsApart(t *testing.T) {
	config, data := paths("/srv/notes")
	if strings.HasPrefix(config, filepath.Dir(data)+"/") || filepath.Dir(filepath.Dir(config)) == filepath.Dir(data) {
		t.Errorf("the config %s is near the data %s", config, data)
	}
}

func TestTheImageLeavesSecretsOut(t *testing.T) {
	b, err := os.ReadFile("Dockerfile.dockerignore")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"**/.env*", "**/*.key", "**/*.pem", "**/llocal-serve.json", ".git"} {
		if !slices.Contains(strings.Fields(string(b)), p) {
			t.Errorf("the image doesn't leave out %s", p)
		}
	}
}

// Tries sent at once get no more guesses than tries sent one after another.
func TestABurstOfTries(t *testing.T) {
	iterations = 100_000
	defer func() { iterations = 1000 }()
	s := testServer(t, withPassword)
	codes := make(chan int, 20)
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- s.do(req(http.MethodPost, "/_llocal/login?password=wrong", here)).Code
		}()
	}
	wg.Wait()
	close(codes)
	heard := 0
	for c := range codes {
		if c == http.StatusUnauthorized {
			heard++
		}
	}
	if heard > freeEach {
		t.Errorf("%d tries sent at once were each checked", heard)
	}
}

// Many quick tries at once: each is counted before the next is heard.
func TestAQuickBurstOfTries(t *testing.T) {
	s := testServer(t, withPassword)
	codes := make(chan int, 200)
	var wg sync.WaitGroup
	for range 200 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- s.do(req(http.MethodPost, "/_llocal/login?password=wrong", here)).Code
		}()
	}
	wg.Wait()
	close(codes)
	heard := 0
	for c := range codes {
		if c == http.StatusUnauthorized {
			heard++
		}
	}
	if heard > freeEach {
		t.Errorf("%d of a quick burst were each checked", heard)
	}
}

// Two instances on one machine keep their own cookies.
func TestCookiesPerInstance(t *testing.T) {
	a, b := testServer(t, withPassword), testServer(t, withPassword)
	if x, y := signIn(t, a, here), signIn(t, b, here); x.Name == y.Name {
		t.Errorf("both instances name their session %s", x.Name)
	}
}

func TestOpenPagesShareWhenFull(t *testing.T) {
	var o opens
	for i := range tracked {
		o.ok("", fmt.Sprint(i), true, time.Now())
	}
	for i := range openReads + 1 {
		if !o.ok("", fmt.Sprint("another ", i), true, time.Now()) {
			t.Fatalf("new address %d was refused once the counts were full", i)
		}
	}
	for range openReads {
		o.ok("", "0", true, time.Now())
	}
	if o.ok("", "0", true, time.Now()) {
		t.Error("an address already counted lost its count once the counts were full")
	}
}

// A new password ends every device.
func TestDevicesEndWithThePassword(t *testing.T) {
	s := testServer(t, withPassword)
	known := cookies(t, s.do(req(http.MethodPost, "/_llocal/login?"+url.Values{"password": {password}, "next": {"/notes"}}.Encode(), here)))
	time.Sleep(10 * time.Millisecond)
	if err := update(s.file, func(c *config) error { c.Password = passwordHash("another good password"); return nil }); err != nil {
		t.Fatal(err)
	}
	s.config()
	if id := s.device(withCookie(req(http.MethodGet, "/", here), known[1]), client{}); id != "" {
		t.Error("a device outlived the password")
	}
}

// Two writers at once never lose each other's change.
func TestWritersAtOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config", "llocal-serve.json")
	if err := update(file, func(*config) error { return nil }); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, list := range []string{"keys", "tokens"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 30 {
				err := update(file, func(c *config) error {
					_, sec := newSecret(fmt.Sprint(list, i))
					if list == "keys" {
						c.Keys = append(c.Keys, sec)
					} else {
						c.Tokens = append(c.Tokens, sec)
					}
					return nil
				})
				if err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	c, err := readConfig(file)
	if err != nil || len(c.Keys) != 30 || len(c.Tokens) != 30 {
		t.Errorf("after 30 of each at once: %d keys, %d tokens (%v)", len(c.Keys), len(c.Tokens), err)
	}
}

// An owner's upload may take its time; a stranger's is held to bodyTime and a size.
func TestBodies(t *testing.T) {
	bodyTime = 200 * time.Millisecond
	defer func() { bodyTime = 5 * time.Minute }()
	s := testServer(t, withPassword)
	ck := signIn(t, s, here)
	srv := httptest.NewServer(s)
	defer srv.Close()
	c, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "POST /api/upload HTTP/1.1\r\nHost: notes.example.com\r\nSec-Fetch-Site: same-origin\r\nCookie: %s=%s\r\nContent-Length: 30\r\n\r\n", ck.Name, ck.Value)
	for range 3 {
		time.Sleep(150 * time.Millisecond)
		fmt.Fprint(c, "0123456789")
	}
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	all, _ := io.ReadAll(c)
	if !strings.Contains(string(all), `"Path":"/api/upload"`) {
		t.Errorf("an owner's slow upload didn't reach the app whole: %q", all)
	}
	r := req(http.MethodPost, "/help", elsewhere)
	r.ContentLength = strangersBody + 1
	if w := s.do(r); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a stranger's body over %d bytes: %d", strangersBody, w.Code)
	}
}

// link prints where the running server really is.
func TestTheLinkKnowsWhereItIs(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config", "llocal-serve.json")
	c, _ := readConfig(file)
	c.write(file)
	if err := writeAddress(file, "http://localhost:8399"); err != nil {
		t.Fatal(err)
	}
	if got := linkURL(file, c); got != "http://localhost:8399" {
		t.Errorf("the link goes to %s", got)
	}
	c.URL = "https://notes.example.com"
	if got := linkURL(file, c); got != c.URL {
		t.Errorf("with a url set, the link goes to %s", got)
	}
}

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"llocal.app/kit/cmd/internal/alarms"
	"llocal.app/kit/cmd/internal/run"
	"llocal.app/kit/cmd/internal/siblings"
	"llocal.app/kit/identity"
	"llocal.app/kit/recipe"
)

// kid names llocal-serve's signing key in the app's LLOCAL_JWKS.
const kid = "serve"

// keyHeader carries a machine's key, and on the app's answer to one of the app's own, "good".
const keyHeader = "X-LLocal-Key"

// A session ends after idle unused, and lifetime after it began whatever happens.
const (
	idle     = 7 * 24 * time.Hour
	lifetime = 30 * 24 * time.Hour
)

// The session's cookie, and the device cookie a browser keeps once it has signed in, are
// named for this instance, so two on one machine keep apart: under HTTPS with the __Host-
// prefix, which no page over plain HTTP can set or read, and under plain HTTP, on this machine
// or where plain_http allows it, without.
const (
	sessionCookie = "llocal_serve"
	deviceLife    = 400 * 24 * time.Hour
)

// bodyTime is how long a request's body may take to arrive.
var bodyTime = 5 * time.Minute

// strangersBody is the most a signed-out request may send.
const strangersBody = 32 << 20

type server struct {
	file     string
	rec      *recipe.Recipe
	url      *url.URL
	origin   string
	key      ed25519.PrivateKey
	app      *url.URL
	loopback bool
	proxy    *httputil.ReverseProxy
	links    *siblings.Door
	alarms   *alarms.Alarms
	ready    atomic.Bool
	// sessionName and deviceName are this instance's cookies' names.
	sessionName, deviceName string
	tries                   limiter
	opens                   opens
	// hashing lets one password through PBKDF2 at a time, so tries can't take every CPU or
	// pile up: one from elsewhere that finds it busy is turned away.
	hashing sync.Mutex

	mu       sync.Mutex
	c        *config
	seen     os.FileInfo
	sessions []session
	// used are the links already taken, in case a link comes back into the file.
	used map[string]bool
}

// session is a signed-in browser's, made over HTTPS or not, and good only the same way.
type session struct {
	hash       [sha256.Size]byte
	made, used time.Time
	secure     bool
}

// client is where a request came from, as far as llocal-serve can tell.
type client struct {
	ip netip.Addr
	// local: from this machine, straight to llocal-serve.
	local bool
	// secure: over HTTPS, as the named proxy says.
	secure bool
}

// forward is what a request goes to the app with.
type forward struct {
	path   string
	from   client
	claims *identity.Claims
	// linked is who a linked app's call is for, in place of claims.
	linked *siblings.Caller
	door   bool
	// key is the hash of the app's own key a signed-out request shows.
	key string
}

type forwardKey struct{}

func newServer(file string, c *config, rec *recipe.Recipe, u, app *url.URL, loopback bool) *server {
	key, _ := c.key()
	seen, err := os.Stat(file)
	if err != nil {
		log.Fatal(err)
	}
	s := &server{file: file, rec: rec, url: u, origin: u.Scheme + "://" + u.Host, key: key, app: app, loopback: loopback, c: c, seen: seen, used: map[string]bool{}, sessionName: sessionCookie + "_" + c.ID[2:10]}
	s.deviceName = s.sessionName + "_device"
	if s.alarms, err = alarms.Open(filepath.Join(filepath.Dir(file), "alarms.json")); err != nil {
		log.Fatal(err)
	}
	s.links = s.door()
	s.tries.by = map[string]*tries{}
	s.proxy = &httputil.ReverseProxy{Rewrite: s.rewrite, ModifyResponse: s.modify, ErrorHandler: s.down}
	return s
}

// config is the config as its file now says: llocal-serve passwd, key, token, forget and set
// change it while llocal-serve runs. A new password ends every session.
func (s *server) config() *config {
	fi, err := os.Stat(s.file)
	if err != nil {
		log.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if os.SameFile(fi, s.seen) && fi.ModTime().Equal(s.seen.ModTime()) && fi.Size() == s.seen.Size() {
		return s.c
	}
	c, err := readConfig(s.file)
	if err != nil {
		log.Fatal(err)
	}
	if c.Password == "" && !s.loopback {
		log.Fatal("The password was taken out of the config while llocal-serve answers beyond this machine, so it stops.")
	}
	if c.Password != s.c.Password {
		s.over(func(session) bool { return true })
	}
	if c.Name != s.c.Name || c.Email != s.c.Email {
		defer func() { go s.tell() }()
	}
	s.c, s.seen = c, fi
	return c
}

// owner is the one person, as the app is told: its owner, with every role it declares.
func (s *server) owner(c *config, agent string) identity.Claims {
	roles, _ := s.rec.RoleNames()
	return identity.Claims{Subject: c.ID, Audience: s.url.Hostname(), Email: c.Email, Name: c.Name, Groups: []string{}, Owner: true, Agent: agent, Roles: roles}
}

func (s *server) tell() {
	if !s.ready.Load() || s.rec.Shape != "standard" {
		return
	}
	s.mu.Lock()
	c := s.c
	s.mu.Unlock()
	if err := run.Tell(s.app.String(), s.url.Hostname(), kid, s.key, []run.Person{{Claims: s.owner(c, "")}}); err != nil {
		log.Printf("telling the app who may open it: %v", err)
	}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c := s.config()
	if r.Host != s.url.Host {
		s.page(w, http.StatusMisdirectedRequest, "Wrong address", `<p>This app is at another address.</p><a class="button" href="`+esc(s.url.String())+`/">Open `+esc(s.url.Host)+`</a>`)
		return
	}
	p, ok := cleanPath(r.URL)
	if !ok {
		s.refuse(w, r, http.StatusBadRequest, "That address isn't valid", "<p>Addresses can't hold encoded slashes, backslashes or dot segments.</p>")
		return
	}
	from := s.client(r, c)
	lp := strings.ToLower(p)
	door := strings.ToLower(s.rec.DoorPath())
	switch {
	case under(lp, "/_llocal"):
		s.reserved(w, r, c, from, lp)
	case door != "" && under(lp, door):
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		t, ok := match(c.Tokens, token)
		caller, linked := siblings.From(r.Header)
		switch {
		case !bearer || !ok:
			w.Header().Set("WWW-Authenticate", `Bearer realm="llocal-serve"`)
			writeJSON(w, http.StatusUnauthorized, "the app's tools take a token from llocal-serve token, as Authorization: Bearer")
		case !isSafe(r) && !s.ownPage(r):
			writeJSON(w, http.StatusForbidden, "another site started this request")
		case linked && caller.Nobody && len(s.rec.LinkedRoles.For(t.Name)) == 0:
			writeJSON(w, http.StatusForbidden, "it takes no calls with nobody present: its llocal.json names no link_roles for "+t.Name)
		case linked:
			caller.Via = t.Name
			s.forward(w, r, forward{path: p, from: from, linked: &caller, door: true})
		default:
			who := s.owner(c, t.Name)
			s.forward(w, r, forward{path: p, from: from, claims: &who, door: true})
		}
	case r.Header.Get(keyHeader) != "":
		_, ok := match(c.Keys, r.Header.Get(keyHeader))
		switch {
		case !ok:
			writeJSON(w, http.StatusUnauthorized, "that key isn't one of llocal-serve's")
		case !slices.ContainsFunc(s.rec.MachinePaths, func(mp string) bool { return under(lp, rulePath(mp)) }) && !s.open(lp):
			writeJSON(w, http.StatusForbidden, "a key opens llocal.json's machine_paths, and "+s.rec.KeyedPaths.Told(p)+" isn't one")
		default:
			s.forward(w, r, forward{path: p, from: from})
		}
	default:
		in, crossSite := s.signedIn(r, c, from)
		key := s.rec.KeyedPaths.Key(p, r.Header.Get("Authorization"))
		if key != "" {
			sum := sha256.Sum256([]byte(key))
			key = hex.EncodeToString(sum[:])
		}
		switch {
		case in:
			who := s.owner(c, "")
			who.Session = s.sid(r, from)
			s.forward(w, r, forward{path: p, from: from, claims: &who})
		case s.open(lp) && !s.opens.ok(key, from.limitKey().String(), isSafe(r), time.Now()):
			w.Header().Set("Retry-After", "60")
			s.refuse(w, r, http.StatusTooManyRequests, "Too many requests", `<p>Wait a minute, then try again.</p><a class="button" href="">Try again</a>`)
		case s.open(lp):
			if s.stranger(w, r) {
				s.forward(w, r, forward{path: p, from: from, key: key})
			}
		case crossSite:
			s.refuse(w, r, http.StatusForbidden, "Another site started this", "<p>Only the app's own pages can change things in it.</p>")
		case isNavigation(r):
			http.Redirect(w, r, "/_llocal/login?"+url.Values{"next": {r.URL.RequestURI()}}.Encode(), http.StatusFound)
		default:
			writeJSON(w, http.StatusUnauthorized, "sign in first")
		}
	}
}

// reserved answers /_llocal/: signing in and out, and who is signed in. Nothing from outside
// reaches the app there, so nobody else can tell it who may open it.
func (s *server) reserved(w http.ResponseWriter, r *http.Request, c *config, from client, p string) {
	in, _ := s.signedIn(r, c, from)
	switch p {
	case "/_llocal/login":
		s.login(w, r, c, from, in)
	case "/_llocal/logout":
		s.logout(w, r, from)
	case "/_llocal/me":
		if !in {
			writeJSON(w, http.StatusUnauthorized, "signed out")
			return
		}
		o := s.owner(c, "")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(map[string]any{"id": o.Subject, "email": o.Email, "name": o.Name, "groups": o.Groups, "company": o.Company, "guest": o.Guest, "owner": o.Owner, "roles": append([]string{}, o.Roles...)})
	case "/_llocal/apps", "/_llocal/search", "/_llocal/cards", "/_llocal/talk", "/_llocal/bell", "/_llocal/day", "/_llocal/person":
		switch {
		case !in:
			writeJSON(w, http.StatusUnauthorized, "signed out")
		case p == "/_llocal/apps":
			s.links.Apps(w)
		default:
			s.links.Ask(w, r, strings.TrimPrefix(p, "/_llocal/"), siblings.Caller{})
		}
	default:
		s.refuse(w, r, http.StatusNotFound, "Nothing here", `<a class="button" href="/">Open the app</a>`)
	}
}

func (s *server) login(w http.ResponseWriter, r *http.Request, c *config, from client, in bool) {
	if !s.stranger(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<10)
	next := nextPath(r.FormValue("next"))
	again := `<a class="button" href="/_llocal/login?` + esc(url.Values{"next": {next}}.Encode()) + `">Try again</a>`
	switch {
	case r.Method != http.MethodGet && r.Method != http.MethodPost:
		w.Header().Set("Allow", "GET, POST")
		s.page(w, http.StatusMethodNotAllowed, "Sign in", `<a class="button" href="/_llocal/login">Sign in</a>`)
	case !isSafe(r) && !s.ownPage(r):
		s.page(w, http.StatusForbidden, "Another site started this", `<p>Sign in from the app's own page.</p><a class="button" href="/_llocal/login">Sign in</a>`)
	case in:
		http.Redirect(w, r, next, http.StatusSeeOther)
	case !from.local && !from.secure && !c.PlainHTTP:
		log.Printf("A sign-in from %s came over plain HTTP, and was refused. If that is your proxy, name it: llocal-serve set proxy %s", from.ip, from.ip)
		s.page(w, http.StatusForbidden, "Sign in over HTTPS", `<p>Over plain HTTP, others on the way could read the password. Put llocal-serve behind HTTPS, like Caddy, and name it: <code>llocal-serve set proxy</code>.</p>`)
	case r.Method == http.MethodGet && r.URL.Query().Has("link"):
		if !s.redeem(r.URL.Query().Get("link")) {
			s.page(w, http.StatusForbidden, "That link doesn't work", "<p>A link works once, within 15 minutes. <code>llocal-serve link</code> prints another.</p>")
			return
		}
		s.signIn(w, r, from, next)
	case c.Password == "":
		s.page(w, http.StatusUnauthorized, "Open your link", "<p>Open the link llocal-serve printed, or a new one from <code>llocal-serve link</code>. Or set a password: <code>llocal-serve passwd</code>.</p>")
	case r.Method == http.MethodGet:
		s.signInPage(w, http.StatusOK, next, "")
	default:
		key, shared := "address "+from.limitKey().String(), !from.local
		if id := s.device(r, from); id != "" {
			key, shared = "device "+id, false
		}
		if wait := s.tries.wait(key, shared, time.Now()); wait > 0 {
			w.Header().Set("Retry-After", strconvSeconds(wait))
			s.page(w, http.StatusTooManyRequests, "Too many tries", `<p>Try again in `+esc(humanWait(wait))+`, or open a link from <code>llocal-serve link</code>.</p>`+again)
			return
		}
		if from.local {
			s.hashing.Lock()
		} else if !s.hashing.TryLock() {
			w.Header().Set("Retry-After", "1")
			s.page(w, http.StatusTooManyRequests, "Too many tries", `<p>Another try is being checked. Try again in a second.</p>`+again)
			return
		}
		// Tries that waited their turn together are counted again, so they get no more guesses
		// than tries sent one after another.
		if wait := s.tries.wait(key, shared, time.Now()); wait > 0 {
			s.hashing.Unlock()
			w.Header().Set("Retry-After", strconvSeconds(wait))
			s.page(w, http.StatusTooManyRequests, "Too many tries", `<p>Try again in `+esc(humanWait(wait))+`, or open a link from <code>llocal-serve link</code>.</p>`+again)
			return
		}
		right := passwordIs(c.Password, r.PostFormValue("password"))
		s.mu.Lock()
		right = right && s.c.Password == c.Password
		s.mu.Unlock()
		if !right {
			s.tries.failed(key, shared, time.Now())
		}
		s.hashing.Unlock()
		if !right {
			s.signInPage(w, http.StatusUnauthorized, next, "Wrong password")
			return
		}
		s.tries.passed(key)
		s.signIn(w, r, from, next)
	}
}

// signIn starts a session for the browser r came from, made the way r came (over HTTPS or
// not), gives it a device cookie if it has none, and sends it on to next.
func (s *server) signIn(w http.ResponseWriter, r *http.Request, from client, next string) {
	token, now := randomBytes(32), time.Now()
	s.mu.Lock()
	s.sessions = append(s.sessions, session{hash: sha256.Sum256(token), made: now, used: now, secure: from.secure})
	s.mu.Unlock()
	http.SetCookie(w, s.cookie(from, s.sessionName, base64.RawURLEncoding.EncodeToString(token), lifetime))
	if s.device(r, from) == "" {
		id := base64.RawURLEncoding.EncodeToString(randomBytes(16))
		http.SetCookie(w, s.cookie(from, s.deviceName, id+"."+s.deviceMAC(id), deviceLife))
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// redeem takes a link: true, and the link is gone, if given is one that hasn't lapsed.
func (s *server) redeem(given string) bool {
	sum := sha256.Sum256([]byte(given))
	h := hex.EncodeToString(sum[:])
	s.mu.Lock()
	used := s.used[h]
	s.mu.Unlock()
	if used || given == "" {
		return false
	}
	found := false
	err := update(s.file, func(c *config) error {
		i := -1
		for j, l := range c.Links {
			if subtle.ConstantTimeCompare([]byte(l.Hash), []byte(h)) == 1 && l.Until > time.Now().Unix() {
				i = j
			}
		}
		if i >= 0 {
			c.Links, found = slices.Delete(c.Links, i, i+1), true
		}
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}
	s.mu.Lock()
	s.used[h] = s.used[h] || found
	s.mu.Unlock()
	return found
}

// stranger holds a signed-out request's body to bodyTime and strangersBody, and answers one
// that says it is bigger: false.
func (s *server) stranger(w http.ResponseWriter, r *http.Request) bool {
	if r.ContentLength > strangersBody {
		s.refuse(w, r, http.StatusRequestEntityTooLarge, "Too big", "<p>That is more than this page takes.</p>")
		return false
	}
	if r.ContentLength != 0 {
		http.NewResponseController(w).SetReadDeadline(time.Now().Add(bodyTime))
		r.Body = http.MaxBytesReader(w, r.Body, strangersBody)
	}
	return true
}

// device is the id in r's device cookie, if llocal-serve signed it, or "".
func (s *server) device(r *http.Request, from client) string {
	ck, err := r.Cookie(cookieName(from, s.deviceName))
	if err != nil {
		return ""
	}
	id, mac, _ := strings.Cut(ck.Value, ".")
	if id == "" || !hmac.Equal([]byte(mac), []byte(s.deviceMAC(id))) {
		return ""
	}
	return id
}

// deviceMAC signs a device's id with a key made from the signing key and the password's
// hash, so a new password ends every device.
func (s *server) deviceMAC(id string) string {
	s.mu.Lock()
	password := s.c.Password
	s.mu.Unlock()
	k := hmac.New(sha256.New, s.key.Seed())
	k.Write([]byte("device " + password))
	m := hmac.New(sha256.New, k.Sum(nil))
	m.Write([]byte(id))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// logout ends the session, on a POST from the app's own pages only, so no other site and no
// link or image signs the person out: anything else gets a button.
func (s *server) logout(w http.ResponseWriter, r *http.Request, from client) {
	button := `<form method="post" action="/_llocal/logout"><button>Sign out</button></form>`
	switch {
	case r.Method != http.MethodPost:
		s.page(w, http.StatusOK, "Sign out?", button)
	case !s.ownPage(r):
		s.page(w, http.StatusForbidden, "Another site started this", button)
	default:
		if ck, err := r.Cookie(cookieName(from, s.sessionName)); err == nil {
			s.end(ck.Value)
		}
		http.SetCookie(w, s.cookie(from, s.sessionName, "", -1))
		if s.rec.ClearOnSignOut {
			w.Header().Set("Clear-Site-Data", `"cache", "storage"`)
		}
		s.page(w, http.StatusOK, "Signed out", `<a class="button" href="/_llocal/login">Sign in</a>`)
	}
}

func (s *server) cookie(from client, name, value string, life time.Duration) *http.Cookie {
	return &http.Cookie{Name: cookieName(from, name), Value: value, Path: "/", MaxAge: int(life.Seconds()), Secure: from.secure, HttpOnly: true, SameSite: http.SameSiteLaxMode}
}

func cookieName(from client, name string) string {
	if from.secure {
		return "__Host-" + name
	}
	return name
}

// signedIn: r is the person's, by a session's cookie, and it counts. It counts only on a request the app's own pages started,
// or a page the browser is loading: else any site could act as the person. crossSite: it
// would have been the person's, but another site started it, and it changes things.
func (s *server) signedIn(r *http.Request, c *config, from client) (in, crossSite bool) {
	switch {
	case !s.session(r, from):
		return false, false
	case s.ownPage(r) || r.Method == http.MethodGet && r.Header.Get("Sec-Fetch-Mode") == "navigate" && r.Header.Get("Sec-Fetch-Dest") == "document":
		return true, false
	}
	return false, !isSafe(r)
}

func (s *server) session(r *http.Request, from client) bool {
	ck, err := r.Cookie(cookieName(from, s.sessionName))
	if err != nil {
		return false
	}
	token, err := base64.RawURLEncoding.DecodeString(ck.Value)
	if err != nil {
		return false
	}
	sum := sha256.Sum256(token)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.over(func(x session) bool { return now.Sub(x.used) > idle || now.Sub(x.made) > lifetime })
	found := false
	for i := range s.sessions {
		if subtle.ConstantTimeCompare(s.sessions[i].hash[:], sum[:]) == 1 && s.sessions[i].secure == from.secure {
			s.sessions[i].used, found = now, true
		}
	}
	return found
}

func (s *server) end(value string) {
	token, _ := base64.RawURLEncoding.DecodeString(value)
	sum := sha256.Sum256(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.over(func(x session) bool { return subtle.ConstantTimeCompare(x.hash[:], sum[:]) == 1 })
}

// client tells where r came from. Only the named proxy may say, in X-Forwarded-For and
// X-Forwarded-Proto, whom a request is for and whether it came over HTTPS: the last
// address in X-Forwarded-For is the one the proxy added. A request from this machine that
// carries such headers but not from the proxy came through some other proxy, so whoever
// sent it is unknown, and not this machine.
func (s *server) client(r *http.Request, c *config) client {
	ap, _ := netip.ParseAddrPort(r.RemoteAddr)
	ip := ap.Addr().Unmap()
	forwarded := false
	for _, h := range []string{"X-Forwarded-For", "X-Forwarded-Proto", "X-Forwarded-Host", "Forwarded", "X-Real-Ip"} {
		forwarded = forwarded || len(r.Header.Values(h)) > 0
	}
	if proxy, _ := c.proxy(); proxy.IsValid() && proxy.Contains(ip) && forwarded {
		f := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		at, err := netip.ParseAddr(strings.TrimSpace(f[len(f)-1]))
		if err != nil {
			return client{ip: ip}
		}
		protos := strings.Split(strings.Join(r.Header.Values("X-Forwarded-Proto"), ","), ",")
		return client{ip: at.Unmap(), secure: strings.TrimSpace(protos[len(protos)-1]) == "https"}
	}
	return client{ip: ip, local: ip.IsLoopback() && !forwarded}
}

// limitKey is what password tries are counted by: the address, or its /64 for IPv6, which
// one person often has whole.
func (c client) limitKey() netip.Prefix {
	bits := 32
	if c.ip.Is6() {
		bits = 64
	}
	p, _ := c.ip.Prefix(bits)
	return p
}

// ownPage: the app's own pages started r, or the person typed the address. A client that
// sends no Sec-Fetch-Site is judged by its Origin, and one with neither isn't a browser.
func (s *server) ownPage(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "":
		o := r.Header.Get("Origin")
		return o == "" || o == s.origin
	}
	return false
}

// open: p is one of llocal.json's public_paths, or below one.
func (s *server) open(p string) bool {
	return slices.ContainsFunc(s.rec.PublicPaths, func(pp string) bool { return under(p, rulePath(pp)) })
}

func (s *server) forward(w http.ResponseWriter, r *http.Request, f forward) {
	s.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), forwardKey{}, &f)))
}

// rewrite sends a request to the app at its cleaned path, with any X-LLocal- header the
// client sent, llocal-serve's cookie and a door's token taken off, and who it is for, in a
// token for the app's address that lasts a minute.
func (s *server) rewrite(pr *httputil.ProxyRequest) {
	f := pr.In.Context().Value(forwardKey{}).(*forward)
	pr.SetURL(s.app)
	out := pr.Out
	out.URL.Path, out.URL.RawPath, out.Host = f.path, "", s.url.Host
	run.Strip(out.Header)
	run.Whole(pr)
	if f.door {
		out.Header.Del("Authorization")
	}
	var kept []string
	for _, ck := range pr.In.Cookies() {
		if !ours(ck.Name) {
			kept = append(kept, ck.String())
		}
	}
	out.Header.Del("Cookie")
	if len(kept) > 0 {
		out.Header.Set("Cookie", strings.Join(kept, "; "))
	}
	proto := "http"
	if f.from.secure {
		proto = "https"
	}
	out.Header.Set("X-Forwarded-For", f.from.ip.String())
	out.Header.Set("X-Real-Ip", f.from.ip.String())
	out.Header.Set("X-Forwarded-Proto", proto)
	out.Header.Set("X-Forwarded-Host", s.url.Host)
	switch {
	case f.linked != nil:
		s.signCaller(out.Header, s.config(), *f.linked)
	case f.claims != nil:
		s.sign(out.Header, *f.claims)
	}
}

// keys are what the app checks llocal-serve's signature with.
func (s *server) keys() identity.Keys { return identity.Keys{kid: s.key.Public().(ed25519.PublicKey)} }

// ours: one of llocal-serve's cookies.
func ours(name string) bool {
	n := strings.ToLower(name)
	return strings.HasPrefix(strings.TrimPrefix(n, "__host-"), sessionCookie)
}

// modify keeps the app from setting llocal-serve's cookies, and keeps what the person is
// shown out of shared caches unless the app says otherwise. It hears whether the key a request
// showed is good.
func (s *server) modify(resp *http.Response) error {
	f := resp.Request.Context().Value(forwardKey{}).(*forward)
	s.opens.judged(f.key, resp.Header.Get(keyHeader) == "good")
	resp.Header.Del(keyHeader)
	if f.claims != nil && resp.Header.Get("Cache-Control") == "" {
		resp.Header.Set("Cache-Control", "private")
	}
	return dropOurCookies(resp)
}

// dropOurCookies keeps the app from setting a cookie of llocal-serve's name.
func dropOurCookies(resp *http.Response) error {
	lines := resp.Header.Values("Set-Cookie")
	resp.Header.Del("Set-Cookie")
	for _, line := range lines {
		if ck, err := http.ParseSetCookie(line); err == nil && !ours(ck.Name) {
			resp.Header.Add("Set-Cookie", line)
		}
	}
	return nil
}

// down answers when the app doesn't: still starting, or not answering.
func (s *server) down(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	if !s.ready.Load() {
		w.Header().Set("Retry-After", "2")
		s.refuse(w, r, http.StatusServiceUnavailable, "Starting", `<meta http-equiv="refresh" content="2"><p>The app is starting. This page tries again by itself.</p>`)
		return
	}
	log.Printf("the app didn't answer %s %s: %v", r.Method, s.rec.KeyedPaths.Told(r.URL.Path), err)
	s.refuse(w, r, http.StatusBadGateway, "The app isn't answering", `<p>Try again in a moment. If it keeps happening, look at llocal-serve's log.</p><a class="button" href="">Try again</a>`)
}

// cleanPath is the once-decoded path with repeated slashes folded, which is what is matched
// and what the app is sent. Encoded slashes, backslashes and dot segments are refused: the
// app might read them differently.
func cleanPath(u *url.URL) (string, bool) {
	raw := strings.ToLower(u.EscapedPath())
	if strings.Contains(raw, "%2f") || strings.Contains(raw, "%5c") || strings.Contains(u.Path, `\`) || !strings.HasPrefix(u.Path, "/") {
		return "", false
	}
	p := u.Path
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == "." || seg == ".." {
			return "", false
		}
	}
	return p, true
}

// rulePath is a path llocal.json names, as it is matched: lowercased, with no trailing "*"
// or "/".
func rulePath(p string) string {
	return strings.TrimRight(strings.ToLower(p), "*/")
}

// under: p is d or below it.
func under(p, d string) bool { return p == d || strings.HasPrefix(p, d+"/") }

// nextPath is where to go once signed in: a path of the app's, or "/".
func nextPath(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || under(strings.ToLower(next), "/_llocal") ||
		strings.ContainsFunc(next, func(r rune) bool { return r < 0x20 || r == 0x7f || r == '\\' }) {
		return "/"
	}
	return next
}

func isSafe(r *http.Request) bool { return r.Method == http.MethodGet || r.Method == http.MethodHead }

// isNavigation: the browser is loading a page, which can be sent to sign in.
func isNavigation(r *http.Request) bool {
	if !isSafe(r) {
		return false
	}
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode != "" {
		return mode == "navigate"
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

func writeJSON(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// Package run starts an app as llocal.json says, for llocal-dev and llocal-serve: on a free
// port of its own on this machine, with the settings llocal gives, and tells it its people.
package run

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"llocal.app/kit/identity"
	"llocal.app/kit/recipe"
)

// App is an app Start started.
type App struct {
	// Addr is where it listens: 127.0.0.1 and a port of its own.
	Addr string
	pid  int
	last sync.Mutex // held from the first Fatalf on, so that its reason is the one told
}

// Script is a shell script of an app's commands, one after another until one fails, each
// from the app's root wherever the one before it went.
func Script(steps ...string) string {
	script := "set -e\n"
	for _, s := range steps {
		if s != "" {
			script += "(" + s + "\n)\n"
		}
	}
	return script
}

// Start runs steps, the recipe's commands, in one shell in its own process group, with env
// added to this process's (less its LLOCAL_SERVE_ settings) and PORT a free port on
// 127.0.0.1, which HOST names. When the app exits this process stops, loudly; on SIGINT or
// SIGTERM it stops the app first.
func Start(steps []string, env ...string) *App {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	_, port, _ := net.SplitHostPort(addr)
	app := exec.Command("/bin/sh", "-c", Script(steps...))
	app.Stdout, app.Stderr = os.Stdout, os.Stderr
	ours := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "LLOCAL_SERVE_") })
	app.Env = append(append(ours, "PORT="+port, "HOST=127.0.0.1"), env...)
	app.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := app.Start(); err != nil {
		log.Fatal(err)
	}
	a := &App{Addr: addr, pid: app.Process.Pid}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	stopping := make(chan struct{})
	go func() {
		<-stop
		close(stopping)
		syscall.Kill(-a.pid, syscall.SIGTERM)
		time.Sleep(10 * time.Second)
		a.Fatalf("the app didn't stop within 10 seconds")
	}()
	go func() {
		app.Wait()
		select {
		case <-stopping:
			os.Exit(0)
		default:
			a.Fatalf("the app stopped (%v), so this stops too", app.ProcessState)
		}
	}()
	return a
}

// Fatalf ends the app and everything it started, then this process, saying why.
func (a *App) Fatalf(format string, v ...any) {
	a.last.Lock()
	syscall.Kill(-a.pid, syscall.SIGKILL)
	log.Fatalf(format, v...)
}

// every is how often Ready looks again.
var every = time.Minute

// Ready waits for the app's health check, and stops everything if the app also answers on an
// address of this machine other than loopback, where anyone could reach it around what
// stands in front of it: then, and every minute after.
func (a *App) Ready(rec *recipe.Recipe) {
	Healthy("http://"+a.Addr, rec)
	a.inside()
	go func() {
		for {
			time.Sleep(every)
			a.inside()
		}
	}()
}

// inside stops everything if the app's port answers on an address of this machine other
// than loopback. A machine with no such address yet is looked at again next time.
func (a *App) inside() {
	if at := Beyond(a.Addr); at != "" {
		a.Fatalf("The app answers at %s, beyond this machine, where anyone could reach it with no sign-in. Make it listen on $HOST (127.0.0.1 here) and $PORT, not every address.", at)
	}
}

// Beyond is an address of this machine, not loopback, where something answers on addr's
// port, or "".
func Beyond(addr string) string {
	_, port, _ := net.SplitHostPort(addr)
	all, _ := net.InterfaceAddrs()
	for _, ia := range all {
		n, ok := ia.(*net.IPNet)
		if !ok || n.IP.IsLoopback() || n.IP.IsLinkLocalUnicast() {
			continue
		}
		at := net.JoinHostPort(n.IP.String(), port)
		if c, err := net.DialTimeout("tcp", at, 300*time.Millisecond); err == nil {
			c.Close()
			return at
		}
	}
	return ""
}

// Strip takes off a request on its way to the app every header a client could use to say who
// it is or where it came from: the X-LLocal- headers, any header spelled with underscores
// (which many servers read as dashes), and the client-address headers, which whatever
// forwards the request sets itself or not at all.
func Strip(h http.Header) {
	for name := range h {
		l := strings.ToLower(name)
		if strings.HasPrefix(l, "x-llocal-") || strings.Contains(l, "_") || slices.Contains(clientAddress, l) {
			delete(h, name)
		}
	}
}

var clientAddress = []string{"forwarded", "x-forwarded-for", "x-forwarded-host", "x-forwarded-proto", "x-real-ip", "true-client-ip", "cf-connecting-ip", "x-client-ip"}

// Whole ends the body of a request on its way to the app at its length. Go's transport reads
// once more past a body's end; if the app's answer has begun by then that read fails, and the
// answer is cut off.
func Whole(r *httputil.ProxyRequest) {
	if n := r.In.ContentLength; n > 0 {
		r.Out.Body = struct {
			io.Reader
			io.Closer
		}{io.LimitReader(r.Out.Body, n), r.Out.Body}
	}
}

// Healthy waits until the app at base answers its health check below 500.
func Healthy(base string, rec *recipe.Recipe) {
	for {
		if resp, err := http.Get(base + rec.HealthPath()); err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// Person is one of an app's people as Tell tells it: Guest in the claims is someone from outside
// the company.
type Person struct {
	identity.Claims
	Title, Photo string
}

// Tell sends the kit app at base everyone who may open it, as llocal does, signed with key
// for audience, the app's host name.
func Tell(base, audience, kid string, key ed25519.PrivateKey, people []Person) error {
	type group struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	type person struct {
		ID      string   `json:"id"`
		Name    string   `json:"name"`
		Email   string   `json:"email"`
		Owner   bool     `json:"owner"`
		Roles   []string `json:"roles"`
		Groups  []string `json:"groups"`
		Outside bool     `json:"outside"`
		Title   string   `json:"title"`
		Photo   string   `json:"photo"`
	}
	in := struct {
		People    []person `json:"people"`
		Groups    []group  `json:"groups"`
		Forgotten []string `json:"forgotten"`
	}{People: []person{}, Groups: []group{}, Forgotten: []string{}}
	for _, c := range people {
		ids := []string{}
		for _, g := range c.Groups {
			ids = append(ids, "g_"+g)
			if !slices.ContainsFunc(in.Groups, func(x group) bool { return x.Name == g }) {
				in.Groups = append(in.Groups, group{"g_" + g, g})
			}
		}
		in.People = append(in.People, person{c.Subject, c.Name, c.Email, c.Owner, append([]string{}, c.Roles...), ids, c.Guest, c.Title, c.Photo})
	}
	body, _ := json.Marshal(in)
	now := time.Now()
	req, _ := http.NewRequest(http.MethodPost, base+identity.PeoplePath, bytes.NewReader(body))
	req.Header.Set(identity.PeopleHeader, identity.SignPeople(kid, key, identity.People{Audience: audience, Digest: identity.Digest(body), IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}))
	return told(req)
}

// Ended names to the kit app at base the sessions that ended, as llocal does (identity.EndedPath).
func Ended(base, audience, kid string, key ed25519.PrivateKey, sessions []string) error {
	body, _ := json.Marshal(map[string][]string{"sessions": sessions})
	now := time.Now()
	req, _ := http.NewRequest(http.MethodPost, base+identity.EndedPath, bytes.NewReader(body))
	req.Header.Set(identity.ScheduleHeader, identity.SignSchedule(kid, key, identity.Schedule{Audience: audience, Path: identity.EndedPath, IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}))
	return told(req)
}

func told(req *http.Request) error {
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("it answered %d", resp.StatusCode)
	}
	return nil
}

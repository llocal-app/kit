// Package kit is the standard shape of an app hosted on llocal: settings from the
// environment, SQLite at $LLOCAL_DATA/app.db with migrations from db/migrations, files
// under $LLOCAL_DATA/files, the front end from llocal.json's static folder, /healthz,
// who is signed in from the gateway's identity token, with the roles they hold, everyone who
// may open the app, the app's tools for people's AI agents and linked apps at /_mcp, and the
// way to the apps linked to it and to its people's mail. See STANDARD.md.
package kit

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"llocal.app/kit/identity"
	"llocal.app/kit/recipe"
	"llocal.app/kit/site"
)

type App struct {
	chi.Router
	DB    *sql.DB
	Files *os.Root
	// URL is the app's public address, like https://inventory.acme.llocal.app.
	URL string

	link     string
	addr     string
	static   string
	keyed    recipe.Keyed
	keys     identity.Keys
	audience string
	origin   string
	wrote    chan struct{}
	tools    []*tool
	// untooled lists the routes that change things and no tool calls, for llocal's checker.
	untooled string
	onEnded  func(ctx context.Context, sessions []string) error
}

// User is the person signed in, as the gateway vouches for them. ID is stable and never
// reused; email can change, so key data on ID, or on Number.
type User struct {
	ID string `json:"id"`
	// Number is their id in the app's _user table, which the app's rows point at: 0 only for
	// llocal's look (identity.LookSubject), which only reads.
	Number  int64    `json:"number"`
	Email   string   `json:"email"`
	Name    string   `json:"name"`
	Groups  []string `json:"groups"`
	Company string   `json:"company"`
	Guest   bool     `json:"guest"`
	// Outside: they are from outside the company the app belongs to, as Person.Outside is.
	Outside bool `json:"outside"`
	// Owner: the person is the app's owner or one of its co-owners.
	Owner bool `json:"owner"`
	// Agent is the name of the person's AI connection when the request is a tool an agent
	// called for them, and "" when it came from their browser.
	Agent string `json:"agent"`
	// Via is the slug of the linked app the request came through, when one called a tool for
	// them (App.Link), and "" when none did.
	Via string `json:"via"`
	// Roles are the names of llocal.json's roles the person holds (Has).
	Roles []string `json:"roles"`
	// Session names the browser's sign-in the request came by, the same until it ends (OnEnded):
	// "" for an agent's or a linked app's call.
	Session string `json:"-"`
}

type userKey struct{}

// New reads the environment and llocal.json in the working directory, opens the database
// and applies migrations. Any problem stops the app.
func New() *App {
	a, err := open()
	if err != nil {
		log.Fatal(err)
	}
	return a
}

func open() (*App, error) {
	rec, err := recipe.Load("llocal.json")
	if err != nil {
		return nil, err
	}
	for _, k := range []string{"PORT", "LLOCAL_URL", "LLOCAL_DATA", "LLOCAL_JWKS"} {
		if os.Getenv(k) == "" {
			return nil, fmt.Errorf("%s is not set", k)
		}
	}
	u, err := url.Parse(os.Getenv("LLOCAL_URL"))
	if err != nil || u.Hostname() == "" {
		return nil, fmt.Errorf("LLOCAL_URL %q must be an address like https://inventory.acme.llocal.app", os.Getenv("LLOCAL_URL"))
	}
	keys, err := identity.ParseJWKS([]byte(os.Getenv("LLOCAL_JWKS")))
	if err != nil {
		return nil, fmt.Errorf("LLOCAL_JWKS: %w", err)
	}
	data := os.Getenv("LLOCAL_DATA")
	if err := tmpDir(data); err != nil {
		return nil, err
	}
	filesDir := filepath.Join(data, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		return nil, err
	}
	if err := removeParts(filesDir); err != nil {
		return nil, err
	}
	files, err := os.OpenRoot(filesDir)
	if err != nil {
		return nil, err
	}
	db, err := openDB(filepath.Join(data, "app.db"))
	if err != nil {
		return nil, err
	}
	if err := migrate(db, "db/migrations"); err != nil {
		return nil, err
	}
	a := &App{
		Router:   chi.NewRouter(),
		DB:       db,
		Files:    files,
		URL:      u.String(),
		link:     os.Getenv("LLOCAL_LINK"),
		addr:     net.JoinHostPort(os.Getenv("HOST"), os.Getenv("PORT")),
		static:   rec.Static,
		keyed:    rec.KeyedPaths,
		keys:     keys,
		audience: u.Hostname(),
		origin:   u.Scheme + "://" + u.Host,
		wrote:    make(chan struct{}, 1),
		tools:    []*tool{},
	}
	a.Use(middleware.Recoverer, a.logErrors, a.roster, a.ended, a.identify, a.door, a.noteWrites)
	return a, nil
}

// logErrors logs each answer of 500 or more with the first line the route wrote, so a
// failure shows in the app's log and not only in its reply. A key in the path stays out of it.
func (a *App) logErrors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		h := &head{w: ww}
		ww.Tee(h)
		next.ServeHTTP(ww, r)
		if ww.Status() >= http.StatusInternalServerError {
			line, _, _ := strings.Cut(string(h.b), "\n")
			log.Printf("%s %s answered %d: %s", r.Method, a.keyed.Told(r.URL.Path), ww.Status(), line)
		}
	})
}

// head keeps the first 200 bytes of an answer of 500 or more.
type head struct {
	w middleware.WrapResponseWriter
	b []byte
}

func (h *head) Write(p []byte) (int, error) {
	if h.w.Status() >= http.StatusInternalServerError {
		h.b = append(h.b, p[:min(len(p), max(0, 200-len(h.b)))]...)
	}
	return len(p), nil
}

// Run adds /healthz and the front end after the app's own routes, then serves until
// SIGTERM or SIGINT. A tool whose route the app doesn't have stops it.
func (a *App) Run() {
	if err := a.bind(); err != nil {
		log.Fatal(err)
	}
	a.mount()
	go a.sweeper()
	srv := &http.Server{Addr: a.addr, Handler: a}
	go func() {
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	log.Printf("listening on %s", a.addr)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		log.Fatal(err)
	}
	a.DB.Close()
}

func (a *App) mount() {
	a.NotFound(noRoute)
	checked := os.Getenv("LLOCAL_CHECK") != ""
	a.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if checked {
			w.Header().Set("X-LLocal-Writes", strconv.FormatInt(turns.Load(), 10))
		}
		if err := a.DB.PingContext(r.Context()); err != nil {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
	if a.static != "" {
		a.Get("/*", spa(a.static))
	}
}

// CurrentUser is the person signed in, or nil on paths that machines or the public reach. In
// a tool an AI agent or a linked app called for someone, it is that person.
func CurrentUser(r *http.Request) *User {
	u, _ := r.Context().Value(userKey{}).(*User)
	return u
}

func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func (a *App) identify(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token := r.Header.Get(identity.MachineHeader); token != "" {
			m, err := identity.VerifyMachine(a.keys, token, a.audience, time.Now())
			if err != nil {
				http.Error(w, "machine: "+err.Error(), http.StatusUnauthorized)
				return
			}
			ctx := context.WithValue(r.Context(), machineKey{}, &Machine{App: m.App, Roles: m.Roles, ID: m.ID, Address: m.Address})
			next.ServeHTTP(w, r.WithContext(WithCause(ctx, m.Cause)))
			return
		}
		token := r.Header.Get(identity.Header)
		if token == "" {
			next.ServeHTTP(w, r)
			return
		}
		c, err := identity.Verify(a.keys, token, a.audience, time.Now())
		if err != nil {
			http.Error(w, "identity: "+err.Error(), http.StatusUnauthorized)
			return
		}
		u := &User{ID: c.Subject, Email: c.Email, Name: c.Name, Groups: c.Groups, Company: c.Company, Guest: c.Guest, Outside: c.Outside, Owner: c.Owner, Agent: c.Agent, Via: c.Via,
			Roles: append([]string{}, c.Roles...), Session: c.Session}
		if err := a.know(r, u); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		ctx := context.WithValue(context.WithValue(r.Context(), userKey{}, u), tokenKey{}, token)
		if c.Word == "" && c.Search {
			c.Word = "search"
		}
		ctx = context.WithValue(ctx, wordKey{}, c.Word)
		next.ServeHTTP(w, r.WithContext(WithCause(ctx, c.Cause)))
	})
}

// Scheduled lets through only llocal's own calls on the app's timetable (llocal.json's
// schedules), each signed for this app and the path it calls, and answers anything else 403,
// so a schedule's route is safe on a page open to anyone:
//
//	app.With(app.Scheduled).Post("/api/tasks/nightly", nightly(app))
func (a *App) Scheduled(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := identity.VerifySchedule(a.keys, r.Header.Get(identity.ScheduleHeader), a.audience, r.URL.Path, time.Now()); err != nil {
			http.Error(w, "only llocal's schedule calls this: "+err.Error(), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// noRoute is the 404 where the app has no route, which says so, so llocal's checker can
// tell it from a route's own 404 for a record that isn't there.
func noRoute(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-LLocal-Route", "none")
	http.NotFound(w, r)
}

// spa serves the front end, and index.html for any path that is not a file so the
// front end's router can take it. Unmatched /api/ paths stay 404s, and so do files that
// aren't there.
func spa(dir string) http.HandlerFunc {
	fsys := os.DirFS(dir)
	return func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			noRoute(w, r)
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		fi, err := fs.Stat(fsys, name)
		if err != nil || fi.IsDir() {
			if site.IsFile(r, name) {
				http.NotFound(w, r)
				return
			}
			name = "index.html"
			fi, err = fs.Stat(fsys, name)
		}
		if err != nil {
			http.NotFound(w, r)
			return
		}
		f, err := fsys.Open(name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer f.Close()
		site.Serve(w, r, name, fi, f.(io.ReadSeeker))
	}
}

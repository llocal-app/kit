package kit

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"modernc.org/libc"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"llocal.app/kit/identity"
)

// A function the app registers with modernc before kit.New runs in app.DB's reads and writes.
func TestRegisteredFunction(t *testing.T) {
	sqlite.MustRegisterDeterministicScalarFunction("shout", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		return strings.ToUpper(args[0].(string)), nil
	})
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "db/migrations"), 0o755)
	os.WriteFile(filepath.Join(dir, "llocal.json"), []byte(`{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`), 0o644)
	os.WriteFile(filepath.Join(dir, "db/migrations/001_init.sql"), []byte("CREATE TABLE notes (body TEXT);"), 0o644)
	pub, _, _ := ed25519.GenerateKey(nil)
	t.Chdir(dir)
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "https://notes.acme.llocal.app")
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"k": pub}.JWKS()))
	t.Setenv("LLOCAL_DATA", filepath.Join(dir, "data"))
	a, err := open()
	if err != nil {
		t.Fatal(err)
	}
	defer a.DB.Close()
	defer leftovers(t, a.DB)
	if _, err := a.DB.Exec(`INSERT INTO notes VALUES (shout('hi'))`); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := a.DB.QueryRow(`SELECT shout(body || ' there') FROM notes`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != "HI THERE" {
		t.Errorf("got %q", got)
	}
}

// A hundred requests at once, reading, writing, writing with RETURNING, through a prepared
// statement and in transactions, as a busy app's are: none may wait out the busy timeout,
// here a second, and fail on the lock.
func TestBusyDatabase(t *testing.T) {
	defer func(d time.Duration) { busyTimeout = d }(busyTimeout)
	busyTimeout = time.Second
	db, err := openDB(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer leftovers(t, db)
	if _, err := db.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	insert, err := db.Prepare(`INSERT INTO items (body) VALUES (?)`)
	if err != nil {
		t.Fatal(err)
	}
	ops := []func() error{
		func() error {
			_, err := db.Exec(`INSERT INTO items (body) VALUES ('x')`)
			return err
		},
		func() error {
			_, err := insert.Exec("p")
			return err
		},
		func() error {
			var n int
			return db.QueryRow(`SELECT count(*) FROM items`).Scan(&n)
		},
		func() error {
			var id int
			return db.QueryRow(`INSERT INTO items (body) VALUES ('y') RETURNING id`).Scan(&id)
		},
		func() error {
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			defer tx.Rollback()
			var n int
			if err := tx.QueryRow(`SELECT count(*) FROM items`).Scan(&n); err != nil {
				return err
			}
			if _, err := tx.Exec(`UPDATE items SET body = 'z' WHERE id = ?`, n); err != nil {
				return err
			}
			return tx.Commit()
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var mu sync.Mutex
	var waits []time.Duration
	var failed error
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				start := time.Now()
				err := ops[i%len(ops)]()
				mu.Lock()
				waits = append(waits, time.Since(start))
				if err != nil && err != sql.ErrNoRows {
					failed = err
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	slices.Sort(waits)
	t.Logf("%d statements, slowest 1%% over %v, slowest %v", len(waits), waits[len(waits)*99/100], waits[len(waits)-1])
	if failed != nil {
		t.Fatal(failed)
	}
}

// realHandle finds SQLite's handle even while a test hides it from the kit.
var realHandle = handle

// leftovers fails t for each connection in db's pool left in a transaction or with a statement
// still running, as a request cut off mid-read once left its connection.
func leftovers(t *testing.T, db *sql.DB) {
	t.Helper()
	tls := libc.NewTLS()
	defer tls.Close()
	for _, c := range pooled(t, db) {
		defer c.Close()
		c.Raw(func(dc any) error {
			h := realHandle(dc.(*liteConn).sqliteConn)
			if sqlite3.Xsqlite3_get_autocommit(tls, h) == 0 {
				t.Error("a connection in the pool is in a transaction")
			}
			for s := sqlite3.Xsqlite3_next_stmt(tls, h, 0); s != 0; s = sqlite3.Xsqlite3_next_stmt(tls, h, s) {
				if sqlite3.Xsqlite3_stmt_busy(tls, s) != 0 {
					t.Errorf("a connection in the pool is still running %s", libc.GoString(sqlite3.Xsqlite3_sql(tls, s)))
				}
			}
			return nil
		})
	}
}

// pooled takes every idle connection of db's pool, for the caller to close.
func pooled(t *testing.T, db *sql.DB) []*sql.Conn {
	var conns []*sql.Conn
	for range db.Stats().Idle {
		c, err := db.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	return conns
}

// cut runs do with contexts that end ever later, from before it starts to after it is done, as
// requests cut off at any moment, and fails t at the first that answers an error other than its
// context's or leaves a connection holding anything.
func cut(t *testing.T, db *sql.DB, do func(context.Context) error) {
	t.Helper()
	start := time.Now()
	for range 20 {
		if err := do(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	took := time.Since(start) / 20
	for i := range 1500 {
		after := took * time.Duration(i%100) / 80
		ctx, cancel := context.WithTimeout(context.Background(), after)
		err := do(ctx)
		cancel()
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("cut off after %v: %v", after, err)
		}
		if leftovers(t, db); t.Failed() {
			t.Errorf("after %d requests cut off", i+1)
			return
		}
	}
}

// slowToPlan is a query SQLite takes long to prepare and little to run, so its context often
// ends just before its first row.
var slowToPlan = func() string {
	var from, where []string
	for i := range 12 {
		from = append(from, fmt.Sprintf("t t%d", i))
		if i > 0 {
			where = append(where, fmt.Sprintf("t%d.v >= t%d.v", i, i-1))
		}
	}
	return "SELECT t0.v FROM " + strings.Join(from, ", ") + " WHERE " + strings.Join(where, " AND ")
}()

func readAll(rows *sql.Rows, err error) error {
	if err != nil {
		return err
	}
	return rows.Close()
}

// A request cut off while it reads, at any moment, leaves nothing behind: afterwards every
// connection in the pool reads what another connection just wrote, and writes. So too where
// the kit can't find SQLite's handle in modernc's connection, and lets each statement run to
// its first row instead of interrupting it.
func TestCutOffQueries(t *testing.T) {
	if handle(struct{ driver.Conn }{}) != 0 || handle(&struct {
		driver.Conn
		db string
	}{}) != 0 {
		t.Fatal("a connection without modernc's handle has one")
	}
	dana := &User{ID: "u_dana", Name: "Dana", Email: "dana@acme.com"}
	requests := map[string]func(a *App) func(context.Context) error{
		"a query": func(a *App) func(context.Context) error {
			return func(ctx context.Context) error { return readAll(a.DB.QueryContext(ctx, slowToPlan)) }
		},
		"a prepared statement": func(a *App) func(context.Context) error {
			s, err := a.DB.Prepare(slowToPlan)
			if err != nil {
				t.Fatal(err)
			}
			return func(ctx context.Context) error { return readAll(s.QueryContext(ctx)) }
		},
		"a query in a write transaction": func(a *App) func(context.Context) error {
			return func(ctx context.Context) error {
				tx, err := a.DB.Begin()
				if err != nil {
					return err
				}
				defer tx.Rollback()
				if err := readAll(tx.QueryContext(ctx, slowToPlan)); err != nil && ctx.Err() == nil {
					return err
				}
				if _, err := tx.Exec(`UPDATE t SET v = v WHERE id = 1`); err != nil {
					return err
				}
				return tx.Commit()
			}
		},
		"a visit": func(a *App) func(context.Context) error {
			return func(ctx context.Context) error {
				return a.know(httptest.NewRequest("GET", "/", nil).WithContext(ctx), dana)
			}
		},
	}
	for _, stop := range []bool{true, false} {
		for name, request := range requests {
			t.Run(map[bool]string{true: "interrupted ", false: "run to its first row "}[stop]+name, func(t *testing.T) {
				if !stop {
					defer func(h func(driver.Conn) uintptr) { handle = h }(handle)
					handle = func(driver.Conn) uintptr { return 0 }
				}
				a, _ := newApp(t, `{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`, map[string]string{
					"001_t.sql": "CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL); INSERT INTO t (v) VALUES ('a'), ('b');",
				})
				cut(t, a.DB, request(a))
				other, err := sql.Open("sqlite", filepath.Join(os.Getenv("LLOCAL_DATA"), "app.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer other.Close()
				var wrote int64
				if err := other.QueryRow(`INSERT INTO t (v) VALUES ('c') RETURNING id`).Scan(&wrote); err != nil {
					t.Fatal(err)
				}
				for _, c := range pooled(t, a.DB) {
					var got int64
					if err := c.QueryRowContext(context.Background(), `SELECT max(id) FROM t`).Scan(&got); err != nil || got != wrote {
						t.Errorf("a connection reads %d as the last row, not %d (%v)", got, wrote, err)
					}
					if _, err := c.ExecContext(context.Background(), `UPDATE t SET v = v WHERE id = 1`); err != nil {
						t.Errorf("a connection can't write: %v", err)
					}
					c.Close()
				}
			})
		}
	}
}

// A query whose request is cut off stops then, rather than running on.
func TestCutOffQueryStops(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer leftovers(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	var n int
	err = db.QueryRowContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT count(*) FROM (SELECT i FROM n LIMIT 1000000000)`).Scan(&n)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Errorf("a query cut off after 20ms answered %v after %v", err, time.Since(start))
	}
}

// What else a request cut off at any moment can be doing leaves nothing behind either: a write,
// a write inside a transaction, a transaction begun or left open, a write waiting its turn, and
// a ping. The writer's turn is free after each, and a transaction is never half rolled back.
func TestCutOffWrites(t *testing.T) {
	defer func(d time.Duration) { busyTimeout = d }(busyTimeout)
	busyTimeout = time.Second
	db, err := openDB(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	defer leftovers(t, db)
	if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	const many = `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000) INSERT INTO t (v) SELECT 'x' FROM n`
	count := func() (n int) {
		if err := db.QueryRow(`SELECT count(*) FROM t`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	t.Run("a write", func(t *testing.T) {
		cut(t, db, func(ctx context.Context) error {
			_, err := db.ExecContext(ctx, many)
			return err
		})
		if n := count(); n%2000 != 0 {
			t.Errorf("writes cut off left %d rows, part of one", n)
		}
	})
	t.Run("a write in a transaction", func(t *testing.T) {
		before := count()
		cut(t, db, func(ctx context.Context) error {
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			_, cutErr := tx.ExecContext(ctx, many)
			if _, err := tx.Exec(`INSERT INTO t (v) VALUES ('after')`); err != nil {
				return err
			}
			if err := tx.Rollback(); err != nil {
				return err
			}
			return cutErr
		})
		if n := count(); n != before {
			t.Errorf("transactions rolled back after a write cut off left %d rows more", n-before)
		}
	})
	t.Run("a transaction begun", func(t *testing.T) {
		cut(t, db, func(ctx context.Context) error {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE t SET v = v WHERE id = 1`); err != nil {
				tx.Rollback()
				return err
			}
			if err := tx.Commit(); err != nil && ctx.Err() == nil {
				return err
			}
			return ctx.Err()
		})
	})
	t.Run("a transaction left open", func(t *testing.T) {
		before := count()
		ctx, cancel := context.WithCancel(context.Background())
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`INSERT INTO t (v) VALUES ('open')`); err != nil {
			t.Fatal(err)
		}
		cancel()
		if _, err := db.Exec(`UPDATE t SET v = v WHERE id = 1`); err != nil {
			t.Fatal(err)
		}
		if n := count(); n != before {
			t.Errorf("a transaction whose request ended kept %d rows", n-before)
		}
		leftovers(t, db)
	})
	t.Run("a write waiting its turn", func(t *testing.T) {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		if _, err := db.ExecContext(ctx, `UPDATE t SET v = v WHERE id = 1`); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("a write waiting its turn answered %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`UPDATE t SET v = v WHERE id = 1`); err != nil {
			t.Fatal(err)
		}
		leftovers(t, db)
	})
	t.Run("a ping", func(t *testing.T) {
		cut(t, db, func(ctx context.Context) error { return db.PingContext(ctx) })
	})
}

// A read and a write as a request makes them, with a context that can end.
func BenchmarkQuery(b *testing.B) {
	db, err := openDB(filepath.Join(b.TempDir(), "app.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT NOT NULL); INSERT INTO t (v) VALUES ('a')`); err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.Run("read", func(b *testing.B) {
		var v string
		for b.Loop() {
			if err := db.QueryRowContext(ctx, `SELECT v FROM t WHERE id = ?`, 1).Scan(&v); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("write", func(b *testing.B) {
		for b.Loop() {
			if _, err := db.ExecContext(ctx, `UPDATE t SET v = ? WHERE id = 1`, "b"); err != nil {
				b.Fatal(err)
			}
		}
	})
}

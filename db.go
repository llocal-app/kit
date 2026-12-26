package kit

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"modernc.org/libc"
	_ "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// busyTimeout is how long a write waits for its turn before it fails.
var busyTimeout = 5 * time.Second

// pragmas are every connection's settings. None of them writes to a file that has them.
var pragmas = []string{
	fmt.Sprintf("busy_timeout(%d)", busyTimeout.Milliseconds()),
	"journal_mode(WAL)",
	"synchronous(NORMAL)",
	"journal_size_limit(67108864)",
	"foreign_keys(1)",
	"secure_delete(FAST)",
	"cache_size(-8000)",
}

// maxConns is the most connections the database has open at once: one writes, the rest read.
const maxConns = 6

// newFile makes a database that isn't there yet give back the pages its deletes free (PRAGMA
// incremental_vacuum). That setting takes only before a file's first table and is a write, so
// it is made once here and is no connection's setting: there it took the write lock each time
// the pool opened a connection.
func newFile(path string) error {
	if s, err := os.Stat(path); err == nil && s.Size() > 0 {
		return nil
	}
	q := url.Values{"_pragma": {"auto_vacuum(INCREMENTAL)", "journal_mode(WAL)"}}
	db := sql.OpenDB(connector{path + "?" + q.Encode(), make(writer, 1)})
	defer db.Close()
	return db.Ping()
}

func openDB(path string) (*sql.DB, error) {
	if err := newFile(path); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	q := url.Values{"_pragma": pragmas}
	// Write transactions take the lock at BEGIN, so concurrent writers wait out busy_timeout
	// instead of failing with SQLITE_BUSY when a read lock can't be upgraded.
	q.Add("_txlock", "immediate")
	db := sql.OpenDB(connector{path + "?" + q.Encode(), make(writer, 1)})
	db.SetMaxOpenConns(maxConns)
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return db, nil
}

// tmpDir makes SQLite's own temporary files (a big sort, an index being made) go to an empty
// folder under data, which has the app's disk, rather than /tmp, which is small.
func tmpDir(data string) error {
	dir := filepath.Join(data, "tmp")
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Setenv("SQLITE_TMPDIR", dir)
}

// writer lets one write at a time reach SQLite, in the order they came. SQLite allows one
// writer and makes the others poll for the lock, so under load an unlucky writer waits out
// busy_timeout and fails; queued here, every writer waits only its turn, and reads go on
// beside them.
type writer chan struct{}

// readingKey marks the context of a tool that reads while an agent's call runs it. Its value
// is an *atomic.Bool, set once the tool tries to write.
type readingKey struct{}

var errReading = errors.New("a tool that reads tried to write to the database: its route is a GET, and a request that only reads never writes")

// lock takes the writer's turn. A tool that reads is refused it, and the try counts as a
// turn, so llocal's checker sees it.
func (w writer) lock(ctx context.Context) error {
	if wrote, ok := ctx.Value(readingKey{}).(*atomic.Bool); ok {
		wrote.Store(true)
		turns.Add(1)
		return errReading
	}
	select {
	case w <- struct{}{}:
		return nil
	default:
	}
	t := time.NewTimer(busyTimeout)
	defer t.Stop()
	select {
	case w <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return fmt.Errorf("database is locked: another write held it for %s", busyTimeout)
	}
}

// turns counts the writer's turns taken: by writes, even those that change nothing, and by
// transactions. /healthz tells llocal's checker, which fails a request or a tool that only
// reads but takes one.
var turns atomic.Int64

func (w writer) unlock() {
	turns.Add(1)
	<-w
}

type connector struct {
	dsn string
	w   writer
}

func (c connector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.Driver().Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &liteConn{sqliteConn: conn.(sqliteConn), w: c.w, db: handle(conn)}, nil
}

// handle is SQLite's own handle of a modernc connection, which modernc keeps unexported, found
// as the connection opens; 0 from a modernc that keeps it otherwise, whose statements are then
// never interrupted.
var handle = func(conn driver.Conn) uintptr {
	v := reflect.ValueOf(conn)
	if v.Kind() != reflect.Pointer || v.Elem().Kind() != reflect.Struct {
		return 0
	}
	if f := v.Elem().FieldByName("db"); f.Kind() == reflect.Uintptr {
		return uintptr(f.Uint())
	}
	return 0
}

func (connector) Driver() driver.Driver { return registered }

// registered is modernc's driver named "sqlite", which carries the functions, collations and
// hooks an app registers with sqlite.RegisterFunction and kin; a new sqlite.Driver has none.
var registered = func() driver.Driver {
	db, _ := sql.Open("sqlite", "")
	return db.Driver()
}()

type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
}

// liteConn takes the writer's turn for each transaction, each statement run outside one,
// and each query that may write (any but a plain read) until its rows are closed, prepared or
// not.
type liteConn struct {
	sqliteConn
	w  writer
	tx bool
	db uintptr
}

func (c *liteConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if err := c.w.lock(ctx); err != nil {
		return nil, err
	}
	t, err := c.sqliteConn.BeginTx(context.WithoutCancel(ctx), opts)
	if err != nil {
		c.w.unlock()
		return nil, err
	}
	c.tx = true
	return liteTx{t, c}, nil
}

func (c *liteConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.exec(ctx, func(ctx context.Context) (driver.Result, error) { return c.sqliteConn.ExecContext(ctx, query, args) })
}

func (c *liteConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.query(ctx, mayWrite(query), func(ctx context.Context) (driver.Rows, error) { return c.sqliteConn.QueryContext(ctx, query, args) })
}

func (c *liteConn) Ping(ctx context.Context) error {
	return c.sqliteConn.Ping(context.WithoutCancel(ctx))
}

func (c *liteConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	s, err := c.sqliteConn.PrepareContext(context.WithoutCancel(ctx), query)
	if err != nil {
		return nil, err
	}
	return liteStmt{s.(sqliteStmt), c, mayWrite(query)}, nil
}

func (c *liteConn) exec(ctx context.Context, run func(context.Context) (driver.Result, error)) (driver.Result, error) {
	if !c.tx {
		if err := c.w.lock(ctx); err != nil {
			return nil, err
		}
		defer c.w.unlock()
	}
	return stoppable(ctx, c, run)
}

var (
	returning = regexp.MustCompile(`(?i)\breturning\b`)
	plainRead = regexp.MustCompile(`(?is)^(\s|--[^\n]*\n|/\*.*?\*/)*(select|with|values|explain|pragma)\b`)
)

// mayWrite says a query may write: it has RETURNING, or is anything but a plain read, like
// an INSERT run as a query.
func mayWrite(query string) bool {
	return returning.MatchString(query) || !plainRead.MatchString(query)
}

func (c *liteConn) query(ctx context.Context, writes bool, run func(context.Context) (driver.Rows, error)) (driver.Rows, error) {
	if c.tx || !writes {
		return stoppable(ctx, c, run)
	}
	if err := c.w.lock(ctx); err != nil {
		return nil, err
	}
	rows, err := stoppable(ctx, c, run)
	if err != nil {
		c.w.unlock()
		return nil, err
	}
	return liteRows{rows, c.w}, nil
}

type sqliteStmt interface {
	driver.Stmt
	driver.StmtExecContext
	driver.StmtQueryContext
}

type liteStmt struct {
	sqliteStmt
	c      *liteConn
	writes bool
}

func (s liteStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.c.exec(ctx, func(ctx context.Context) (driver.Result, error) { return s.sqliteStmt.ExecContext(ctx, args) })
}

func (s liteStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.c.query(ctx, s.writes, func(ctx context.Context) (driver.Rows, error) { return s.sqliteStmt.QueryContext(ctx, args) })
}

// stoppable runs a statement with a context that never ends, since modernc can drop the rows
// of a query whose context ends, leaving its statement running and its connection in a read
// that sees nothing newer and can't write. If ctx ends meanwhile it answers ctx's error, once
// the statement is done and its rows closed. Outside a transaction an end of ctx also
// interrupts the statement, to stop its cost; never inside one, where SQLite answers an
// interrupted write by rolling the whole transaction back.
func stoppable[T any](ctx context.Context, c *liteConn, run func(context.Context) (T, error)) (T, error) {
	if ctx.Done() == nil {
		return run(ctx)
	}
	interrupt := !c.tx && c.db != 0
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		if interrupt {
			c.interrupt()
		}
		close(stopped)
	})
	v, err := run(context.WithoutCancel(ctx))
	if stop() {
		return v, err
	}
	<-stopped
	if rows, ok := any(v).(driver.Rows); ok && err == nil {
		rows.Close()
	}
	var none T
	return none, ctx.Err()
}

func (c *liteConn) interrupt() {
	tls := libc.NewTLS()
	defer tls.Close()
	sqlite3.Xsqlite3_interrupt(tls, c.db)
}

type liteTx struct {
	driver.Tx
	c *liteConn
}

func (t liteTx) Commit() error {
	defer t.end()
	return t.Tx.Commit()
}

func (t liteTx) Rollback() error {
	defer t.end()
	return t.Tx.Rollback()
}

func (t liteTx) end() {
	t.c.tx = false
	t.c.w.unlock()
}

type liteRows struct {
	driver.Rows
	w writer
}

func (r liteRows) Close() error {
	defer r.w.unlock()
	return r.Rows.Close()
}

// migrate makes the kit's tables, then applies each .sql file in dir, in name order, once.
// A migration runs with foreign keys off, so it can rebuild a table others point at, and the
// whole file is then checked for rows that point at nothing. Its first lines can say
// otherwise:
//
//	-- kit: foreign_keys=on                  runs it with them on, and checks nothing after it
//	-- kit: foreign_key_check=account,person checks only these tables after it
func migrate(db *sql.DB, dir string) error {
	ctx := context.Background()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	// Off so a migration can rebuild a table that others reference; back on when done.
	if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys = OFF"); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS _migrations (name TEXT PRIMARY KEY)"); err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, peopleTables); err != nil {
		return err
	}
	// An app's own table of one of these names would take the kit's writes: compile them.
	for _, probe := range peopleProbes {
		if _, err := conn.ExecContext(ctx, "EXPLAIN "+probe); err != nil {
			return fmt.Errorf("the app has a table of its own named like the kit's (%v): the kit keeps the people who may open the app in _user, _user_role, _group and _user_group, so rename the app's table in a migration", err)
		}
	}
	if err := addPeopleColumns(ctx, conn); err != nil {
		return err
	}
	names, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		return err
	}
	slices.Sort(names)
	applied, whole, tables := false, false, []string{}
	for _, file := range names {
		name := filepath.Base(file)
		var done int
		if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM _migrations WHERE name = ?", name).Scan(&done); err != nil {
			return err
		}
		if done > 0 {
			continue
		}
		body, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		on, check, err := directives(string(body))
		if err != nil {
			return fmt.Errorf("migration %s: %w", name, err)
		}
		whole = whole || !on && check == nil
		tables = append(tables, check...)
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA foreign_keys = %t", on)); err != nil {
			return err
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			tx.Rollback()
			if kitTable.MatchString(err.Error()) {
				return fmt.Errorf("migration %s: %w: the kit makes _user, _user_role, _group and _user_group itself, for the people who may open the app; name the app's table otherwise", name, err)
			}
			return fmt.Errorf("migration %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO _migrations (name) VALUES (?)", name); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		applied = true
	}
	// Foreign keys are on at all other times, so only a migration can break a reference.
	var checks []string
	switch {
	case !applied:
	case whole:
		checks = []string{`SELECT "table" FROM pragma_foreign_key_check`}
	default:
		for _, t := range slices.Compact(slices.Sorted(slices.Values(tables))) {
			checks = append(checks, `SELECT "table" FROM pragma_foreign_key_check(`+quote(t)+`)`)
		}
	}
	for _, check := range checks {
		var table string
		err := conn.QueryRowContext(ctx, check).Scan(&table)
		if err == nil {
			return fmt.Errorf("migrations left rows in %s that point at rows that do not exist", table)
		}
		if err != sql.ErrNoRows {
			return err
		}
	}
	_, err = conn.ExecContext(ctx, "PRAGMA foreign_keys = ON")
	return err
}

// directives are what a migration's first comment lines ask of migrate: foreign keys on, or
// the tables to check after it in place of the whole file.
func directives(body string) (on bool, check []string, err error) {
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		rest, ok := strings.CutPrefix(line, "--")
		if !ok {
			break
		}
		d, ok := strings.CutPrefix(strings.TrimSpace(rest), "kit:")
		if !ok {
			continue
		}
		key, value, _ := strings.Cut(strings.TrimSpace(d), "=")
		switch {
		case key == "foreign_keys" && value == "on":
			on = true
		case key == "foreign_key_check" && value != "":
			for t := range strings.SplitSeq(value, ",") {
				check = append(check, strings.TrimSpace(t))
			}
		default:
			return false, nil, fmt.Errorf("%q: a migration's kit: line is foreign_keys=on or foreign_key_check=table,table", line)
		}
	}
	if on && check != nil {
		return false, nil, errors.New("foreign_keys=on checks nothing after it, so it takes no foreign_key_check")
	}
	return on, check, nil
}

// quote is s as an SQL string.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

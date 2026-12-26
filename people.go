package kit

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"time"

	"llocal.app/kit/identity"
)

// peopleTables are the kit's, in the app's database: everyone llocal says may open the app,
// the roles each holds and the groups each is in. An app's rows point at _user.id, and join to
// it for names. A row of _user or _group is never deleted or replaced, since the app's rows
// point at it: a person or group llocal no longer names is marked gone, and loses its rows in
// _user_role and _user_group.
const peopleTables = `
CREATE TABLE IF NOT EXISTS _user (
  id         INTEGER PRIMARY KEY,
  llocal_id  TEXT NOT NULL UNIQUE,
  name       TEXT NOT NULL DEFAULT '',
  email      TEXT NOT NULL DEFAULT '',
  is_owner   INTEGER NOT NULL DEFAULT 0 CHECK (is_owner IN (0, 1)),
  gone_at    TEXT CHECK (gone_at IS strftime('%Y-%m-%dT%H:%M:%SZ', gone_at))
) STRICT;
CREATE TABLE IF NOT EXISTS _user_role (
  user_id    INTEGER NOT NULL REFERENCES _user(id),
  role       TEXT NOT NULL,
  PRIMARY KEY (user_id, role)
) STRICT, WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS _group (
  id         INTEGER PRIMARY KEY,
  llocal_id  TEXT NOT NULL UNIQUE,
  name       TEXT NOT NULL,
  gone_at    TEXT CHECK (gone_at IS strftime('%Y-%m-%dT%H:%M:%SZ', gone_at))
) STRICT;
CREATE TABLE IF NOT EXISTS _user_group (
  user_id    INTEGER NOT NULL REFERENCES _user(id),
  group_id   INTEGER NOT NULL REFERENCES _group(id),
  PRIMARY KEY (user_id, group_id)
) STRICT, WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS _user_group_group ON _user_group (group_id, user_id);
`

// peopleProbes are the kit's writes to its people tables, which compile only against its own.
var peopleProbes = []string{
	`INSERT INTO _user (llocal_id, name, email, is_owner, gone_at) VALUES ('', '', '', 0, NULL)
	   ON CONFLICT (llocal_id) DO UPDATE SET name = excluded.name, gone_at = NULL RETURNING id`,
	`INSERT INTO _user_role (user_id, role) VALUES (0, '')`,
	`INSERT INTO _group (llocal_id, name) VALUES ('', '') ON CONFLICT (llocal_id) DO UPDATE SET name = excluded.name, gone_at = NULL`,
	`INSERT INTO _user_group (user_id, group_id) VALUES (0, 0)`,
}

// peopleColumns are those the tables were given later, which a database from before gets.
var peopleColumns = []struct{ table, name, is string }{
	{"_user", "outside", "INTEGER NOT NULL DEFAULT 0 CHECK (outside IN (0, 1))"},
	{"_user", "title", "TEXT NOT NULL DEFAULT ''"},
	{"_user", "photo", "TEXT NOT NULL DEFAULT ''"},
	{"_group", "handle", "TEXT NOT NULL DEFAULT ''"},
}

func addPeopleColumns(ctx context.Context, conn *sql.Conn) error {
	for _, c := range peopleColumns {
		var has bool
		err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_table_info(?) WHERE name = ?)`, c.table, c.name).Scan(&has)
		if err == nil && !has {
			_, err = conn.ExecContext(ctx, "ALTER TABLE "+c.table+" ADD COLUMN "+c.name+" "+c.is)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// kitTable is the error of a migration that makes a table of a name the kit's people take.
var kitTable = regexp.MustCompile(`table "?_(user|user_role|group|user_group)"? already exists`)

// Person is someone who may open the app, as llocal last said: whether or not they have
// visited it.
type Person struct {
	// Number is their id in the app's _user table, which the app's rows point at.
	Number int64 `json:"number"`
	// ID is their llocal id, the identity's.
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
	// Owner: the app's owner or one of its co-owners, who holds every role.
	Owner  bool     `json:"owner"`
	Roles  []string `json:"roles"`
	Groups []string `json:"groups"`
	// Outside: they are from outside the company the app belongs to. Nobody is in a personal space.
	Outside bool `json:"outside"`
	// Title is what they do, like "Sales manager", and Photo the address of their picture, a
	// square of 128 pixels, for the app's own pages: "" for none. Both are theirs, on llocal.
	Title string `json:"title"`
	Photo string `json:"photo"`
}

// PhotoAt is the address of the photo of the person whose llocal id is id, at version, _user's
// photo: "" for none.
func PhotoAt(id, version string) string {
	if version == "" {
		return ""
	}
	return identity.PhotoPath + "?" + url.Values{"person": {id}, "v": {version}}.Encode()
}

// Has says the person holds role, one of llocal.json's.
func (p Person) Has(role string) bool { return slices.Contains(p.Roles, role) }

// Has says the person signed in holds role, one of llocal.json's. The app's owners hold every
// role, and someone given none holds the default:
//
//	if !kit.CurrentUser(r).Has("Manager") { http.Error(w, "Only a manager may.", 403); return }
func (u *User) Has(role string) bool { return slices.Contains(u.Roles, role) }

// People are everyone who may open the app, by name: to pick from, to show, or to find
// those who hold a role.
func (a *App) People(ctx context.Context) ([]Person, error) {
	rows, err := a.DB.QueryContext(ctx, `SELECT u.id, u.llocal_id, u.name, u.email, u.is_owner, u.outside, u.title, u.photo,
		  (SELECT json_group_array(role) FROM (SELECT role FROM _user_role WHERE user_id = u.id ORDER BY role)),
		  (SELECT json_group_array(name) FROM (SELECT g.name FROM _user_group m JOIN _group g ON g.id = m.group_id WHERE m.user_id = u.id ORDER BY g.name))
		FROM _user u WHERE u.gone_at IS NULL ORDER BY u.name COLLATE NOCASE, u.email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	people := []Person{}
	for rows.Next() {
		var p Person
		var photo, roles, groups string
		if err := rows.Scan(&p.Number, &p.ID, &p.Name, &p.Email, &p.Owner, &p.Outside, &p.Title, &photo, &roles, &groups); err != nil {
			return nil, err
		}
		p.Photo = PhotoAt(p.ID, photo)
		if err := json.Unmarshal([]byte(roles), &p.Roles); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(groups), &p.Groups); err != nil {
			return nil, err
		}
		people = append(people, p)
	}
	return people, rows.Err()
}

// know finds u's number in _user, and records them, or what changed of their name, email,
// ownership and roles, when the identity says otherwise than the row: so a request writes
// only on a person's first visit or after a change at llocal. An agent's call is recorded at
// the door, before a tool that reads runs. llocal's look is nobody here, with no number.
// Only llocal's list says who is here: someone it hasn't named, like a visitor signed in to
// llocal on a page open to anyone, gets a row to point at that is gone, with no roles in
// _user_role, until a list names them.
func (a *App) know(r *http.Request, u *User) error {
	if u.ID == identity.LookSubject {
		return nil
	}
	var name, email, roles string
	var owner, gone bool
	err := a.DB.QueryRowContext(r.Context(), `SELECT id, name, email, is_owner, gone_at IS NOT NULL,
		  (SELECT json_group_array(role) FROM (SELECT role FROM _user_role WHERE user_id = _user.id ORDER BY role))
		FROM _user WHERE llocal_id = ?`, u.ID).Scan(&u.Number, &name, &email, &owner, &gone, &roles)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	held := slices.Sorted(slices.Values(u.Roles))
	want, _ := json.Marshal(append([]string{}, held...))
	if err == sql.ErrNoRows || gone {
		if err == nil && name == u.Name && email == u.Email && owner == u.Owner {
			return nil
		}
		return a.DB.QueryRowContext(r.Context(), `INSERT INTO _user (llocal_id, name, email, is_owner, outside, gone_at) VALUES (?, ?, ?, ?, ?, strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
			ON CONFLICT (llocal_id) DO UPDATE SET name = excluded.name, email = excluded.email, is_owner = excluded.is_owner, outside = excluded.outside RETURNING id`,
			u.ID, u.Name, u.Email, u.Owner, u.Outside).Scan(&u.Number)
	}
	if name == u.Name && email == u.Email && owner == u.Owner && roles == string(want) {
		return nil
	}
	tx, err := a.DB.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if u.Number, err = upsertPerson(r.Context(), tx, u.ID, u.Name, u.Email, u.Owner, held, nil); err != nil {
		return err
	}
	return tx.Commit()
}

// upsertPerson records a person with their roles, and with their groups unless groups is
// nil, and answers their number.
func upsertPerson(ctx context.Context, tx *sql.Tx, id, name, email string, owner bool, roles, groups []string) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `INSERT INTO _user (llocal_id, name, email, is_owner) VALUES (?, ?, ?, ?)
		ON CONFLICT (llocal_id) DO UPDATE SET name = excluded.name, email = excluded.email, is_owner = excluded.is_owner
		RETURNING id`, id, name, email, owner).Scan(&n)
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM _user_role WHERE user_id = ?`, n); err != nil {
		return 0, err
	}
	for _, role := range roles {
		if _, err := tx.ExecContext(ctx, `INSERT INTO _user_role (user_id, role) VALUES (?, ?)`, n, role); err != nil {
			return 0, err
		}
	}
	if groups == nil {
		return n, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM _user_group WHERE user_id = ?`, n); err != nil {
		return 0, err
	}
	for _, g := range groups {
		if _, err := tx.ExecContext(ctx, `INSERT INTO _user_group (user_id, group_id) SELECT ?, id FROM _group WHERE llocal_id = ?`, n, g); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// roster is what llocal sends to identity.PeoplePath: everyone who may open the app, the
// groups they are in, and the ids of people whose accounts were deleted, whose name, email,
// title and photo the app forgets.
type roster struct {
	People []struct {
		ID      string   `json:"id"`
		Name    string   `json:"name"`
		Email   string   `json:"email"`
		Owner   bool     `json:"owner"`
		Roles   []string `json:"roles"`
		Groups  []string `json:"groups"`
		Outside bool     `json:"outside"`
		Title   string   `json:"title"`
		Photo   string   `json:"photo"`
	} `json:"people"`
	Groups []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Handle string `json:"handle"`
	} `json:"groups"`
	Forgotten []string `json:"forgotten"`
}

// roster takes llocal's call to identity.PeoplePath, signed for this app and its body, and
// makes the kit's tables say what it says: everyone in it here, everyone else gone, and the
// forgotten nameless.
func (a *App) roster(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != identity.PeoplePath {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32<<20))
		if err == nil {
			err = identity.VerifyPeople(a.keys, r.Header.Get(identity.PeopleHeader), a.audience, body, time.Now())
		}
		if r.Method != http.MethodPost || err != nil {
			http.Error(w, "only llocal tells the app who may open it", http.StatusForbidden)
			return
		}
		var in roster
		if err := json.Unmarshal(body, &in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := a.apply(r.Context(), in); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func (a *App) apply(ctx context.Context, in roster) error {
	tx, err := a.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	groups, people := []string{}, []string{}
	for _, g := range in.Groups {
		groups = append(groups, g.ID)
		if _, err := tx.ExecContext(ctx, `INSERT INTO _group (llocal_id, name, handle) VALUES (?, ?, ?)
			ON CONFLICT (llocal_id) DO UPDATE SET name = excluded.name, handle = excluded.handle, gone_at = NULL`, g.ID, g.Name, g.Handle); err != nil {
			return err
		}
	}
	for _, p := range in.People {
		if p.ID == identity.LookSubject {
			continue
		}
		people = append(people, p.ID)
		n, err := upsertPerson(ctx, tx, p.ID, p.Name, p.Email, p.Owner, append([]string{}, p.Roles...), append([]string{}, p.Groups...))
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE _user SET outside = ?, title = ?, photo = ? WHERE id = ?`, p.Outside, p.Title, p.Photo, n)
		}
		if err != nil {
			return err
		}
	}
	g, _ := json.Marshal(groups)
	p, _ := json.Marshal(people)
	f, _ := json.Marshal(append([]string{}, in.Forgotten...))
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`UPDATE _user SET gone_at = NULL WHERE gone_at IS NOT NULL AND llocal_id IN (SELECT value FROM json_each(?))`, []any{string(p)}},
		{`UPDATE _group SET gone_at = ? WHERE gone_at IS NULL AND llocal_id NOT IN (SELECT value FROM json_each(?))`, []any{now, string(g)}},
		{`DELETE FROM _user_group WHERE group_id IN (SELECT id FROM _group WHERE gone_at IS NOT NULL)`, nil},
		{`UPDATE _user SET gone_at = ? WHERE gone_at IS NULL AND llocal_id NOT IN (SELECT value FROM json_each(?))`, []any{now, string(p)}},
		{`DELETE FROM _user_role WHERE user_id IN (SELECT id FROM _user WHERE gone_at IS NOT NULL)`, nil},
		{`DELETE FROM _user_group WHERE user_id IN (SELECT id FROM _user WHERE gone_at IS NOT NULL)`, nil},
		{`UPDATE _user SET name = '', email = '', title = '', photo = '' WHERE llocal_id IN (SELECT value FROM json_each(?)) AND name || email || title || photo != ''`, []any{string(f)}},
	} {
		if _, err := tx.ExecContext(ctx, q.sql, q.args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

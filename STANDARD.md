# llocal's standard shape

This is how an app has to look to run on llocal, and how to get it there. It is written for
whoever does the work: the builder's own agent, llocal's agent, or a person. Follow it
exactly. If the app cannot be made to fit, say which rule it breaks and why, and stop.

Rewriting a server and its data needs one of the largest models: Claude Opus or Sonnet,
OpenAI's full-size GPT-5 or later, Gemini Pro, or one of their class. A small, fast model
(Claude Haiku, a name with mini, nano, lite, flash or luna in it, or one its maker calls fast
or for simpler tasks) tells the person which model it is and does only the safe parts: the
survey, the plan, `llocal.json` for an app that needs nothing else, and the upload.

## The shape

A hosted app is:

- its own front end, built to plain files;
- one Go server built on llocal's kit (`llocal.app/kit`), or the app's own server, kept
  when porting it would be a big rewrite;
- one SQLite file at `$LLOCAL_DATA/app.db`, and uploaded files under `$LLOCAL_DATA/files`
  (`$LLOCAL_DATA` is `/data` on llocal);
- no login, people or roles of its own: llocal signs people in, tells the app who is there
  and which of its roles they hold, and tells it everyone who may open it;
- `llocal.json` at the root, saying how to build it, start it and what it needs.

There are three shapes, named in `llocal.json`:

| shape | what it is | use it when |
|-------|-----------|-------------|
| `static` | only files, no server | the app is a single HTML file or a front end that needs no server of its own |
| `standard` | a Go server on the kit, SQLite | everything else, unless porting the server is a big rewrite |
| `kept` | the app's own server, kept, with its data moved to SQLite | the server is large or unusual; say why it was kept |

The smallest standard app is `kit/starter`. Start conversions from it.

## Getting there

An existing app comes onto the shape in rounds: scan it, change what is left, check it,
upload it, and repeat.

1. **Scan.** The survey ("The survey", below) says what is left before the app fits, each
   thing with its `kind` and a sentence. llocal scans every upload the same way, for free,
   and says what is left and how much of what was left at the upload before is done.
2. **Change** what is left, the biggest first: the server and its data, then the login,
   keys, timers, webhooks and files, and `llocal.json` last. Make the smallest change that
   does each, by the rules and the examples below.
3. **Check** it with `llocal-check` ("Check it", below), and fix every `FAIL` line.
4. **Upload** it, and llocal scans it again. Once an upload has a valid `llocal.json`,
   llocal builds it, runs the same checker and starts it.

llocal's own AI can do it on llocal's side instead, for the prompts llocal's plan for the app
names, if the person chooses it when asked.

## Rules

1. **Listen on `$PORT`, at the address `$HOST` names when it is set**, and on all interfaces
   (`0.0.0.0`) when it isn't. Never a fixed port or a fixed address: `llocal-dev` and
   `llocal-serve` set `HOST` to `127.0.0.1`, and refuse to serve an app that answers beyond
   it, where anyone could reach it without signing in.
2. **Write only under `$LLOCAL_DATA` and `/tmp`.** The app's own folder is read-only on
   llocal, or thrown away on restart. A kept app that must write inside its folder lists
   that path under `persistent` and llocal links it into `/data`.
3. **One database: SQLite at `$LLOCAL_DATA/app.db`.** No Postgres, MySQL, Supabase,
   Firebase or MongoDB, from the server or from the browser. The old database's data is
   copied in once by llocal; the app never connects to it again.
4. **Tables are made by migrations.** Each change to the schema is a new numbered `.sql`
   file in `db/migrations` (`001_init.sql`, `002_add_due_date.sql`), applied once, in order,
   at start. Never edit a migration that has run; add one. Table names stay the same as in
   the old database, so the data copy can match them.
5. **No login screen, sign-up, password reset or session handling of its own.** Delete
   them. llocal signs people in before a request reaches the app. The app reads who is
   there (see "Who is signed in").
6. **Key people on the llocal id, never on email.** Email is a contact detail that can
   change.
7. **Outside services that are not the database stay** (payments, AI, accounting, text
   messages, mail). Their keys are secrets named in `llocal.json`, read from the
   environment. Never commit a key.
8. **No timers in the server.** Apps sleep when nobody uses them, so `setInterval`,
   node-cron, APScheduler and goroutine tickers stop. Scheduled work becomes a route plus a
   `schedules` entry; llocal sends a `POST` to the route on its timetable, signed, and the
   route refuses any other caller (`app.Scheduled` in a kit app). A time the app works out
   itself, like a reminder's, is an alarm ("Naps, live pages and alarms").
9. **Webhooks** (Stripe, Twilio, GitHub) get a route listed in `machine_paths`. The app
   still checks the sender's signature with its own secret. Pages built for anyone, with
   no sign-in (a help center, a form, a booking page, a callback that brings no key), are
   listed in `public_paths`. Nobody is signed in there, so they never show one person's data.
10. **Keep the app's API paths.** If the front end called `/api/orders`, the new server
    answers `/api/orders`, so the front end changes as little as possible. Server routes
    live under `/api/`. `/_llocal/`, `/_mcp` and `/healthz` are taken.
11. **A request that only reads never writes.** Showing a page, a list or the person's own
    profile changes nothing in the database. SQLite has one writer, so a write on every
    request, like saving the person's row each time they call, makes every request wait in
    line for it. Record a person once, on their first visit ("People and their old
    accounts").
12. **What a person can do in the app, their AI agent can do through a tool.** Each route
    that takes and answers JSON is also given to agents as a tool: a name, a description a
    model reads, and the arguments it takes. A tool is its route, called as the person the
    agent works for, so it does what that person may do and no more. A tool that reads is a
    `GET` and never writes. See "Tools for AI agents".
13. **No people screen, invitations or roles screen of its own.** llocal keeps the people
    who may open the app, their groups and who holds which role, in one place for every
    app. The app declares the roles it understands in `llocal.json` and asks the kit
    (`kit.CurrentUser(r).Has("Sales")`, `app.People`); a kept app reads the headers. Delete
    the old app's screens for inviting, removing or promoting people ("Who may do what").

## llocal.json

```json
{
  "shape": "standard",
  "base": "go",
  "install": "npm ci",
  "build": "npm run build && go build -o server .",
  "start": "./server",
  "port": 8080,
  "static": "dist",
  "build_settings": ["VITE_MAPS_KEY"],
  "secrets": ["STRIPE_SECRET_KEY", "STRIPE_WEBHOOK_SECRET"],
  "services": ["stripe"],
  "schedules": [{ "path": "/api/tasks/send-reminders", "cron": "0 7 * * 1-5" }],
  "machine_paths": ["/api/webhooks/stripe"],
  "public_paths": ["/help", "/api/forms"],
  "roles": [
    { "name": "Sales", "title": "Sales rep", "about": "Works their own leads and deals", "default": true },
    { "name": "Manager", "title": "Sales manager", "about": "Sees every deal and changes the pipeline" }
  ]
}
```

| field | meaning |
|-------|---------|
| `shape` | `standard`, `kept` or `static`. Required. A static app has no server, so no `start`, `migrate`, `port`, `persistent`, `secrets`, `schedules` or `machine_paths`. |
| `base` | the stock image it is built and run in: `go` (also has Node, for front-end builds), `node`, `python`, or `static` (no toolchain: no install or build). A standard app is `go`. Required. |
| `install` | installs dependencies, like `npm ci` or `pip install -r requirements.txt`. |
| `build` | builds the app. |
| `start` | runs the server. Required unless static. |
| `migrate` | brings the database up to date before each start. Kit apps leave it out: the kit migrates at start. |
| `port` | the port the server listens on. llocal sets `$PORT` to it. Required unless static. |
| `static` | the folder of built front-end files, like `dist`, `build` or `out` (`.` for a static app that is a single `index.html` at the root). Required for static apps. A kit app serves it, with `index.html` for any path that is not a file; a script, style or picture that isn't there is a 404. Browsers ask for each file anew and keep only those with a hash in their name. |
| `persistent` | files or folders inside a kept app that must survive restarts, like `uploads`. |
| `build_settings` | public settings the front-end build bakes in. They must start with `VITE_`, `NEXT_PUBLIC_`, `PUBLIC_` or `REACT_APP_`. Anyone can read them in the browser. |
| `secrets` | names of secrets the server reads from its environment. Never a public prefix, and never a name llocal sets itself (`PORT`, `HOST`, `TZ`, `PATH`, `HOME`, `TMPDIR` or one starting `LLOCAL_`). |
| `services` | outside services still used, like `stripe`, `openai`, `quickbooks`, `twilio`. |
| `schedules` | `{ "path", "cron" }`: llocal sends a `POST` to the path on a five-field cron timetable (numbers only) in the app's time zone, with no one signed in and a token that says it is llocal's call to that path. |
| `machine_paths` | paths machines may call with an access key, like webhooks. A path also covers the paths below it. |
| `public_paths` | paths the app is built to open to anyone, with no sign-in, like `/help` or `/hooks/slack`. A path also covers the paths below it. A suggestion, never a grant: llocal shows them to the app's owner once at Go live, and they open only once the owner confirms. Not `/` (that is the owner's choice of who gets in), nothing under `/_llocal/`, and not the app's door for AI agents (`/_mcp`, or `mcp`). |
| `roles` | what a person may be in the app, each `{ "name", "title", "about", "default" }`: `name` is what the identity carries and the server checks, a word like `Sales`; `title` is its name for people; `about`, a line on what it is for. At most one is the `default`, which a person given none holds. One named `guest`, if there is one, is held in its place by someone from outside the app's company given none, so they are never taken for a member. llocal gives roles out on the app's People tab, to a person or a group, and they add up; the app's owner and co-owners hold every one, `guest` too, so check for the role that may, never for `guest`. Not for a static app. An app with no `roles` has none, and is told none. |
| `link_roles` | the roles, from `roles`, that a linked app's call holds when nobody is present ("Linked apps, search and mail"): one list for every app, like `["Reporter"]`, or a list an app, by its slug, with `"*"` for the rest, like `{ "crm": ["Reporter"], "*": [] }`. An app given none, or not named where there is no `"*"`, has no such call taken. |
| `signals` | paths whose small requests llocal counts and doesn't list in the app's log, like `/api/typing` ("Naps, live pages and alarms"). A path also covers the paths below it. |
| `keyed_paths` | `{ "path", "key" }`: a path of `public_paths` whose callers carry a key of the app's own, in the path right after it (`"path"`) or in the `Authorization` header (`"authorization"`) ("Keys of the app's own"). |
| `own_apps` | the one tool the company's own apps, those that aren't ready-made, may call with nobody present, once someone at the app has let each in ("Apps of the company's own"). |
| `called_back` | the path, and those below it, where an app that let this one in by its `own_apps` may call it back with nobody present, like `/hooks/chat`. |
| `carries_notices` | `true` for an app that rings for its people's other ready-made apps: llocal tells it who has a new notice in one of them (`app.OnRang`). |
| `all_groups` | `true` for an app that is told every group of its company, not only those its rules and roles name. |
| `clear_on_sign_out` | `true` for an app whose stored data in the browser goes when a person signs out. |
| `mcp` | a kept app's own MCP path, like `/mcp`, where it answers people's AI agents ("Tools for AI agents"). A kit app leaves it out: the kit answers at `/_mcp`. |

Commands run with `/bin/sh -c` in the app's root folder. The full schema is
`kit/recipe/llocal.schema.json`; `llocal-check` applies the rules.

pnpm works too (`pnpm install --frozen-lockfile`). Name its version in `package.json`'s
`packageManager`, like `"pnpm@10.33.0"`, so the builder's computer and llocal use the same
one. Since version 10, pnpm runs a package's build script, like a native module's
(`better-sqlite3`), only where the project allows it: allow it in the project's
`pnpm-workspace.yaml`, and commit that.

## What the app gets from llocal

Environment, at start:

| name | value |
|------|-------|
| `PORT` | the `port` from `llocal.json` |
| `HOST` | `0.0.0.0` |
| `LLOCAL_URL` | the app's public address, like `https://inventory.acme.llocal.app` |
| `LLOCAL_DATA` | `/data`: the database and files live here |
| `LLOCAL_JWKS` | the public keys that sign the identity token |
| `LLOCAL_LINK` | the way to linked apps and to mail, which the kit uses. A preview, a check and llocal's look have none |
| `TZ` | the company's time zone, like `America/Denver` |
| each name in `secrets` | the value the builder saved |

Build settings are passed to `install` and `build` only. Secrets never reach the build.

## The kit (Go)

```go
package main

import (
	"net/http"

	"llocal.app/kit"
)

func main() {
	app := kit.New() // reads the environment and llocal.json, opens app.db, runs migrations
	app.Get("/api/orders", listOrders(app))
	app.Post("/api/orders", addOrder(app))
	// Each route is also a tool for people's AI agents ("Tools for AI agents").
	app.Tool("GET /api/orders", kit.Tool{Name: "list_orders", Title: "List orders",
		Description: "Every order, newest first: its id and its title."})
	app.Run() // adds /healthz and the front end, serves until stopped
}

func listOrders(app *kit.App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := app.DB.QueryContext(r.Context(), `SELECT id, title FROM orders ORDER BY id DESC`)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer rows.Close()
		// scan rows, then:
		kit.JSON(w, http.StatusOK, orders)
	}
}
```

- `kit.New()` stops the app with a plain message if anything is missing or a migration fails.
- `app` is a chi router: `app.Get`, `app.Post`, `app.Route`, `app.Use` (call `Use` before
  adding routes).
- `app.DB` is the SQLite database (WAL, foreign keys on, `synchronous` NORMAL, at most six
  connections; a new file is made with `auto_vacuum` INCREMENTAL). Writes take turns at its
  one writer, in the order they came, and reads go on beside them. Use `?` placeholders.
  A request cut off mid-statement (the person leaves, the client hangs up) gets its
  context's error and leaves nothing behind: its connection reads the newest data and writes
  as before, and a transaction is never half rolled back.
  SQLite's temporary files go to `$LLOCAL_DATA/tmp`, emptied at each start. Functions
  registered with modernc's `sqlite.RegisterFunction` (and kin) before `kit.New()` reach
  `app.DB`.
- A migration runs with foreign keys off, so it can rebuild a table that others point at,
  and the kit then checks the whole file for rows that point at nothing. A first comment
  line can say otherwise: `-- kit: foreign_keys=on` runs it with them on (a delete cascades
  as it says) and checks nothing after; `-- kit: foreign_key_check=deal,note` checks only
  those tables after it, which a large file needs: the whole check reads every row.
- SQL that makes the tables of another SQLite file the app keeps under `$LLOCAL_DATA` (a
  scratch file for a long job, say) carries the comment `-- kit: other_database`. The checker
  then asks no migration of `app.db` for the tables in that source file.
- A route that answers 500 or more is logged with the first line it wrote, so use
  `http.Error(w, err.Error(), http.StatusInternalServerError)` for what fails.
- `app.Files` is an `*os.Root` at `$LLOCAL_DATA/files`: names cannot escape it.
- A file a person adds: `f, ok := app.SaveFile(w, r, kit.Photos)` (or `kit.Documents`, or a
  `kit.Kind` of the app's own) stores the request's body under a name the kit makes, once its
  bytes show it is a kind the app takes and it is small enough; otherwise it answers the
  person with a sentence and `ok` is false. Keep `f.Name` in the record. `app.ServeFile(w, r,
  query, args...)` sends the file the query finds (its name, then the name it downloads as):
  the query is where the route checks the person may see it. Photos show in the page,
  anything else downloads, never as a page of the app's own. A file `SaveFile` made goes once
  no value in the database names it, so a route never removes one.
- `kit.CurrentUser(r)` is the person signed in: `ID`, `Number` (their id in the kit's
  `_user` table, below), `Email`, `Name`, `Groups`, `Company`, `Guest`, `Outside`, `Owner` (the app's
  owner or one of its co-owners on llocal, who may run it: no group needs setting up for
  that), `Roles` (the `llocal.json` roles they hold: every one for an owner, the default for
  someone given none), `Agent` (the name of their AI connection when the request is a
  tool an agent called for them, `""` from their browser) and `Session` (what llocal calls the
  browser's sign-in to this app, `""` for an agent; below). `kit.CurrentUser(r).Has("Manager")`
  asks for a role. It is nil on machine paths and scheduled calls, and on a page open to the
  public when the visitor is not signed in.
- `app.People(ctx)` is everyone who may open the app, visited or not, by name: each a
  `kit.Person` with `Number`, `ID`, `Name`, `Email`, `Owner`, `Roles`, `Groups`, `Outside`,
  `Title`, `Photo` and `Has`, to pick from (an assignee, a record's owner) or to find who holds
  a role. The kit keeps them in the app's database, in tables it owns and llocal fills: `_user`
  (`id`, `llocal_id`, `name`, `email`, `is_owner`, `outside`, `title`, `photo`, `gone_at`),
  `_user_role` (`user_id`, `role`), `_group` (`id`, `llocal_id`, `name`, `handle`, `gone_at`)
  and `_user_group` (`user_id`, `group_id`). A record points
  at a person with `INTEGER REFERENCES _user(id)` and joins `_user` for the name. A row is
  never removed: someone who may no longer open the app keeps theirs with `gone_at` set,
  and someone whose llocal account was deleted keeps their id with the name, email, title and
  photo blank. Only llocal's list of who may open the app makes someone one of `app.People`: a
  signed-in visitor it doesn't name, like someone on a page open to the public, still has a
  `Number` and their identity's roles in `kit.CurrentUser(r)`, with a row that stays gone
  until a list names them. Read these tables; never write them.
- **Faces, titles and handles** are people's and groups' own on llocal, which tells the app
  when one changes. `Person.Photo` is an address for the app's own pages, a square of 128
  pixels: `<img src="/_llocal/photo?person=...&v=...">`, `""` for someone with none, so draw
  their initials then, and when it doesn't load. Someone invited who isn't at the company has
  neither until they first open the app. `_user.photo` holds its version
  (`kit.PhotoAt(id, version)` makes the address). `_group.handle` is a group's short name for
  mentions, like `design` for @design, `""` for none. An app is told the groups its rules and
  roles name, or every one of its company's with `all_groups`.
- `app.OnEnded(func(ctx context.Context, sessions []string) error {...})` is told which sign-ins
  ended, by the names `kit.CurrentUser(r).Session` had: signed out anywhere on llocal, signed out
  by the app's owner, or run out: as old as the app's company lets a sign-in be, 30 days old, or
  not made again for 7 days once Microsoft, Google or a company's sign-in had to vouch for the
  person again, as it does every 12 hours. Made again before that, it keeps its name. Drop what
  the app keeps for one, like a browser it sends notifications to. An error has llocal say it
  again later. An app that sleeps is told when it next runs.
- `app.Tool("POST /api/orders", kit.Tool{...})` gives a route to people's AI agents as a
  tool ("Tools for AI agents").
- `app.Link("crm").Call(...)` calls a linked app's tool, and `app.Mail(...)` mails one of the
  app's people ("Linked apps, search and mail").
- A schedule's route goes behind `app.Scheduled`, which answers 403 to everything but
  llocal's own call to that path on the app's timetable, so nobody else can run it, even on
  a page open to the public:
  `app.With(app.Scheduled).Post("/api/tasks/send-reminders", sendReminders(app))`.
- `app.WakeAt(ctx, name, at)` has llocal call the app at a time of its own, which `app.OnAlarm`
  answers ("Naps, live pages and alarms").
- `kit.JSON(w, status, v)` writes JSON.
- `app.URL` is the app's public address, for links in emails.

The module's `go.mod`, at the app's root, needs `require llocal.app/kit` (`go get llocal.app/kit`).

## Who is signed in

llocal signs people in before their request reaches the app, and checks who may open
which page. The app never sees a password.

- **Kit apps:** `kit.CurrentUser(r)`. The kit checks the signed `X-LLocal-Identity` token on
  every request.
- **Kept apps:** read the headers llocal adds. llocal removes any that a visitor sends.
  - `X-LLocal-User-Id`: the stable llocal id. Key data on this.
  - `X-LLocal-User-Email`
  - `X-LLocal-User-Name`: percent-encoded (decode with `decodeURIComponent` or
    `urllib.parse.unquote`).
  - `X-LLocal-Groups`: comma-separated, each one percent-encoded.
  - `X-LLocal-Owner`: `true` for the app's owner and co-owners, and not sent for anyone else.
  - `X-LLocal-Agent`: only on a tool an AI agent called for the person, the name of their AI
    connection, percent-encoded.
  - `X-LLocal-Via`: only on a call a linked app made for the person, that app's slug.
  - `X-LLocal-Roles`: the `llocal.json` roles the person holds, comma-separated, and not
    sent for someone who holds none.
  - `X-LLocal-Identity`: the same facts as a signed token (an EdDSA JWT, keys in
    `$LLOCAL_JWKS`; its claims are `sub`, `email`, `name`, `groups`, `company`, `guest`,
    `outside`, `owner`, `roles` for someone who holds one, `sid`, which names the browser's sign-in, and,
    on an agent's call, `agent`), for apps that want to check it themselves.
  - `X-LLocal-Machine`: only on a call back from an app that let this one in ("Apps of the
    company's own"), which has no person, a signed token like the next, its `typ`
    `llocal-machine+jwt`, with the calling app's `id` and `address`, and its `app` if it is ready-made.
  - `X-LLocal-Schedule`: on llocal's scheduled calls only, which have no person, a signed
    token (an EdDSA JWT whose header's `typ` is `llocal-schedule+jwt`, keys in
    `$LLOCAL_JWKS`) with the app's host name in `aud`, the path called in `path`, and `exp`,
    a minute on. A schedule's route checks its signature and these, and refuses a call
    without it.
- **The front end:** `GET /_llocal/me` answers
  `{"id", "email", "name", "groups", "company", "guest", "owner", "roles"}`. "Sign out" is a link to
  `/_llocal/logout`. `GET /_llocal/apps`, `/_llocal/search?q=` and `/_llocal/cards?address=` are
  the person's other apps ("Linked apps, search and mail").
- **The app's page on llocal:** a link to `/_llocal/app?tab=people` takes an owner to the
  app's People tab on llocal, where they give people its roles (`/_llocal/app` to its page).
  With `&invite=` an address and `&note=` a few words that go on from "Dana invited you", like
  `to #launch`, it asks the owner to invite someone, and the invitation says it.
- **llocal's account button:** on llocal, each page a signed-in person opens gets a small
  button in its bottom-left corner that says who is signed in and signs them out. Keep that
  corner clear of fixed controls. It is dark on a page whose `color-scheme` is. The app's
  owner can turn the button off in the app's settings, which suits an app with its own Sign
  out; llocal turns it off for an app made from the kit's template, whose own menu does the
  same. A page whose Content-Security-Policy keeps same-origin scripts out goes without it.
- `company` is the id of the company the app belongs to, or of the personal space it was
  made in. `guest` is true for anyone who isn't one of its people: at a company, someone
  from outside it; in a personal space, anyone but its owners. When anyone can sign up to
  the app, everyone who does is a guest. `outside` (`Outside` in Go) is the same at a
  company and never true in a personal space. `owner` is true for the app's own owner and
  co-owners: the people who run it on llocal. What only they may do in the app (its
  settings, say) is checked against it, in the server.

### People and their old accounts

The app's old users table stays, as profile data, laid out so llocal's data copy can bring
its rows across by column name:

- **Its old name, its old columns and its old ids.** Other tables' rows point at those ids,
  so a person keeps their rows. Leave out only the columns of the old login's secrets, like
  a password hash: the copy skips a column the new table doesn't have.
- **One new column, `llocal_id`, unique and allowed to be empty: never `NOT NULL`.** The old
  rows arrive without it. Each gets it the first time its person signs in, matched by email.
- **Any other new column has a default or may be empty**, or the copy can't fill the table.
  `llocal-check` tries it.

```sql
-- db/migrations/001_init.sql
CREATE TABLE users (
  id TEXT PRIMARY KEY,               -- the old ids, as they were
  email TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  llocal_id TEXT UNIQUE              -- empty until the person's first sign-in
);
```

After the first sign-in, use only the llocal id. `userID` reads on every request and writes
only on a person's first visit, by email to their old row or as a new row; it never updates
the row on each request (rule 11). A tool that reads can't write at all (rule 12), so there
it only looks: someone the app hasn't seen is found by their email, or has nothing yet.

```go
// userID is the app's own id for the person signed in. It is "" for someone the app has
// never seen who is reading through an AI agent's tool, which can't record them.
func userID(r *http.Request, db *sql.DB) (string, error) {
	u := kit.CurrentUser(r)
	var id string
	err := db.QueryRowContext(r.Context(), `SELECT id FROM users WHERE llocal_id = ?`, u.ID).Scan(&id)
	if err != sql.ErrNoRows {
		return id, err
	}
	if kit.Reading(r) {
		// Their old row, by email, left as it is: their first visit or change gives it their id.
		err = db.QueryRowContext(r.Context(), `SELECT id FROM users
			WHERE llocal_id IS NULL AND lower(email) = lower(?)`, u.Email).Scan(&id)
		if err == sql.ErrNoRows {
			err = nil
		}
		return id, err
	}
	err = db.QueryRowContext(r.Context(), `UPDATE users SET llocal_id = ?
		WHERE llocal_id IS NULL AND lower(email) = lower(?) RETURNING id`, u.ID, u.Email).Scan(&id)
	if err != sql.ErrNoRows {
		return id, err
	}
	err = db.QueryRowContext(r.Context(), `INSERT INTO users (id, email, name, llocal_id)
		VALUES (?, ?, ?, ?) RETURNING id`, u.ID, u.Email, u.Name, u.ID).Scan(&id)
	return id, err
}
```

A new person's id is their llocal id here, since the ids are text. Where the old ids are
numbers (`INTEGER PRIMARY KEY`), leave `id` out of the `INSERT` and SQLite gives the next one.

- **Everyone who may open the app:** llocal sends a kit app a signed `POST` to
  `/_llocal/people` after it starts and after any change: each person's id, name, email, title
  and photo, whether they own it or are from outside the company, their roles and their groups.
  The kit takes it (`app.People`); a kept app gets none.

### Who may do what

Rules the old database enforced (Supabase or Postgres row-level security, Firebase rules),
and the checks the old server made, become explicit checks in the server, on every route
that needs them. Write each one down in plain words for the builder to confirm, like
"people see only the jobs assigned to them" or "only the finance group can delete
invoices".

The app's own roles (an `is_superuser` or `is_admin` column, a `role` field, an admin area)
become `roles` in `llocal.json`. llocal gives them out on the app's People tab, to people and
to groups (a company that syncs its directory decides there who is what), and the app reads
the person's with `kit.CurrentUser(r).Has` (`X-LLocal-Roles` in a kept app):

1. Name each role in `llocal.json`, like `Admin` for the old superuser, with a title and a
   line on what it is for. If one is what everyone was before (a plain user), make it the
   `default`.
2. Check the role in the server, on every route the role opened, where the role was
   checked:

   ```go
   func isAdmin(r *http.Request) bool { return kit.CurrentUser(r).Has("Admin") }
   ```

   ```go
   // Was the superuser's view: admins see every item, others their own.
   if isAdmin(r) {
   	rows, err = app.DB.QueryContext(r.Context(), `SELECT id, title FROM items`)
   } else {
   	rows, err = app.DB.QueryContext(r.Context(), `SELECT id, title FROM items WHERE owner_id = ?`, me)
   }
   ```

3. Keep the role's screens and routes that are about the app's own data (every item, the
   reports). Remove those about logins and people: creating people, setting passwords,
   inviting, a list of accounts to manage, giving out roles. llocal does those. A page only a
   group should open can also be locked on llocal for that group.
4. Leave the old role column in its table, for the data copy; the server stops reading it.
5. Tell the person the roles the app declares, that they give them out on the app's People
   tab, and which screens went.

## Naps, live pages and alarms

An app nobody has used for five minutes naps, unless its plan keeps it awake, and wakes on the next
request. A nap stops the app's own clock, so nothing in it runs by itself, but not its connections.

**A stream of events outlives a nap.** A page may keep one open all day (`text/event-stream`, read
with `EventSource`). By itself it doesn't keep the app awake. When the app has said nothing on it
for half a minute, llocal sends a comment line, always between two of the app's events, so nothing
on the way closes it. What the app says once a request has woken it arrives there. This holds for a
stream that isn't compressed, has no `Content-Length`, and has said something, so send a line as it
opens (`:` and an empty line). A new version ends every stream, and so may a day with nobody there:
the browser opens it again, and the page asks for what it missed.

**Signals.** A page that says "somebody is typing" or "read up to here" makes many small requests.
`"signals": ["/api/typing"]` in `llocal.json` has llocal count them as use and not list each in the
app's log. That holds for a signed-in person's request of up to 1 KB, answered with success and up to
1 KB; any other to that path is listed.

**Alarms.** What is due at a time the app works out, like a reminder or a message to send later, is
kept in the app's own table, with one alarm set for the next of it:

```go
app.OnAlarm(func(ctx context.Context, names []string) error {
	return sendWhatIsDue(ctx, app) // by the table, then WakeAt for the next
})

if err := app.WakeAt(ctx, "reminders", next); err != nil && !errors.Is(err, kit.NotHere) {
	return err
}
```

- llocal calls once, at the first whole minute that isn't before the time, with the names of all that
  is due, and wakes the app for it.
- Setting a name again replaces it, and the zero time takes it back. An app has 300 at most.
- An alarm stays through a restart and a new version. If the app doesn't answer in five minutes, or
  `OnAlarm` returns an error, llocal calls again after 1, 2, 4, 8 and 16 minutes, and then no more.
- A call can come late, as when the app was offline or isn't live yet, and now and then twice. So do
  what the table says is due, not what the names say.
- Set the alarm again when the app starts: going back to an earlier version brings back that day's
  data, and not its alarms.
- `kit.NotHere` means nothing keeps alarms for this copy, like a preview or one `llocal-check` runs.

## Keys of the app's own

A page open to anyone takes 600 reads and 60 other requests a minute from each address, which is too
few for a monitoring server or a bot. An app that gives such callers a key of its own says where they
show it: `"keyed_paths": [{ "path": "/hooks/in", "key": "path" }]` for `/hooks/in/<key>`, all that
follows the path being the key, or `"authorization"` for a header.

- An answer to a good key carries the header `X-LLocal-Key: good`, which llocal takes off. From then on
  that key counts by itself, 600 requests a minute, until an answer to it comes without the header.
  llocal goes by nothing else, not the answer's status, so say it only once the key was checked, and
  only for the exact path you gave out: a key in a path is all that follows, so `/hooks/in/<key>/x`, if that were good
  too, would count apart. One in the header is its last word.
- llocal's log of the app's requests, and its pages, have a path up to the key, also once the app is back on a version
  that doesn't name it. The line the kit writes for a failure does while the version that runs names it. Don't
  log a key yourself.
- An address given to a script while the app was still at its temporary one (`inventory--acme.llocal.app`)
  goes on working on open pages.

## Tools for AI agents

People use an app in their browser, and through an AI agent that works for them. An app's
**tools** are what an agent can do in it. Each has a name, a description a model reads, the
arguments it takes, and whether it only reads. The app serves them at its **door**, `/_mcp`,
as MCP (the Model Context Protocol), which AI tools speak.

The door answers only a call llocal sends: for a person's agent, or for a linked app ("Linked
apps, search and mail"). llocal has signed the person in, has checked they may open the app,
and tells the app who they are and which of their AI connections is calling. Nobody reaches the door from outside, a signed-in browser included.

### In a kit app

A tool is one of the app's routes, named and described:

```go
app.Get("/api/orders", listOrders(app))
app.Post("/api/orders", addOrder(app))
app.Patch("/api/orders/{id}", changeOrder(app))
app.Delete("/api/orders/{id}", deleteOrder(app))

app.Tool("GET /api/orders", kit.Tool{Name: "list_orders", Title: "List orders",
	Description: "The person's orders, newest first: each one's id, title and status. Give q for only those with some words in the title.",
	Input: struct {
		Q string `json:"q,omitempty" jsonschema:"words to look for in the title"`
	}{}})
app.Tool("POST /api/orders", kit.Tool{Name: "add_order", Title: "Add an order",
	Description: "Adds an order for the person the agent works for. Answers the order, with its id.",
	Input: struct {
		Title string `json:"title" jsonschema:"what is ordered, in up to 200 characters"`
		Note  string `json:"note,omitempty" jsonschema:"anything more to say"`
	}{}})
app.Tool("PATCH /api/orders/{id}", kit.Tool{Name: "change_order", Title: "Change an order",
	Description: "Changes an order's title or status. Send only what changes. Answers the order as it is now.",
	Input: struct {
		ID     int64   `json:"id" jsonschema:"the order's id, from list_orders"`
		Title  *string `json:"title" jsonschema:"what is ordered, in up to 200 characters"`
		Status *string `json:"status" jsonschema:"open or done"`
	}{}})
app.Tool("DELETE /api/orders/{id}", kit.Tool{Name: "delete_order", Title: "Delete an order",
	Description: "Deletes an order for good. Only the person who added it, or the app's owner, may.",
	Input: struct {
		ID int64 `json:"id" jsonschema:"the order's id, from list_orders"`
	}{}})
```

The route reads `{id}` with `r.PathValue("id")`, and checks who may, as it does for a browser:

```go
func deleteOrder(app *kit.App) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		me := kit.CurrentUser(r)
		var author string
		err := app.DB.QueryRowContext(r.Context(), `SELECT user_id FROM orders WHERE id = ?`, r.PathValue("id")).Scan(&author)
		switch {
		case err == sql.ErrNoRows:
			http.Error(w, "There's no such order.", http.StatusNotFound)
		case err != nil:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		case author != me.ID && !me.Owner:
			http.Error(w, "Only the person who added the order, or the app's owner, may delete it.", http.StatusForbidden)
		default:
			if _, err := app.DB.ExecContext(r.Context(), `DELETE FROM orders WHERE id = ?`, r.PathValue("id")); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}
}
```

- **The route** is written as it was registered: its method, a space, its path. The app
  stops at start, with a sentence, when it has no such route, and for any other mistake in a
  tool.
- **A call is a request to that route** as the person the agent works for, through the same
  middleware and the same checks as a request from their browser. `kit.CurrentUser(r)` is
  that person, with `Agent` the name of their AI connection. So a tool needs no checks of
  its own and can do nothing the person can't. The one call with nobody signed in is a linked
  app's, which comes only to an app that names `link_roles`.
- **The rules on pages bind a tool.** The door names each tool's route in `tools/list`, in
  the tool's `_meta` under `app.llocal/route`, and before llocal sends a call it checks the
  person against the path the call will reach, its arguments filled in: a tool on
  `/api/payroll/{id}` opens only for someone the rules let open `/api/payroll/7`. An
  argument that fills a path is a single segment, never a `/`.
- **Arguments** are `Input`'s fields, named by their `json` tags, each told to the model by
  a `jsonschema:"..."` tag. A field that is a pointer or has `omitempty` may be left out;
  the others are required. They reach the route as a browser would send them: those the
  path names (`{id}`) fill it, and the rest are the query string of a `GET` or a `DELETE`
  (`?q=paper`) and the JSON body of anything else. `Input` is left out for a tool that takes
  none. Where a struct can't say it, `Input` is the arguments' JSON Schema itself, as a
  `json.RawMessage`.
- **The answer** is what the route answers, its JSON as text. An answer of 400 or above is
  the tool failing, and its body is what the agent is told, so make it a sentence a person
  could act on: 400 with what is wrong ("Give the order a title."), 403 with who may, 404
  with what isn't there. At 500 and above the agent is told only that the app failed; the
  app's log has why. An empty answer, like a 204, is "Done.".
- **A tool on a `GET` reads, and every other tool changes.** An AI tool may run one that
  reads without asking its person, so it has to be true: while it runs, the kit refuses
  every write to `app.DB` made with the request's context (`r.Context()`), and the tool
  fails. That is all the kit can stop: a write without that context, to a file or to
  another service goes through, so a `GET` route makes none (`llocal-check` catches one to
  the database). Recording a person on their first visit is a write too: a `GET` route
  that does it skips it when `kit.Reading(r)`, as `userID` does ("People and their old
  accounts").
- **An answer is 32 KB at most**, about what a model takes in at once. Over that, a tool
  that reads fails and tells the agent to narrow what it asks, so give every list an
  argument that narrows it (a search, a status, a day) and say so in its description. A
  tool that changes has done its work, and says so without the answer.
- **Name** a tool `<verb>_<thing>`, in lowercase with underscores: `list_orders`,
  `add_order`, `change_order`, `delete_order`. Its `Description` is all a model knows of it:
  what it does, what it answers, and where the ids it takes come from. `Title` is its name
  for people.
- **Every route that takes and answers JSON gets a tool.** A route that takes or sends a
  file, a stream of events, a webhook's route and a schedule's get none, and nothing gets
  one that the app's screens can't do.

A route can tell an agent's call from a browser's (`kit.CurrentUser(r).Agent != ""`), to
record that an agent did something. To keep agents from a route, give it no tool.

### Try it

Run the app with `llocal-dev`: it serves the door as its test person's agent and prints the
line that adds it to an AI tool, like
`claude mcp add --transport http dev http://localhost:8000/_mcp`. Or call it by hand. Each
request carries its protocol version in its body's `_meta` and in `MCP-Protocol-Version`,
and its method in `Mcp-Method`; a `tools/call` names its tool in `Mcp-Name` too. A header
that says otherwise than the body is refused.

```bash
v='"_meta": {"io.modelcontextprotocol/protocolVersion": "2026-07-28"}'
mcp() { curl -s http://localhost:8000/_mcp -H 'Content-Type: application/json' \
  -H 'MCP-Protocol-Version: 2026-07-28' -H "Mcp-Method: $1" ${3:+-H "Mcp-Name: $3"} -d "$2"; }
mcp server/discover '{"jsonrpc": "2.0", "id": 1, "method": "server/discover", "params": {'"$v"'}}'
mcp tools/list '{"jsonrpc": "2.0", "id": 2, "method": "tools/list", "params": {'"$v"'}}'
mcp tools/call '{"jsonrpc": "2.0", "id": 3, "method": "tools/call",
  "params": {"name": "delete_order", "arguments": {"id": 1}, '"$v"'}}' delete_order
```

A call answers `"result": {"content": [{"type": "text", "text": "..."}], "isError": false}`,
with the route's answer as the text, and `"isError": true` when the tool failed.

### In a kept app

A kept app serves its own door, with an MCP SDK for its language, and names the path in
`llocal.json`: `"mcp": "/mcp"`. llocal lets nothing through to that path but an agent's
call. What a door does:

- It speaks MCP's Streamable HTTP transport with nothing kept between calls: each `POST` is
  answered by itself, with one JSON object (`Content-Type: application/json`), never a
  stream. In an SDK, that is its stateless mode with JSON responses.
- It answers protocol version 2026-07-28: `server/discover`, `tools/list` and `tools/call`,
  each request carrying its version. (The kit's door also answers `initialize`, for AI tools
  that still open with it.)
- Each tool has a `name`, a `description`, an `inputSchema` of type `object`, and
  `annotations.readOnlyHint`: true only for a tool that never writes.
- The person is in the headers llocal adds to every request ("Who is signed in"), and
  `X-LLocal-Agent` names their AI connection. A tool does what that person may do in the
  app, and no more.
- llocal can't see which routes a kept app's tools reach, so it checks the person against
  the door's own path, and a rule on one of the app's pages doesn't bind a tool: each tool
  checks who may, as its routes do.
- What an agent can put right is a result with `isError: true` and a sentence that says how.
  An answer is 32 KB at most.

## Linked apps, search and mail

llocal links ready-made apps that are made to work together, when a company has both. Each
calls the other's tools, through llocal, which checks every call. There is no key to keep.

```go
said, err := app.Link("crm").Call(r.Context(), r, "find_company", map[string]any{"domain": "acme.com"})
var refused *kit.Refused
switch {
case errors.As(err, &refused):
	http.Error(w, refused.Say, http.StatusConflict) // llocal's words, for the person
	return
case err != nil:
	http.Error(w, err.Error(), http.StatusBadGateway)
	return
case said.Failed:
	http.Error(w, "The CRM said: "+said.Text, http.StatusConflict)
	return
}
```

- `app.Links(ctx)` lists the linked apps, one of each slug: each one's `Slug`, `Name` and `Address`. It is empty
  where the app has no way to others, like a preview, so an app works without any.
- **With `r`, the call is made as the person** the app is serving, and does what they may do in
  the linked app. Make it while `r` is served, within a minute. The linked app sees them in
  `kit.CurrentUser(r)`, with `Via` the calling app's slug.
- **With `nil` in place of `r`, nobody is present**: a job tells the other app something. The
  linked app sees `kit.CurrentMachine(r)`, with the calling app's slug and the roles its own
  `llocal.json` gives that app in `link_roles`, and no `CurrentUser`. An app that names `link_roles`
  checks both in the routes of its tools:

  ```go
  if m := kit.CurrentMachine(r); m != nil && !m.Has("Reporter") {
  	http.Error(w, "A linked app may not do this.", http.StatusForbidden)
  	return
  }
  ```
- **`said.Text` is another app's words.** Read it as data; show it as text, never as markup.
- **Keep the cause on work left for later.** Two apps that react to each other could go on for
  good. Each call carries a cause, and llocal refuses one that is 8 deep. A route that leaves a
  job keeps `kit.Cause(r.Context())` with it, and the job calls with
  `kit.WithCause(ctx, cause)`.
- Calls are limited each minute, for a person and for an app, and a linked app may be asleep, so
  a call can take some seconds. Never make one inside a database transaction. One takes up to
  64 KB of arguments.
- With nobody present, both apps must be live, and the linked app not kept to a work network.
- A link lasts while both apps run the code their makers published. Once a changed version ran, or
  was previewed, an app has no links again; a fresh install has.

### Apps of the company's own

Any other app of the company, one people made or a changed copy, has no links. It may call one tool of an
app that opens it to such apps, like posting in a chat, once somebody there let it in:

```go
said, err := app.CallAt(ctx, "https://chat.acme.llocal.app", map[string]any{"channel": "#stock", "text": "12 left"})
```

- The first call asks to be let in, and until somebody does, each is a `*kit.Refused` that says so. Both
  apps must be live.
- An app that keeps its own server sends the same as JSON, `POST $LLOCAL_LINK/own/call` with `{"to": "https://chat.acme.llocal.app",
  "args": {...}}`, and gets `{"text", "failed"}`, or `{"error"}` with a status of 400 or more.
- What it sends and what is answered are each 64 KB of JSON at most. A longer answer is a refusal that says so, and the
  call was made all the same, so don't make it again.
- To be called back, it names where in `called_back`. The call is a `POST` with no person, answered in
  50 seconds. **Others reach that path too**, a signed-in person's browser for one, so answer only the app you
  expect, by its `ID`, or by `App` if it is ready-made. For a person `kit.CurrentMachine(r)` is nil:

  ```go
  if m := kit.CurrentMachine(r); m == nil || m.App != "chat" {
  	http.Error(w, "Only the chat calls this.", http.StatusForbidden)
  	return
  }
  ```

  An app that keeps its own server checks the `X-LLocal-Machine` token's signature, `aud` and `exp`, and its `app` or `id`.

**In llocal Chat**, an Admin lets it in under Alerts and bots, Your company's apps, and picks its channel. It says there what Slack's
`chat.postMessage` takes, or another method by its name in `method`, like `chat.update` or `views.open`. With `"called_back": "/hooks/chat"` it is
sent what is pressed under its messages, its forms, its commands and what mentions it, as Slack sends them:

```go
app.Post("/hooks/chat", func(w http.ResponseWriter, r *http.Request) {
	if m := kit.CurrentMachine(r); m == nil || m.App != "chat" {
		http.Error(w, "Only the chat calls this.", http.StatusForbidden)
		return
	}
	if r.PostFormValue("command") == "/stock" {
		fmt.Fprint(w, "12 left") // whoever asked sees this, and nobody else
		return
	}
	var in struct{ ResponseURL string `json:"response_url"` }
	if json.Unmarshal([]byte(r.PostFormValue("payload")), &in) == nil { // a button under its message
		app.CallAt(r.Context(), chat, map[string]any{"response_url": in.ResponseURL, "replace_original": true, "text": "40 ordered"})
	}
})
```

A mention comes as JSON, `{"event": {"type": "app_mention", "channel", "ts", "text"}}`: answer in its thread with `channel` and `"thread_ts": ts`.

**In the app that is called**, `"own_apps": "post_message"` names the tool, on any route.

- `app.OwnApps(ctx)` lists those that asked: `ID`, `Name`, `Address` and `State`, which is `asked`, `in` or `out`. llocal
  asks nobody, so show them on a page to whoever decides, **with the address**: anyone names an app as they like.
- `app.LetIn(ctx, r, id, true)` lets one in, in the request of the person who says so, once the app checked that they may.
  It is theirs alone to say: their AI agent's request, or another app's for them, is refused. `false` ends it, with nobody needed. It also ends, for good, when either app is deleted, suspended or
  moved to another company.
- In the tool's route, `kit.CurrentMachine(r)` has the caller's `ID` and `Address`. `App` is `""` and it holds no role, even if it is
  called `crm`, so what a linked app may do isn't open to it. Check there what this caller may do, like which channel it posts in.
- `app.CallBack(ctx, link.Back{App: id, Path: "/hooks/chat", Type: "application/json", Body: body})` calls one that was let in, with headers that start
  with `X-` if it needs any, like a signature, while `llocal.json` names `own_apps`. The answer is that app's words.
- Behind `llocal-dev` it is the same, for apps each behind an `llocal-dev` of its own: call one at its address, like
  `http://localhost:8000`. An app's `ID` there is its `-slug`. Behind `llocal-serve` there is no company, and each of these is `kit.NotHere`.

**Search.** An app with a tool named `search` on a `GET` is searched from the person's other
apps, as the person. It takes `q` and `limit`, and answers a list, best first:

```json
[{"title": "Acme", "address": "/companies/7", "kind": "Company", "line": "Denver, 3 open deals"}]
```

`address` is a page of the app; one that leads elsewhere is dropped. Words past 200 characters are
cut. An app's front end asks these two, which llocal answers only to a ready-made app that never
ran changed code, since they tell of other apps; any other gets 403, and shows no switch and no
search across apps:

- `GET /_llocal/apps`: the person's apps here, `[{"slug", "name", "address", "icon", "here"}]`.
  `here` marks the one asked, `icon` is a path on this app's address or `""`, and `slug` is `""`
  for an app that isn't ready-made.
- `GET /_llocal/search?q=acme&limit=5`: each other app that can be searched, the same and
  `"results"`, a list as above with whole addresses. Each has two seconds; `"failed": true` marks
  one that didn't answer, and `"asleep": true` one that wasn't asked. `&app=<name>` wakes that
  one and asks it alone. An app that isn't ready-made is asked only once the person has opened it.
  Ask on Enter or after a pause, not at each key.

**Cards.** A link to a page of any app here, ready-made or not, shows as a card where it is
pasted in another, once the app has a tool named `cards` on a `GET`. It takes `addresses`, up to
20 pages of the app, and answers a list just as long: each page's card as the person may see it,
or `null` (`link` is `llocal.app/kit/link`):

```go
app.Get("/api/cards", func(w http.ResponseWriter, r *http.Request) {
	cards := []*link.Card{}
	for _, address := range r.URL.Query()["addresses"] {
		cards = append(cards, orderCard(r, strings.TrimPrefix(address, app.URL+"/orders/")))
	}
	kit.JSON(w, http.StatusOK, cards)
})
app.Tool("GET /api/cards", kit.Tool{Name: "cards", Description: "What links to orders show, in the same order: a card, or null.",
	Input: struct {
		Addresses []string `json:"addresses" jsonschema:"the orders' addresses"`
	}{}})
```

```json
[{"address": "/orders/7", "kind": "Order", "title": "40 chairs for Acme", "status": "Packed", "tone": "progress",
  "whose": {"id": "u_1", "name": "Maya"}, "facts": [["Due", "14 Jan"]]}, null]
```

`tone` is `todo`, `progress`, `done`, `out` or `dropped`. There may be a `key` people know it by, like
`PAY-12`, five `facts`, and three `acts`: `{"tool", "title", "args", "asks"}`, tools of the app the person
may use on it now, shown only in an app linked to it. An app that isn't ready-made is asked only
once the person has opened it, and one that sleeps is woken.

**What else a ready-made app asks.** Its front end asks these as it asks `/_llocal/search`, and each
other app answers with its tool of that name, which only reads:

| `GET /_llocal/` | the tool takes | it answers |
|---|---|---|
| `cards?address=…&address=…` | `addresses` | a list of cards, as above |
| `talk?address=…` | `address` | the channels and threads about a page: `[{"address", "title", "kind", "people", "count", "at", "line"}]`, 20 at most, `kind` one of `channel`, `thread` or `direct` |
| `bell` | | the person's notices: `{"count", "notices": [{"id", "address", "title", "line", "at", "read"}]}`, `count` the unread, the newest 20 |
| `day` | | what waits for the person: `[{"address", "title", "line", "act"}]`, 5 at most |
| `person?id=…` | `id`, a llocal id | who somebody is there: `[{"line", "address"}]`, 2 at most |

- For `cards` the page gets one map, from each address to its card: `null` where the person has
  none to see, and no entry where the app didn't answer in time. The app's own pages are `null`,
  since it can ask itself, and so is an address past 2,000 characters.
- The rest answer as `/_llocal/search` does, with `"answer"` in place of `"results"`. They reach
  only ready-made apps that never ran changed code and list the person among their people, not
  one that is only open to anyone who signs up.
- The rest don't count as use. An app that is paused answers and goes back to its nap, and one
  that is fast asleep isn't started: it says `"asleep": true`. A sleeping app's cards start it.
- A person's pages may ask for cards 120 times a minute, and for each of the rest 30.

**Ringing.** So that no page asks `bell` on a timer, a ready-made app that never ran changed code says
who has a new notice, once it is saved: `app.Rang(ctx, person.ID)`, with as many ids as there are. On
each stream of events those people have open in their other ready-made apps llocal puts one event,
`event: rang` with `data: {}` and no id, and the page asks again:

```js
events.addEventListener("rang", () => askBell())
```

It carries no words. Someone who may not open the app that rang is left out, and rings within a second
go as one. An app that says `carries_notices` is also called, and woken, with their ids:
`app.OnRang(func(ctx context.Context, people []string) error { ... })`. Anywhere else `Rang` is
`kit.NotHere`, which an app goes on without.

**Mail.** `app.Mail(ctx, person.ID, "order-7", "Order 7 has shipped", "It left today. "+app.URL+"/orders/7")`
mails one of `app.People`, named by their llocal id, never by an address: someone at the app's
company, or who has opened the app. The text is plain
text: llocal puts it inside a message that says which app it is from, with a link that stops
that app's mail to them, and takes out a link that leads anywhere but the app, or holds more than
letters, digits and `-._~/?#&=+%,`. Messages with one
thread key (`"order-7"`) arrive as one thread. There is a limit a day for a person and for the
app, and an app whose mail people mark as spam sends none for a while. A `*kit.Refused` says in words why a message didn't go.

**On your computer.** Two apps, each behind its own `llocal-dev` with the same file of people,
are linked by naming each other: `llocal-dev -addr localhost:8000 -slug orders -link
crm=localhost:8001 -people people.json`, and the same the other way round. A message is kept in
`mail.jsonl` in the app's data folder, a JSON object a line, and sent nowhere. Alarms work there too;
`app.Rang` is `kit.NotHere`.

## SQLite in place of Postgres or MySQL

| was | becomes |
|-----|---------|
| `serial`, `bigserial`, `identity` | `INTEGER PRIMARY KEY` |
| `uuid` | `TEXT` (keep the existing values) |
| `timestamptz`, `timestamp`, `date` | `TEXT` in ISO 8601 UTC, like `2026-11-20T15:04:05Z` |
| `now()` | `strftime('%Y-%m-%dT%H:%M:%SZ', 'now')` |
| `boolean` | `INTEGER` 0 or 1 |
| `json`, `jsonb` | `TEXT` holding JSON (`json_extract` reads it) |
| `numeric(10,2)` for money | `INTEGER` cents |
| arrays | a child table, or `TEXT` holding a JSON array |
| enums | `TEXT` with `CHECK (status IN ('open', 'done'))` |
| `$1`, `:name` placeholders | `?` |
| `ILIKE` | `LIKE` (case-insensitive for ASCII) |
| `RETURNING` | `RETURNING` (works) |

## The data copy

llocal copies the old database's data in once, after the converted app first starts and its
migrations have made its tables. Nobody writes code for it and the app never connects to the
old database: llocal reads it with the address and read key the builder gave (used for the
copy, then thrown away), or from data files in the upload (`.csv`, one per table, or a
SQLite file).

- Every table and column keeps its name, and llocal copies rows by name, with the columns
  both have. So a column the new table requires (`NOT NULL` with no default) must be one the
  old table had; the checker's `data-copy` check tries it. A table nothing uses any more (an
  old login's sessions) still keeps its migration; the checker looks for every table the old
  database had.
- Values arrive as SQLite takes them: timestamps as ISO 8601 UTC text, booleans as 0 or 1,
  JSON and arrays as JSON text, numbers as they were.
- When a table or column changes its name or form, `db/import.sql` says how to fill it. llocal
  runs it in the app's database during the copy, with the old data attached as `old`, and
  copies by name only the tables it leaves empty. Supabase's sign-in users come as
  `old.auth_users` (`id`, `email`, `name`, `created_at`).

```sql
-- db/import.sql
INSERT INTO users (id, email, name) SELECT id, email, name FROM old.auth_users;
INSERT INTO orders (id, customer_id, total_cents)
  SELECT id, customer_id, CAST(round(total * 100) AS INTEGER) FROM old.orders;
```

llocal shows the builder each table's row count before and after. The copy can run again
until the app goes live, always into empty tables; after that llocal's database is the live
one.

## Before and after

### Supabase called from the browser (Vite + React)

Before: the browser talks to Supabase, and row-level security decides what each person sees.

```ts
// src/notes.ts
import { createClient } from '@supabase/supabase-js'
const supabase = createClient(import.meta.env.VITE_SUPABASE_URL, import.meta.env.VITE_SUPABASE_ANON_KEY)

export async function listNotes() {
  const { data, error } = await supabase.from('notes').select('*').order('created_at', { ascending: false })
  if (error) throw error
  return data
}

export const signIn = (email: string, password: string) => supabase.auth.signInWithPassword({ email, password })
```

```sql
create policy "own notes" on notes for select using (auth.uid() = user_id);
```

After: the browser calls the app's own server; the policy is a `WHERE` clause.

```ts
// src/notes.ts
export async function listNotes() {
  const res = await fetch('/api/notes')
  if (!res.ok) throw new Error(await res.text())
  return res.json()
}
```

```go
// main.go, beside package.json
app.Get("/api/notes", func(w http.ResponseWriter, r *http.Request) {
	me, err := userID(r, app.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Was the policy "own notes": people see only their own notes.
	rows, err := app.DB.QueryContext(r.Context(),
		`SELECT id, body, created_at FROM notes WHERE user_id = ? ORDER BY created_at DESC`, me)
	// scan rows, then kit.JSON(w, http.StatusOK, notes)
})
// The same route, for the person's AI agent (rule 12).
app.Tool("GET /api/notes", kit.Tool{Name: "list_notes", Title: "List notes",
	Description: "The person's own notes, newest first: each one's id, its text (body) and when it was written."})
```

```sql
-- db/migrations/001_init.sql
CREATE TABLE users (id TEXT PRIMARY KEY, email TEXT NOT NULL, name TEXT NOT NULL DEFAULT '', llocal_id TEXT UNIQUE);
CREATE TABLE notes (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES users (id),
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))
);
```

```json
{ "shape": "standard", "base": "go", "install": "npm ci", "build": "npm run build && go build -o server .",
  "start": "./server", "port": 8080, "static": "dist" }
```

Also: delete the login and sign-up pages and `@supabase/supabase-js`, drop
`VITE_SUPABASE_URL` and `VITE_SUPABASE_ANON_KEY`, and show the name from `/_llocal/me`.
Supabase's `auth.users` becomes the app's `users` table (id and email), so old rows keep
their owner. Supabase Storage files move under `$LLOCAL_DATA/files`.

### Express with Postgres

Before:

```js
const pool = new Pool({ connectionString: process.env.DATABASE_URL })
app.use(session({ secret: process.env.SESSION_SECRET }))
app.use(passport.session())

app.get('/api/jobs', requireLogin, async (req, res) => {
  const { rows } = await pool.query('SELECT * FROM jobs WHERE assigned_to = $1 ORDER BY due_at', [req.user.id])
  res.json(rows)
})

app.listen(3000)
```

After, ported to the kit:

```go
app.Get("/api/jobs", func(w http.ResponseWriter, r *http.Request) {
	me, err := userID(r, app.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	rows, err := app.DB.QueryContext(r.Context(),
		`SELECT id, title, due_at FROM jobs WHERE assigned_to = ? ORDER BY due_at`, me)
	// scan rows, then kit.JSON(w, http.StatusOK, jobs)
})
```

Passport, sessions, `SESSION_SECRET`, the login routes and `DATABASE_URL` go. The tables
become SQLite migrations (see the table above).

If the server is too big to port, keep it: swap `pg` for `better-sqlite3` opened at
`process.env.LLOCAL_DATA + '/app.db'`, take the person from `X-LLocal-User-Id` in place
of `req.user`, listen with `app.listen(process.env.PORT, '0.0.0.0')`, and use:

```json
{ "shape": "kept", "base": "node", "install": "npm ci", "start": "node server.js", "port": 3000,
  "migrate": "node migrate.js" }
```

### Flask with SQLAlchemy

Before:

```python
app.config["SQLALCHEMY_DATABASE_URI"] = os.environ["DATABASE_URL"]
login_manager = LoginManager(app)

@app.route("/orders")
@login_required
def orders():
    return render_template("orders.html", orders=Order.query.filter_by(owner_id=current_user.id).all())

if __name__ == "__main__":
    app.run(port=5000)
```

After, kept (Flask stays, the data moves):

```python
app.config["SQLALCHEMY_DATABASE_URI"] = "sqlite:///" + os.environ["LLOCAL_DATA"] + "/app.db"

def me():
    """The app's own User for the person llocal signed in (linked by email the first time)."""
    llocal_id = request.headers["X-LLocal-User-Id"]
    user = User.query.filter_by(llocal_id=llocal_id).first()
    if user is None:
        email = request.headers["X-LLocal-User-Email"]
        user = User.query.filter(func.lower(User.email) == email.lower(), User.llocal_id.is_(None)).first() or User(email=email)
        user.llocal_id = llocal_id
        db.session.add(user)
        db.session.commit()
    return user

@app.route("/orders")
def orders():
    return render_template("orders.html", orders=Order.query.filter_by(owner_id=me().id).all())
```

```json
{ "shape": "kept", "base": "python", "install": "pip install -r requirements.txt gunicorn",
  "migrate": "flask db upgrade", "start": "gunicorn -b 0.0.0.0:$PORT app:app", "port": 8000 }
```

Flask-Login, the login and register views and templates, and `DATABASE_URL` go. Uploads
save under `os.environ["LLOCAL_DATA"] + "/files"`. A small Flask app with a handful of
routes is better ported to the kit, the same way as Express above.

### Next.js API routes with Prisma

Before:

```ts
// pages/api/tasks.ts
export default async function handler(req, res) {
  const session = await getServerSession(req, res, authOptions)
  if (!session) return res.status(401).end()
  res.json(await prisma.task.findMany({ where: { ownerId: session.user.id } }))
}
```

After, standard: the pages become a static export and the API routes move to Go at the
same paths.

```js
// next.config.js
module.exports = { output: 'export' }
```

```go
app.Get("/api/tasks", func(w http.ResponseWriter, r *http.Request) {
	me, err := userID(r, app.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	rows, err := app.DB.QueryContext(r.Context(), `SELECT id, title, done FROM tasks WHERE owner_id = ?`, me)
	// scan rows, then kit.JSON(w, http.StatusOK, tasks)
})
```

```json
{ "shape": "standard", "base": "go", "install": "npm ci", "build": "npx next build && go build -o server .",
  "start": "./server", "port": 8080, "static": "out" }
```

To write the first migration, set the Prisma datasource to `provider = "sqlite"` and run
`npx prisma migrate diff --from-empty --to-schema-datamodel prisma/schema.prisma --script > db/migrations/001_init.sql`,
then remove Prisma. NextAuth and its pages go. `next/font` works in a static export.

If the app needs a Node server (server-side rendering, middleware, server actions), keep
it: Prisma `provider = "sqlite"`, start with
`DATABASE_URL=file:$LLOCAL_DATA/app.db npx next start -p $PORT -H 0.0.0.0`, migrate with
`DATABASE_URL=file:$LLOCAL_DATA/app.db npx prisma migrate deploy`, and list `.next/cache`
under `persistent`.

## The survey

Before converting, describe the project as it is in `survey.json`: its framework, pages and
server routes, its databases and their tables, its login, the outside services it uses and the
settings it reads (names only, never values). `llocal-survey` writes it by rules, and `-plan`
prints, in plain words, what is left before the app fits this shape (`left`: each thing's
`kind`, like `login`, `database` or `server`, and a sentence; empty when it fits), what llocal
will change and what it needs. An agent may correct or fill the same file; its schema is
`kit/survey/survey.schema.json`. The checker reads its pages, routes, database hosts and tables.

```bash
go run llocal.app/kit/cmd/llocal-survey@latest . > survey.json
go run llocal.app/kit/cmd/llocal-survey@latest -plan .
```

A server route the person agreed should go stays in `survey.json`, with `"removed"` set to
why, so `llocal-check` on the person's computer doesn't expect it. llocal's own check reads
llocal's survey of the newest upload instead: once the converted app is uploaded, that lists
only the routes it has.

## Check it

```bash
go run llocal.app/kit/cmd/llocal-check@latest -survey survey.json .
```

It copies what llocal would take in (the files git would commit, without installed packages
or build output), installs and builds the copy afresh with the settings llocal's build uses,
runs the app the way llocal will, and prints one line per check. The fresh install and build
take minutes. Every `FAIL` line says what is wrong and what to do. llocal runs the same
checker on every version of an app with a server before it starts, and after two failed
checks llocal offers its own AI's conversion, for the prompts it names.

`-built` checks the folder as it is, with no copy, install or build: quicker for checking
again how an app you have just built runs, but it can pass what llocal's build fails. The
last check before an upload is always without `-built`.

| check | passes when |
|-------|-------------|
| `upload` | what llocal would take in is only files and folders. A committed link fails: put the file itself there |
| `recipe` | `llocal.json` follows the rules above |
| `install`, `build` | the commands finish |
| `links` | each link the build leaves points, by a relative path, at something inside the app, which llocal turns into a copy. A link by an absolute path, out of the app, to nothing or round in a circle fails: remove it, put the file itself there, or have the build make what it points to |
| `old-database` | no file mentions the old database's host (from the survey) |
| `static` | a static app's folder has `index.html` |
| `login` | a standard app's front end has no password field |
| `migrate` | the migrate command works on an empty database |
| `start` | the app answers its health check on `$PORT` on all interfaces within a minute, as a real start must (`/healthz` for kit apps, `/` otherwise) |
| `pages` | each page in the survey (or `/`) answers below 400 |
| `routes` | each server route in the survey answers below 500 and is still there: not a 405 to its own method, nor the kit's 404 for an address it has no route for (a route's own 404 for a record, like `/api/orders/1`, is what an empty database answers). The old login's routes, and routes marked `removed`, may be gone |
| `reads` | a standard app's pages and `GET` routes, requested a second time, write nothing to the database, not even a write that changes nothing |
| `tools` | the app's door answers (`/_mcp` in a standard app, the `mcp` path of a kept app that names one); each tool has a description and says what arguments it takes; and, in a standard app, each tool that reads, called for a person the app has never seen with something for every argument it needs, writes nothing and doesn't try to |
| `writes` | the app wrote nothing inside its own folder, outside `persistent` and `node_modules` |
| `tables` | every table in the survey exists in `$LLOCAL_DATA/app.db` |
| `data-copy` | a row of each old table, with the columns the survey read, goes into the new table of its name by column name, the way llocal's data copy works. Tables `db/import.sql` fills are left to it |

A `warn` line is something to put right that fails nothing: an app whose routes change
things and that has no tools gets one from `tools`.

It also prints the app's memory at idle (under gVisor, as on llocal, what the app frees when
it stops; elsewhere its resident memory), how long it took to start, and its size on disk as
llocal keeps it (without a standard app's `node_modules`, which only builds its front end).
Requests are sent signed in as a test person, the way llocal sends them: `GET` for pages, and
each route's method with the JSON body `{}`, which a route answers with 400 when it is missing
something, never 500. Each secret is passed from your environment if set, or a
placeholder. The checker needs macOS or Linux (on Windows, use WSL).

## Keep it in shape

Add this to the project's `CLAUDE.md` or `AGENTS.md`:

```markdown
## Hosting (llocal)

This app runs on llocal in its standard shape; keep it that way (llocal.app/agent.md).
- The server listens on $PORT on 0.0.0.0. Data lives only in SQLite at $LLOCAL_DATA/app.db
  and files under $LLOCAL_DATA/files.
- Schema changes are new numbered files in db/migrations. Never edit one that has run.
- No login code: llocal signs people in. Who is signed in: kit.CurrentUser(r) on the
  server, /_llocal/me in the browser. Key data on the llocal id, never on email.
- No people, invitations or roles screen: roles are "roles" in llocal.json, checked with
  kit.CurrentUser(r).Has; everyone who may open the app is app.People.
- A request that only reads never writes to the database: record a person on their first
  visit only.
- What a person can do in the app, their AI agent can do through a tool: a route that takes
  and answers JSON gets one (app.Tool), with a description for a model. A tool on a GET
  never writes.
- New secrets and build settings go in llocal.json by name, never in the code. The person
  pastes a secret's value on the app's Keys page, from the link llocal's request_keys
  gives; never ask for one.
- No timers in the server: scheduled work is a route behind app.Scheduled plus a
  "schedules" entry, and a time the app works out itself an alarm (app.WakeAt).
- Before pushing, check it as llocal.app/agent.md says ("4. Check").
```

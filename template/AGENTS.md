# This app

A small app on llocal: an Angular front end, prerendered to plain files when it is built,
served by one Go server on llocal's kit (`llocal.app/kit`), with one SQLite file. llocal
signs people in, tells the app who they are and which of its roles they hold, and tells it
everyone who may open it. Keep it this shape, and make every screen
out of its design system: read DESIGN.md before you make or change a screen.

## Replacing the sample

The template's sample is a list of items, with a photo and files. A new app deletes it all:
`web/src/app/items.ts`, `item.ts` and `item-dialog.ts`; in `api.ts`, `Item`, `ItemDraft`,
`ItemFile` and every member of `Api` named for items (`items`, `itemFiles`, `addItem`..); the
item routes, handlers and tools in `api.go`; and `db/migrations/001_items.sql`, in place of
which it writes its own `001`. Nothing in `web/src/app/ui/` or `web/src/styles/` uses the sample: keep them all, with
`ui/gallery.ts`. Then it sets `appName` and `nav` in `app.ts`, `<title>` in `index.html`, and
the routes in `app.routes.ts`.

## Where things go

- `api.go`: every endpoint (`app.Get`, `app.Post`, `app.Put`, `app.Patch`, `app.Delete`), and
  the only file that registers one, under `/api/`. The person is `kit.CurrentUser(r)` (`ID`,
  `Number`, `Email`, `Name`, `Groups`, `Owner`: the app's owner or a co-owner on llocal, and
  `Roles`, asked with `Has`): key data on `ID` or `Number`, never the email. It is nil with
  no one signed in, so every write is on `writes`, which answers 401 with a sentence, and 403
  to someone who isn't an Editor; a schedule's route,
  which nobody signed in calls, is on `app.With(app.Scheduled)` instead, which lets only
  llocal's timetable call it.
  Answer 400 with a sentence a person can read (the screen shows it as it is), 403 when the
  person may not, 404 when a record isn't there, and `http.Error(w, err.Error(), 500)` only
  when something failed. After a write, `live.publish("<kinds>", ..)` names every kind it
  changed; every open page reads them again. `live.go` and `main.go`: leave them as they are.
- `tools`, in `api.go`: what a person can do in the app, their AI agent can do through a
  tool. Every route that takes and answers JSON gets one, beside the sample's:
  `app.Tool("PATCH /api/items/{id}", kit.Tool{Name, Title, Description, Input})`. A tool is
  its route, called as the person the agent works for, so it needs no checks of its own: what
  the route checks, answers and refuses is what the tool does. Its arguments are `Input`'s
  fields, by their `json` names, each with a `jsonschema:".."` tag that says what it is: the
  path's `{id}` is one of them (the sample's `byID`), the rest are the query of a `GET` or a
  `DELETE` and the JSON body of anything else. Name it `<verb>_<thing>`: `list_items`,
  `add_item`, `change_item`, `delete_item`. Its `Description` is for a model that has never
  seen the app: what it does, what it answers, and which tool gives the ids it takes. A tool
  on a `GET` reads: an agent may run it without asking, so it never writes (the kit refuses
  a write to the database made with `r.Context()`). Its answer may be 32 KB at most, so every list takes a `?q=` or another argument
  that narrows it, as `listItems` does, which a screen leaves out. No tool for a route that
  sends or takes a file, or for `/api/events`; and never one for something the screens can't
  do.
- `db/migrations/`: each change to the tables is a new numbered file
  (`002_add_due_date.sql`). Never edit one that exists: the app's database has run it and
  keeps its data. A column a migration adds to a table that has rows needs a default.
- `web/src/app/api.ts` mirrors `api.go`. Each kind of record has a read (an `httpResource`
  named for the kind, in `listen`), its list (a `computed`: the records once loaded, less
  those deleted a moment ago), and add, update and remove members, as the sample's items do.
  A write reloads the read it changed. Read a resource's `value()` only after `hasValue()`:
  while the read has failed, `value()` throws. Screens call `Api`, never `HttpClient`.
- A screen is a standalone component in its own file in `web/src/app/`, lazy-loaded from
  `app.routes.ts` with a `title`, its template inline. A dialog two screens share is a
  component of its own (`item-dialog.ts`). State in signals and `computed`, `inject()`,
  `input()`, `@if` and `@for`; services are `@Service()`; no NgModules, no zone.js.
- `web/src/styles/` and `web/src/app/ui/` are the design system: use them, don't change them.
  The app's one colour is `--accent` in `web/src/styles.css`. An app is light; one asked for in
  dark sets `data-look` (DESIGN.md, "Light and dark"). `llocal.json`: change it only
  to name a secret, a schedule or the app's roles. Keep `LLOCAL-KIT-LICENSE`.

## Records and their values

- Each kind of record has one table and one `GET /api/<kinds>` that answers all of them. A
  record that can't exist without another keeps its id: `client_id INTEGER NOT NULL
  REFERENCES clients(id) ON DELETE CASCADE`; one that only points at another (a request's
  contractor) has it nullable, `ON DELETE SET NULL` (the kit turns foreign keys on). A read of
  records is never nested (`/api/clients/{id}/dogs`) and never joins: a screen finds a parent in
  the parent's list. Only a file has an address under its record's: `/api/items/{id}/photo`.
- A record each person has one of under another ("my reading" of a book) is unique on both:
  `UNIQUE (book_id, user_id)`, written by `PUT /api/<kinds>` with `INSERT .. ON CONFLICT
  (book_id, user_id) DO UPDATE`; a screen finds its own with `api.myId()`. A one-of-a-kind
  record (the next meeting, the settings) is a one-row table, `id INTEGER PRIMARY KEY CHECK
  (id = 1)`, its row inserted by the migration, with `GET` and `PUT /api/<thing>`.
- Store each kind of value one way:

| The value | Its column | In api.ts | In a form's draft, and its control |
|---|---|---|---|
| A text | `TEXT NOT NULL DEFAULT ''` | `string` | `string`; an input, or a textarea |
| Money | `REAL`, dollars; api.go rounds: `math.Round(v*100) / 100` | `number` | `number \| null`; `type="number" step="0.01"` |
| A count changed one or two at a time | `INTEGER NOT NULL DEFAULT 0` | `number` | `number`; `ui-stepper` |
| A number typed (a page, a mileage) | `INTEGER` | `number` | `number \| null`; `type="number" step="1"` |
| A measure | `REAL` | `number` | `number \| null`; `type="number" step="any"` |
| A number that may be left blank | the same, nullable (`*float64` in Go) | `number \| null` | `null` |
| A rating out of five | `INTEGER`, 1 to 5, nullable | `number \| null` | `string`, `''` for none; a select |
| A day | `TEXT`, `'2026-12-31'`, or `''` for none | `string` | `string`; `type="date"` |
| A time of day | `TEXT`, `'14:30'` (local, as chosen) | `string` | `string`; `type="time"` |
| A duration | `INTEGER`, whole minutes | `number` | `number \| null` |
| When the server did something | `TEXT`, UTC: `DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now'))` | `string` | none |
| Yes or no | `INTEGER NOT NULL DEFAULT 0` | `boolean` | `boolean`; a checkbox |
| One of a fixed few (a status, a level) | `TEXT` with a `CHECK (status IN (...))` | its type, once | `string`; a select |
| Several of a fixed few | `TEXT`, a JSON array | `string[]` | `string[]`; `ui-choices` |
| Another record | `INTEGER REFERENCES` | `number` | `string`, `''` for none; a select; send `Number(..)`, 0 for none, which api.go stores with `NULLIF(?, 0)` |
| A photo; one file (a receipt) | `TEXT NOT NULL DEFAULT ''`: the name `app.SaveFile` gave it | `string` | `FileValue`; `ui-upload`, `kind="file"` for a file |
| Any number of photos or files | a table of its own, as `item_files` | its own kind | none: each is sent as it is picked |

- A fixed list of choices is written once in each language: `export const services =
  ['Bath', 'Full groom'] as const` in api.ts, and a slice api.go checks with
  `slices.Contains`. It is a table only when people change it (then it has its own screen).
- Limits, the same in api.go and in the form: a name or title 1 to 200 characters; a short
  code or unit up to 50; a note up to 2,000; money and counts 0 to 1,000,000; a duration 1 to
  1,440 minutes.
- People and roles are llocal's. The app's roles are `roles` in `llocal.json`, each a
  `name`, a `title`, an `about` line, and at most one the `default`, which a person given
  none holds; the sample's are Editor (the default) and Viewer. Its owner gives them out on
  llocal, to people and groups, and owners hold every one. api.go checks
  `u.Has("Manager")` and answers 403 "Only a manager can ..". "Their own only": a person
  reads, edits and deletes the records they added (`WHERE user_id = ?`, with `u.Number`), and
  managers all of them. Everyone who may open the app is in the kit's `_user` table, visited
  or not: a record points at a person with `INTEGER REFERENCES _user(id)` and a read joins
  `_user` for the name; `app.People(ctx)` lists them to pick from, each with `Has`. A person
  who may no longer open the app keeps their row, with `gone_at` set; leave them out of
  pickers. Never a people table of the app's own, and never a screen to invite or remove
  people or to give out roles.

## The design, in short

DESIGN.md has the rest, with the code for each pattern. Its rules:

1. **One colour.** The app's colour is `--accent` in `styles.css`; nothing else sets a
   colour. Any rule an app adds uses the variables, never a colour, size, font, shadow or
   corner of its own.
2. **One filled button a view.** `.btn.primary` is the page head's action, or, while a list
   is empty, the empty state's; in a dialog or a page form, the last button of its footer.
3. **The main button is last and on the right.** In a footer: Delete first, on the left;
   Cancel; then the main button. On a phone a dialog's Cancel is its close button.
4. **Every screen starts with a page head**: an `h1`, the screen's title; a lede (a list's
   says what is in it and its order, a record's who added it and when, a form page has none);
   at most one primary action.
5. **Everything that loads has four states**: loading (`ui-skeleton`), failed
   (`ui-problem`), empty (`ui-empty`), and the records.
6. **Phones first.** Every screen works at 390px and 1280px wide, with nothing only on hover
   and everything a person taps 44px or more.
7. **Few words.** Sentence case, short labels, buttons that say what they do, errors that
   say what to do next. Days, times, numbers and money only through the pipes.
8. **Accessible.** Every control has a label; icons sit beside words; headings go in order;
   a button is a `<button>`, a link to a screen an `<a routerLink>`.

## Never

- A login, sign-up, password or session of its own. Sign out is a link to `/_llocal/logout`.
- A people screen, an invitation, or a screen for roles: llocal has them, for every app.
- Another database, or a file anywhere but `$LLOCAL_DATA`. A photo or file people add is
  stored by `app.SaveFile` and sent by `app.ServeFile` (DESIGN.md, "Photos and files").
- A Node server, rendering on a server while the app runs, or hydration: `"/"` is
  prerendered when the app is built, and llocal answers every path with that page.
- A secret in the code: name it under `secrets` in `llocal.json` and read it from the
  environment.
- A timer or background job in the server: llocal puts the app to sleep when nobody uses
  it. Scheduled work is a route on `app.With(app.Scheduled)` plus a `schedules` entry in
  `llocal.json`.
- A write in a request that only reads.
- A new dependency in `web/package.json` or the server, unless the app can't do without it.

## Run and check it

Angular needs Node 22.22.3 or 24.15 and later. On your own computer, give the server the kit
once first: `go mod tidy` (a copy of the kit's template, which has no `go.mod`, needs
`go mod init app && go get llocal.app/kit`). llocal's builds use their own copy of the kit.

```bash
(cd web && npm ci)
go run llocal.app/kit/cmd/llocal-dev@latest     # builds it, and serves it signed in as a test person (-people people.json: several, with roles)
go run llocal.app/kit/cmd/llocal-check@latest . # what llocal checks before each version starts
```

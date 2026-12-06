# llocal's kit

A small framework for the apps a team builds for itself: an inventory list, a job board, a
quote calculator. An app on the kit is one Go server, one SQLite file and a front end of
plain files. It has no login of its own: something in front of it signs people in and tells
it who they are.

The kit is what [llocal](https://llocal.app) hosts. Everything here also runs without llocal.

## One project, before and after

[fastapi/full-stack-fastapi-template](https://github.com/fastapi/full-stack-fastapi-template)
(MIT licence; not affiliated with llocal) is a React front end on a FastAPI server with
Postgres. llocal measured it as shipped, and again with its back end rewritten on the kit
by an AI agent (Claude Code, from llocal's public instructions) in about ten minutes: one
Go server and SQLite, the same front end.

| | as shipped (4 workers) | as shipped, 1 worker | rewritten on the kit |
|---|---|---|---|
| start to first good answer | 8,736 ms | 1,904 ms | 226 ms |
| memory at rest (RSS) | 599.7 MB, and Postgres 89.7 MB | 120.6 MB, and Postgres 89.5 MB | 16.0 MB |
| list of 50 items, 1 connection | 140 a second, median 6.7 ms | 139 a second, median 6.9 ms | 1,122 a second, median 0.8 ms |
| list of 50 items, 10 connections | 152 a second, median 62.8 ms | 192 a second, median 49.5 ms | 1,613 a second, median 5.7 ms |
| processor time per list request | 6.57 ms, and Postgres 0.90 ms | 5.21 ms, and Postgres 1.01 ms | 0.62 ms |
| processor time per new item | 6.14 ms, and Postgres 1.24 ms | 4.63 ms, and Postgres 1.34 ms | 0.90 ms |

Each app had one CPU and 512 MB of memory (and 512 MB of swap), in Docker on an Intel Mac.
Each figure is the median of three runs. Before you read anything into it:

- **The original's database had a processor of its own.** Postgres ran beside it on a
  second CPU; the rewrite did everything on one.
- **The rewrite was slower at the slow end for writes under load.** Creating items over 10
  connections, the slowest 1% took over 636 ms (the original: 96 ms), and over 50, 1,839 ms
  (601 ms); 8 of 64,913 creates failed with a server error, where the original had none. The
  app didn't log why. The likely causes: the rewritten server wrote to the database on every
  request, reads included, and the kit let writes poll SQLite's lock, which under load makes
  a few wait past its limit and fail. Measured again with kit v0.1.3, which queues writes in
  order: no request failed (0 of 53,903 creates over three runs, against 8 of 64,913), and
  the slowest 1% of creates took 35 ms over 10 connections (was 636 ms) and 359 ms over 50
  (was 1,839 ms). The price is the median: queued writers take turns, so over 50 connections
  the median create took 111 ms (was 1.8 ms) and the app made 403 a second (was 561). The
  checker now looks for a read that writes, but the version measured again still writes on
  every API request, an update that changes nothing, which v0.1.3 didn't catch (later
  versions do); and reads over 50 connections still have a slow 1% near 0.7 s, for a reason
  not yet found.
- **The agent removed features and asked about them.** Besides the login screens llocal
  replaces, it removed the admin screen for managing users and the superuser's view of
  everyone's items, and asked the person to confirm. Its new users table also couldn't take
  the old rows, which the checker now catches.
- The original's four workers share memory that RSS counts in each (by PSS, 495.9 MB). The
  original checks its own sign-in token against Postgres on each request; the rewrite checks
  a signed header. llocal's own servers, ARM machines that run apps under gVisor, give other
  figures (below).

The rewrite as llocal built and runs it (kit v0.1.3), on llocal's own server, under gVisor on
an ARM machine with one CPU for the app, taken differently from the figures above:

| on llocal's server | the rewrite |
|---|---|
| start to first good answer, by llocal's checker | 204 ms (226 ms on the Mac) |
| the page through llocal's sign-in gateway, 1 connection | 842 a second, median 1.1 ms |
| the page through llocal's sign-in gateway, 10 connections | 1,501 a second, median 4.5 ms |
| the page through llocal's sign-in gateway, 50 connections | 1,259 a second, median 38.8 ms |

That is one project, and nothing here is claimed for any other. The method, every figure
and their ranges are in [BENCHMARK.md](BENCHMARK.md).

## The shape

- **A static front end**, built to plain files (React, Vue, plain HTML, anything that builds
  to a folder). The server sends it, with `index.html` for any path that is not a file, so
  the front end's own router works.
- **One Go server** on the kit. Its routes live under `/api/`. It reads its settings from the
  environment and `llocal.json`, applies the database's migrations at start, and answers
  `/healthz`.
- **One SQLite file**, `$LLOCAL_DATA/app.db`, with uploaded files beside it in
  `$LLOCAL_DATA/files`. Tables are made by numbered `.sql` files in `db/migrations`.
  `app.SaveFile` and `app.ServeFile` take a person's photos and files in and send them back
  safely: the kind by the bytes, a size cap, names the server makes, photos shown and
  everything else downloaded, and a file gone once no record names it.
- **No login screen, and no people of its own.** The kit checks a signed token on each
  request and hands the route the person: `kit.CurrentUser(r)`, with a stable id, email,
  name, groups, company and the roles they hold (`kit.CurrentUser(r).Has("Sales")`). An app
  declares its roles in `llocal.json`; whatever signs people in gives them out. `app.People`
  is everyone who may open the app, visited or not, kept in tables the kit owns that an
  app's rows point at.
- **Tools for AI agents.** `app.Tool` gives a route to people's AI agents as a tool: a name,
  a description and the arguments it takes. The kit serves them as MCP at `/_mcp`, each
  called as the person the agent works for, so a tool does what that person may do in the
  app and no more, and one that only reads is refused its writes to the database.
- **`llocal.json`** at the root says how to build and start it and what it needs: secrets by
  name, outside services, schedules, webhook paths, roles.

[STANDARD.md](STANDARD.md) is the whole of it, with the rules an app keeps and how to move an
existing app onto it (Supabase, Firebase, Postgres, Express, Flask, Next.js).

## Why it stays fast on little

- One process. There is no database server to run beside the app: SQLite is a file the
  server opens itself, so a query never crosses a network.
- The database runs in WAL mode, so reading never waits for writing, and writers queue for
  their turn instead of failing.
- No sign-in code, sessions or user tables to run: sign-in happens once, in front of every
  app.
- The front end is files. The server only answers the API.
- The server is one binary, and the SQLite driver is pure Go, so there is no C toolchain to
  build with and nothing else to install where it runs.
- No timers inside the server. Scheduled work is a route that something calls on a
  timetable, so an app nobody is using can be stopped and started again when someone is.

## Start an app

You need Go (1.24 or newer) and macOS, Linux or WSL.

```bash
git clone https://github.com/llocal-app/kit
cp -r kit/starter notes && cd notes
go mod init notes
go get llocal.app/kit
go run llocal.app/kit/cmd/llocal-dev
```

Open http://localhost:8000. The starter is a page of notes: `main.go` has its two routes and
a tool for each, `db/migrations/001_notes.sql` its table and `web/` its front end. Build
yours from there.
Keep `LLOCAL-KIT-LICENSE`, which covers the code that came from the kit; the rest of the app
is yours.

### Or start from the template

`template/` is a fuller start: an Angular front end prerendered when it is built, one Go
server with every endpoint in `api.go`, live updates between open pages, and a design system
(variables, building blocks and a few components, light and soft, for small work apps) with
a sample list to replace. llocal's AI builds new apps on it. Its `DESIGN.md` says which
building block to use for what, with the code, for people and AI agents alike; `AGENTS.md`
is the rest of its conventions. It needs Node 22.22.3 or 24.15 and later as well as Go.

```bash
cp -r kit/template inventory && cd inventory
go mod init inventory
go get llocal.app/kit
(cd web && npm ci)
go run llocal.app/kit/cmd/llocal-dev
```

Keep its `LLOCAL-KIT-LICENSE` too. Its typeface, Figtree, is under the SIL Open Font License
(`web/src/styles/fonts/OFL.txt`).

`llocal-dev` is for your own computer only. It builds and starts the app as `llocal.json`
says, sets `PORT`, `HOST`, `LLOCAL_URL`, `LLOCAL_DATA` and `LLOCAL_JWKS` (a key set of its
own), and puts a stand-in for sign-in in front of it at http://localhost:8000 that signs
every request in as one test person. `TZ` and the app's secrets come from your shell. Anyone
who can reach that address is that person, so it listens on this computer only. It serves
the app's tools at `/_mcp` as that person's AI agent, and prints the line that adds them to
Claude Code, so you can try the app from an AI tool as well as a browser.

```bash
go run llocal.app/kit/cmd/llocal-dev -name "Dana Ruiz" -email dana@example.com -groups finance -owner=false
```

The test person owns the app unless `-owner=false`, and holds `llocal.json`'s roles as the
app would be given them: every one for an owner, the default for anyone else. To try the
app as several people, give `-people` a JSON file of them, each a name, an email, and owner,
roles and groups as wanted, and switch between them at http://localhost:8000/_llocal/switch.
The app is told about them all, as `app.People`:

```json
[{"name": "Dana", "email": "dana@example.com", "owner": true},
 {"name": "Lee", "email": "lee@example.com", "roles": ["Sales"], "groups": ["Sales team"]}]
```

The app gets a free port of its own, so several apps can run side by side, each with its
own `-addr`. When the app stops, `llocal-dev` stops with it.

Its data stays between runs, in a folder named after the app's folder that `llocal-dev`
prints; `-data` picks another.

## Check it

```bash
go run llocal.app/kit/cmd/llocal-check .
```

The checker builds a fresh copy of what llocal would take in, runs it the way llocal does
and prints one line per check, each failure with what to do about it: it builds, keeps every
link inside the app, starts on `$PORT` on every interface, writes only under `$LLOCAL_DATA`,
makes its tables, has no login screen of its own, its pages and routes answer without
errors, and its tools are described and write nothing when they only read.

To bring an existing app, `go run llocal.app/kit/cmd/llocal-survey .` describes it (its
framework, pages, routes, database, login and the keys it reads, never their values), and
`-plan` says in plain words what is left before it fits the shape, and what has to change.

## Run it yourself

`llocal-serve` runs a kit app on your own computer or server, for one person: you. It is
llocal's sign-in at its smallest. In the app's folder:

```bash
go run llocal.app/kit/cmd/llocal-serve
```

It builds and starts the app as `llocal.json` says, and stands in front of it at
http://localhost:8370. With no password set it answers this machine only, and prints a link:
open it to sign in that browser. Being on the machine isn't enough, since another user, a
tunnel or a proxy on it could reach the same port. A link works once, within 15 minutes, and
`llocal-serve link` prints another whenever you need one, at the address the running
`llocal-serve` listens on.

On this machine without HTTPS, the browser keeps the session for `localhost`, whatever the
port, so another program serving pages on this machine, which the same browser visits, can
receive the session and use it as you. Use it that way only on a machine you alone use, and
put anything else behind HTTPS. To reach the app from anywhere else, set a password first:

```bash
go run llocal.app/kit/cmd/llocal-serve passwd
```

Then you sign in once in each browser, and the app sees you as its owner, holding every role
`llocal.json` declares. `llocal-serve` also:

- tells the app that you are everyone who may open it,
- calls `llocal.json`'s `schedules` on their timetable, signed as the app's `Scheduled`
  expects, in the time zone `TZ` names,
- opens `public_paths` to anyone, signed out, up to 600 reads and 60 other requests a minute
  from each address, as llocal does,
- opens `machine_paths` to a request with a key in `X-LLocal-Key`: `llocal-serve key`
  makes one, shown once,
- opens the app's tools at `/_mcp` to an AI agent with a token as `Authorization: Bearer`:
  `llocal-serve token` makes one, shown once, and prints the line that adds it to Claude Code,
- refuses anything another site started that would change something.

The app gets `HOST=127.0.0.1` and a port of its own, and must listen there: a kit app does.
An app that listens on every address could be reached around `llocal-serve`, with no
sign-in, so once the app is up, and every minute after, `llocal-serve` tries the app's port
on this machine's other addresses and stops, saying so, if it answers. That covers the app's
own port only: an app that opens other ports is its owner's to keep closed.

Its config and the app's data live under one folder: `llocal-serve/<the app's folder name>`
in your config folder, or `-dir`, with the config in `config/` and the app's data in
`app/data/`, apart. The config holds the password's hash, the keys' and tokens' hashes and
the key it signs with, and only you may read it: `llocal-serve` won't start if others can.
`llocal-serve forget <name>` removes a key or token, and `llocal-serve set <setting> <value>`
sets `name`, `email`, `url`, `proxy` or `plain_http`. The app's secrets come from the
environment `llocal-serve` runs in.

`llocal-serve` does no HTTPS itself. On a server, put it behind a proxy that does, tell it
the address people use and name the proxy, whose `X-Forwarded-For` and `X-Forwarded-Proto`
it then believes (nobody else's):

```bash
go run llocal.app/kit/cmd/llocal-serve set url https://notes.example.com
go run llocal.app/kit/cmd/llocal-serve set proxy 127.0.0.1
go run llocal.app/kit/cmd/llocal-serve -addr 127.0.0.1:8370
```

The proxy must set both headers itself, replacing whatever the visitor sent. [Caddy](https://caddyserver.com)
does that by default:

```
notes.example.com {
	reverse_proxy 127.0.0.1:8370
}
```

In nginx:

```
map $http_upgrade $connection_upgrade {
	default upgrade;
	''      close;
}

server {
	# listen 443 ssl, server_name and the certificate, as for any site
	location / {
		proxy_pass http://127.0.0.1:8370;
		proxy_set_header Host $host;
		proxy_set_header X-Forwarded-For $remote_addr;
		proxy_set_header X-Forwarded-Proto $scheme;
		# WebSockets
		proxy_http_version 1.1;
		proxy_set_header Upgrade $http_upgrade;
		proxy_set_header Connection $connection_upgrade;
		# live updates (server-sent events) as they happen, kept open
		proxy_buffering off;
		proxy_read_timeout 1h;
	}
}
```

From any machine but its own, it takes the password only over HTTPS. On a network you trust,
`llocal-serve set plain_http true` allows plain HTTP; anyone else on that network can then
read the password and the session as they pass, and sign in as you.

After a few wrong passwords, each try waits longer than the last, counted for each address,
and strangers' tries are also counted all together, so many addresses can't guess faster
than one. That shared count could let a stranger keep a new browser waiting, but never one
that has signed in before: it keeps a device cookie, and its tries are counted on their own.
From a new browser during such an attack, open a link from `llocal-serve link`. A session
works only over the scheme it was made under (HTTPS or not), and ends after a week unused,
after 30 days whatever happens, when you sign out, when the password changes and when
`llocal-serve` restarts. A new password forgets every browser too.

Someone not signed in gets five minutes to send a request's body, and at most 32 MB; you,
signed in, have neither limit.

### With Docker

Copy `Dockerfile`, `Dockerfile.dockerignore` and `compose.yaml` from
[cmd/llocal-serve](cmd/llocal-serve) into the app's folder, then:

```bash
docker compose run --rm app llocal-serve passwd
docker compose up -d
```

The image builds the app and `llocal-serve` from the kit the app requires. The config and
the app's data are in one volume, at `/data`; the app's secrets go in `.env`, which, with
any other `.env*`, key or config file and `.git`, stays out of the image. Compose answers
this machine only, at http://localhost:8370, and won't start without a password.

Inside its container, every request seems to come from Docker's bridge, so `llocal-serve`
can't tell your browser from another machine. On your own computer, allow plain HTTP
(`docker compose run --rm app llocal-serve set plain_http true`); that is safe only while
compose publishes the port on 127.0.0.1, and the setting stays in the volume, so turn it off
before moving to a server. On a server, run the HTTPS proxy on the host and name as the
proxy the address requests reach the container from: the bridge's gateway, like
`172.18.0.1`, which `llocal-serve` logs when it refuses a sign-in over plain HTTP. Only
then is each visitor's own address used, for counting tries too.

### What it isn't

`llocal-serve` is for one person. People and their sign-in, groups and who holds which role,
a company's own sign-in (OpenID Connect, SAML), directory sync, company verification,
backups, updates, sleeping when nobody uses the app, and a sandbox around it are not here.
That is what llocal does.

### Behind your own proxy

To put something else in front of the app, start it with:

| setting | what it is |
|---------|-----------|
| `PORT`, `HOST` | where it listens, like `8080` and `127.0.0.1` |
| `LLOCAL_URL` | its public address, like `https://notes.example.com` |
| `LLOCAL_DATA` | the folder for its database and files |
| `LLOCAL_JWKS` | the public keys it trusts to say who is signed in |
| `TZ` | its time zone, like `America/Denver` |
| each name in `secrets` | that secret's value |

The kit trusts a request's person only from the `X-LLocal-Identity` header: a token signed
with Ed25519 by a key in `LLOCAL_JWKS`, made for the app's host name, with an expiry
([identity](identity/identity.go) has the format, and `identity.Sign` makes one). A request
without it reaches the app with nobody signed in. So what stands in front must remove any
`X-LLocal-*` header a visitor sends, add the token for the person, let nothing reach `/_mcp`
but a call for a person's AI agent (whose token names the agent), answer `/_llocal/me` and
`/_llocal/logout`, and send the app everyone who may open it, signed, in a `POST` to
`/_llocal/people`, as [llocal-serve](cmd/llocal-serve) does. An app that keeps its own server
instead of the kit's reads the plain headers `X-LLocal-User-Id`, `X-LLocal-User-Email`,
`X-LLocal-User-Name`, `X-LLocal-Groups` and `X-LLocal-Roles`, which are set the same way.

## On llocal

llocal hosts apps in this shape at an address like `inventory.acme.llocal.app`, with sign-in
in front: people sign in before they reach the app, and the app is told who they are, the
roles they hold, and everyone who may open it. Its owners choose who can open it (chosen
people, groups, or everyone at the company) and who holds which role. The
company's IT sees every app, who owns it, who can open it and the audit log, in one place.
See [llocal.app](https://llocal.app).

## For AI agents

[STANDARD.md](STANDARD.md) is written for the agent doing the work, and
[agent/](agent) has what each AI tool is given: the steps to host on llocal, a Claude Code
plugin, a Cursor rule and an `AGENTS.md` snippet. In Claude Code:

```bash
claude plugin marketplace add llocal-app/kit
claude plugin install llocal@llocal
```

## Versions

Each version is a tag, like `v0.1.0`. `go get llocal.app/kit@latest` takes the newest;
`go get llocal.app/kit@v0.1.0` a given one.

## License

MIT, Copyright (c) 2026 Genfit LLC. See [LICENSE](LICENSE).

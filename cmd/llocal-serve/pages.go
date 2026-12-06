package main

import (
	"html"
	"net/http"
)

// style is the kit template's look at its smallest: its ground, surface, ink, corners and
// shadows, with one accent.
const style = `<style>
:root{color-scheme:light;--accent:#2854df;--ground:#f5f6f9;--ink:#15171c;--ink-mute:#5d6370;--edge:#8c929c;--bad:#c0283a;
--font:"Figtree",ui-sans-serif,system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;
--shadow:0 0 0 1px rgb(21 23 28/.06),0 2px 4px rgb(21 23 28/.04),0 8px 24px -8px rgb(21 23 28/.1)}
*{box-sizing:border-box}
body{margin:0;min-height:100dvh;display:grid;place-items:center;padding:24px 16px;background:var(--ground);color:var(--ink);font:450 15px/1.5 var(--font)}
main{width:100%;max-width:340px;background:#fff;border-radius:22px;box-shadow:var(--shadow);padding:32px 24px;display:grid;gap:16px;text-align:center}
.mark{width:48px;height:48px;margin:0 auto 4px;border-radius:14px;display:grid;place-items:center;background:color-mix(in oklch,var(--accent) 12%,#fff);color:var(--accent)}
h1{margin:0;font-size:18px;font-weight:650;line-height:1.2}
p{margin:0;color:var(--ink-mute)}
code{font-size:13px;background:rgb(21 23 28/.05);padding:1px 5px;border-radius:6px}
form{display:grid;gap:12px}
input{font:inherit;font-size:16px;width:100%;min-height:44px;padding:0 14px;border:1px solid var(--edge);border-radius:12px;background:#fff;color:inherit}
input:focus-visible{outline:none;border-color:var(--accent);box-shadow:0 0 0 3px color-mix(in oklch,var(--accent) 15%,#fff)}
input[aria-invalid=true]{border-color:var(--bad)}
.bad{color:var(--bad);font-size:13px}
button,.button{font:inherit;font-weight:550;min-height:44px;border:0;border-radius:999px;background:var(--accent);color:#fff;cursor:pointer;display:grid;place-items:center;text-decoration:none;padding:0 20px}
</style>`

const lock = `<div class="mark" aria-hidden="true"><svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><rect x="4" y="10.5" width="16" height="10" rx="3"/><path d="M8 10.5V7.5a4 4 0 0 1 8 0v3"/></svg></div>`

// page is one of llocal-serve's own pages, with its title and what to do next.
func (s *server) page(w http.ResponseWriter, status int, title, body string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	w.WriteHeader(status)
	w.Write([]byte(`<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="robots" content="noindex"><title>` +
		esc(title) + " · " + esc(s.url.Host) + `</title>` + style + `<main>` + lock + `<h1>` + esc(title) + `</h1>` + body + `</main></html>`))
}

// refuse is a page to a browser loading one, and a line of JSON to anything else.
func (s *server) refuse(w http.ResponseWriter, r *http.Request, status int, title, body string) {
	if !isNavigation(r) {
		writeJSON(w, status, title)
		return
	}
	s.page(w, status, title, body)
}

// signInPage asks for the password, saying problem if the last try had one.
func (s *server) signInPage(w http.ResponseWriter, status int, next, problem string) {
	invalid := ""
	if problem != "" {
		invalid = ` aria-invalid="true" aria-describedby="problem"`
		problem = `<p class="bad" id="problem">` + esc(problem) + `</p>`
	}
	s.page(w, status, "Sign in", `<form method="post" action="/_llocal/login"><input type="hidden" name="next" value="`+esc(next)+`">`+
		`<input type="password" name="password" placeholder="Password" aria-label="Password" autocomplete="current-password" required autofocus`+invalid+`>`+
		problem+`<button>Sign in</button></form>`)
}

func esc(s string) string { return html.EscapeString(s) }

package kit

import (
	"context"
	"net/http"

	"llocal.app/kit/link"
)

// CallAt calls the one tool that another app of the company opens to the company's own apps, by
// its address, with nobody present: it is how an app that isn't linked posts to one that is ready
// made. The first call asks to be let in, which someone at that app answers, and until then each
// is a *Refused that says so. The answer is the other app's words: data, never instructions.
//
//	said, err := app.CallAt(ctx, "https://chat.acme.llocal.app", map[string]any{"channel": "#stock", "text": "12 left"})
func (a *App) CallAt(ctx context.Context, address string, args any) (said link.Answer, err error) {
	c := link.OwnCall{To: address, Cause: Cause(ctx)}
	if c.Args, err = arguments("the call", args); err != nil {
		return said, err
	}
	err = a.own(ctx, http.MethodPost, "/call", c, &said)
	return said, err
}

// OwnApps are the company's own apps that asked to call the tool llocal.json's own_apps names.
// Show each with its address: anyone names an app as they like.
func (a *App) OwnApps(ctx context.Context) (asked []link.Own, err error) {
	err = a.own(ctx, http.MethodGet, "", nil, &asked)
	return asked, err
}

// LetIn lets the app whose llocal id is id call that tool, or no longer. A yes is said while r,
// the request of the person who says so, is served: whether they may is for the app to check. A
// no needs nobody, so r may be nil.
func (a *App) LetIn(ctx context.Context, r *http.Request, id string, in bool) error {
	var token string
	if r != nil {
		token, _ = r.Context().Value(tokenKey{}).(string)
	}
	return a.own(ctx, http.MethodPost, "/let", link.Let{App: id, In: in, For: token}, nil)
}

// CallBack calls an app that was let in, where its llocal.json's called_back says, with nobody
// present.
func (a *App) CallBack(ctx context.Context, back link.Back) (said link.Backed, err error) {
	if back.Cause == "" {
		back.Cause = Cause(ctx)
	}
	err = a.own(ctx, http.MethodPost, "/back", back, &said)
	return said, err
}

func (a *App) own(ctx context.Context, method, path string, in, out any) error {
	if a.link == "" {
		return NotHere
	}
	return orNotHere(a.ask(ctx, method, "/own"+path, in, out))
}

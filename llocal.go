package kit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"llocal.app/kit/identity"
	"llocal.app/kit/link"
)

// NotHere is the error of WakeAt and Rang where nothing does it for the app: in a preview, under
// llocal-check, or, for Rang, behind llocal-serve and llocal-dev, or once the app was changed.
var NotHere = errors.New("llocal doesn't do this for the app here")

// WakeAt has llocal call the app (OnAlarm) in the minute of at or the one after, never before at,
// asleep or not, in place of what it asked for by the same name before. The zero time takes it
// back. An app keeps what is due in its own database and sets one alarm, for the next of it:
// after each change, and when it starts.
//
//	err := app.WakeAt(ctx, "reminders", next)
func (a *App) WakeAt(ctx context.Context, name string, at time.Time) error {
	w := link.Wake{Name: name}
	if !at.IsZero() {
		w.At = at.Format(time.RFC3339Nano)
	}
	return a.asks(ctx, "/wake", w)
}

// OnAlarm has f called with the names of the alarms that are due. An error from it has llocal
// call again, a few times over half an hour. f does what the app's own tables say is due, since
// a call may come late, or twice.
func (a *App) OnAlarm(f func(ctx context.Context, names []string) error) {
	hear(a, identity.AlarmPath, func(ctx context.Context, in link.Alarm) error { return f(ctx, in.Names) })
}

// Rang says that people, by their llocal ids, have a new notice in the app, for the pages they
// have open in their other ready-made apps to ask again. It carries no words.
func (a *App) Rang(ctx context.Context, people ...string) error {
	return a.asks(ctx, "/rang", link.Rang{People: people})
}

// OnRang has f called with the llocal ids of people who have a new notice in another ready-made
// app, once llocal.json says carries_notices.
func (a *App) OnRang(f func(ctx context.Context, people []string) error) {
	hear(a, identity.RangPath, func(ctx context.Context, in link.Rang) error { return f(ctx, in.People) })
}

func (a *App) asks(ctx context.Context, path string, in any) error {
	if a.link == "" {
		return NotHere
	}
	return orNotHere(a.ask(ctx, http.MethodPost, path, in, nil))
}

func orNotHere(err error) error {
	var no *Refused
	if errors.As(err, &no) && no.Status == http.StatusNotFound {
		return NotHere
	}
	return err
}

func hear[T any](a *App, path string, f func(ctx context.Context, in T) error) {
	a.With(a.Scheduled).Post(path, func(w http.ResponseWriter, r *http.Request) {
		var in T
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := f(r.Context(), in); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

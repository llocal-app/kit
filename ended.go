package kit

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"llocal.app/kit/identity"
)

// OnEnded has f told the sessions of the app's people (User.Session) that have ended: signed
// out, anywhere on llocal, ended for them, or run out. What the app keeps for one, like a
// browser it sends notifications to, goes then. A session may be named more than once: llocal
// says it again until f answers with no error. Ones that end while the app sleeps are told when
// it next runs.
func (a *App) OnEnded(f func(ctx context.Context, sessions []string) error) { a.onEnded = f }

func (a *App) ended(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != identity.EndedPath {
			next.ServeHTTP(w, r)
			return
		}
		err := identity.VerifySchedule(a.keys, r.Header.Get(identity.ScheduleHeader), a.audience, r.URL.Path, time.Now())
		if r.Method != http.MethodPost || err != nil {
			http.Error(w, "only llocal tells the app which sessions ended", http.StatusForbidden)
			return
		}
		var in struct {
			Sessions []string `json:"sessions"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if a.onEnded != nil {
			if err := a.onEnded(r.Context(), in.Sessions); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

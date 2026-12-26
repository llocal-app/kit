package alarms

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"llocal.app/kit"
	"llocal.app/kit/cmd/internal/run"
	"llocal.app/kit/cmd/internal/siblings"
	"llocal.app/kit/identity"
	"llocal.app/kit/link"
)

// An app that asks to be called is, once, at its time and not before, across a restart, by
// nobody but llocal; and it is told where nothing does what it asks.
func TestWhatAnAppAsksOfLlocal(t *testing.T) {
	t.Chdir(t.TempDir())
	os.WriteFile("llocal.json", []byte(`{"shape": "standard", "base": "go", "start": "./server", "port": 8080}`), 0o644)
	os.MkdirAll("db/migrations", 0o755)
	file := filepath.Join(t.TempDir(), "alarms.json")
	kept, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	pub, key, _ := ed25519.GenerateKey(nil)
	t.Setenv("PORT", "8080")
	t.Setenv("LLOCAL_URL", "https://chat.example.com")
	t.Setenv("LLOCAL_DATA", t.TempDir())
	t.Setenv("LLOCAL_JWKS", string(identity.Keys{"k": pub}.JWKS()))
	t.Setenv("LLOCAL_LINK", (&siblings.Door{Wake: kept.Set}).Listen())
	app := kit.New()
	t.Cleanup(func() { app.DB.Close() })
	ctx, noon := context.Background(), time.Now().Add(time.Hour).Truncate(time.Minute)
	var got []string
	var refuse error
	app.OnAlarm(func(ctx context.Context, names []string) error {
		got = append(got, fmt.Sprint(names))
		if names[0] == "again" {
			return app.WakeAt(ctx, "again", noon)
		}
		return refuse
	})
	app.OnRang(func(_ context.Context, people []string) error {
		got = append(got, fmt.Sprint("rang ", people))
		return nil
	})
	srv := httptest.NewServer(app)
	t.Cleanup(srv.Close)
	to, _ := url.Parse(srv.URL)
	at, _ := url.Parse(app.URL)
	call := func(due link.Alarm) error { return run.Call(to, at, identity.AlarmPath, "k", key, due) }
	ring := func(now time.Time, want string) {
		t.Helper()
		got = nil
		kept.ring(now, call)
		if s := strings.Join(got, ""); s != want {
			t.Fatalf("at noon %+v: called for %s, want %s", now.Sub(noon), s, want)
		}
	}
	set := func(name string, at time.Time) {
		t.Helper()
		if err := app.WakeAt(ctx, name, at); err != nil {
			t.Fatal(err)
		}
	}

	set("reminders", noon.Add(-time.Minute))
	set("reminders", noon)
	set("send later", noon.Add(-time.Millisecond))
	set("dropped", noon)
	set("dropped", time.Time{})
	restarted, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	kept.all = restarted.all
	ring(noon.Add(-time.Second), "")
	ring(noon, "[reminders send later]")
	ring(noon, "")

	set("again", noon)
	ring(noon, "[again]")
	ring(noon, "[again]")
	set("again", time.Time{})

	refuse = errors.New("not now")
	set("hard", noon)
	now := noon
	for try := range 6 {
		ring(now, "[hard]")
		if try < 5 {
			now = now.Add(time.Minute << try)
			ring(now.Add(-time.Second), "")
		}
	}
	ring(now.Add(time.Hour), "")

	got = nil
	if err := run.Call(to, at, identity.RangPath, "k", key, link.Rang{People: []string{"u_1"}}); err != nil || fmt.Sprint(got) != "[rang [u_1]]" {
		t.Errorf("a ring: %v %v", err, got)
	}
	_, other, _ := ed25519.GenerateKey(nil)
	elsewhere, _ := url.Parse("https://crm.example.com")
	res, err := http.Post(srv.URL+identity.AlarmPath, "application/json", strings.NewReader(`{"names":["x"]}`))
	if err != nil || res.StatusCode != http.StatusForbidden {
		t.Errorf("a call with no token: %v %v", res, err)
	}
	if run.Call(to, at, identity.AlarmPath, "k", other, link.Alarm{}) == nil || run.Call(to, elsewhere, identity.AlarmPath, "k", key, link.Alarm{}) == nil || len(got) != 1 {
		t.Errorf("a call that isn't llocal's to this app went through: %v", got)
	}

	var no *kit.Refused
	if err := app.WakeAt(ctx, "", noon); !errors.As(err, &no) || no.Status != http.StatusBadRequest {
		t.Errorf("an alarm with no name: %v", err)
	}
	if err := app.Rang(ctx, "u_1"); !errors.Is(err, kit.NotHere) {
		t.Errorf("a ring where nothing passes it on: %v", err)
	}
	os.Unsetenv("LLOCAL_LINK")
	alone := kit.New()
	defer alone.DB.Close()
	if err := alone.WakeAt(ctx, "x", noon); !errors.Is(err, kit.NotHere) {
		t.Errorf("an alarm in a copy with no door: %v", err)
	}
}

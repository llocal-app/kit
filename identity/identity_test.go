package identity

import (
	"crypto/ed25519"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestVerify(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	keys, err := ParseJWKS(Keys{"k1": pub}.JWKS())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	claims := Claims{Subject: "u_1", Audience: "inventory.acme.llocal.app", IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix(),
		Email: "dana@acme.com", Name: "Dana", Groups: []string{"finance"}, Company: "c_1", Owner: true, Agent: "Claude Code"}

	c, err := Verify(keys, Sign("k1", key, claims), "inventory.acme.llocal.app", now)
	if err != nil || c.Subject != "u_1" || c.Groups[0] != "finance" || c.Company != "c_1" || !c.Owner || c.Agent != "Claude Code" {
		t.Fatalf("valid token: %+v, %v", c, err)
	}

	good := Sign("k1", key, claims)
	parts := strings.Split(good, ".")
	for name, tc := range map[string]struct {
		token, aud string
		at         time.Time
		want       string
	}{
		"other app":    {good, "payroll.acme.llocal.app", now, "is for"},
		"expired":      {good, "inventory.acme.llocal.app", now.Add(time.Minute), "expired"},
		"unknown key":  {Sign("k2", key, claims), "inventory.acme.llocal.app", now, "unknown key"},
		"wrong signer": {Sign("k1", other, claims), "inventory.acme.llocal.app", now, "bad signature"},
		"alg none":     {b64.EncodeToString([]byte(`{"alg":"none","kid":"k1"}`)) + "." + parts[1] + ".", "inventory.acme.llocal.app", now, "not EdDSA"},
		"swapped body": {parts[0] + "." + strings.Split(Sign("k1", key, Claims{Subject: "u_2"}), ".")[1] + "." + parts[2], "inventory.acme.llocal.app", now, "bad signature"},
		"malformed":    {"abc", "inventory.acme.llocal.app", now, "malformed"},
	} {
		if _, err := Verify(keys, tc.token, tc.aud, tc.at); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// A schedule's token opens only its app's path, for a minute, and neither kind of token passes
// for the other.
func TestVerifySchedule(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	keys := Keys{"k1": pub}
	now := time.Unix(1_800_000_000, 0)
	nightly := Schedule{Audience: "inventory.acme.llocal.app", Path: "/api/tasks/nightly", IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}
	good := SignSchedule("k1", key, nightly)
	if err := VerifySchedule(keys, good, "inventory.acme.llocal.app", "/api/tasks/nightly", now); err != nil {
		t.Fatalf("valid token: %v", err)
	}

	person := Sign("k1", key, Claims{Subject: "u_1", Audience: "inventory.acme.llocal.app", Expires: now.Add(time.Minute).Unix()})
	for name, tc := range map[string]struct {
		token, aud, path string
		at               time.Time
		want             string
	}{
		"other app":    {good, "payroll.acme.llocal.app", "/api/tasks/nightly", now, "is for"},
		"other path":   {good, "inventory.acme.llocal.app", "/api/tasks/weekly", now, "is for /api/tasks/nightly"},
		"expired":      {good, "inventory.acme.llocal.app", "/api/tasks/nightly", now.Add(time.Minute), "expired"},
		"wrong signer": {SignSchedule("k1", other, nightly), "inventory.acme.llocal.app", "/api/tasks/nightly", now, "bad signature"},
		"a person's":   {person, "inventory.acme.llocal.app", "/api/tasks/nightly", now, "not a"},
		"none":         {"", "inventory.acme.llocal.app", "/api/tasks/nightly", now, "no token"},
	} {
		if err := VerifySchedule(keys, tc.token, tc.aud, tc.path, tc.at); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}

	if _, err := Verify(keys, good, "inventory.acme.llocal.app", now); err == nil || !strings.Contains(err.Error(), "not a") {
		t.Errorf("a schedule's token passed for a person: %v", err)
	}
	// Signed as a person's type, it still names nobody.
	parts := strings.Split(good, ".")
	asJWT := b64.EncodeToString([]byte(`{"alg":"EdDSA","kid":"k1","typ":"JWT"}`)) + "." + parts[1]
	asJWT += "." + b64.EncodeToString(ed25519.Sign(key, []byte(asJWT)))
	if _, err := Verify(keys, asJWT, "inventory.acme.llocal.app", now); err == nil || !strings.Contains(err.Error(), "no subject") {
		t.Errorf("a schedule's claims passed for a person: %v", err)
	}
}

func TestSet(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(nil)
	h := http.Header{}
	Set(h, "k", key, Claims{Subject: "u_1", Email: "dana@acme.com", Name: "Dana Ruiz", Groups: []string{"finance", "a,b"}})
	if h.Get(Header) == "" || h.Get("X-LLocal-User-Id") != "u_1" || h.Get("X-LLocal-User-Name") != "Dana%20Ruiz" ||
		h.Get("X-LLocal-Groups") != "finance,a%2Cb" || h.Values("X-LLocal-Owner") != nil || h.Values("X-LLocal-Agent") != nil {
		t.Errorf("headers = %v", h)
	}
	Set(h, "k", key, Claims{Subject: "u_1", Owner: true, Agent: "Claude Code"})
	if h.Get("X-LLocal-Owner") != "true" || h.Get("X-LLocal-Agent") != "Claude%20Code" {
		t.Errorf("an owner's agent: headers = %v", h)
	}
}

func TestParseJWKSRejects(t *testing.T) {
	for _, data := range []string{`{"keys":[]}`, `{"keys":[{"kty":"RSA","kid":"a","n":"x"}]}`, `{"keys":[{"kty":"OKP","crv":"Ed25519","x":"AAAA"}]}`, `nope`} {
		if _, err := ParseJWKS([]byte(data)); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
}

// The people call's token opens only its app, for the body it was signed for, and passes for
// neither of the other kinds.
func TestVerifyPeople(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	keys := Keys{"k1": pub}
	now := time.Unix(1_800_000_000, 0)
	body := []byte(`{"people":[]}`)
	good := SignPeople("k1", key, People{Audience: "inventory.acme.llocal.app", Digest: Digest(body), IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()})
	if err := VerifyPeople(keys, good, "inventory.acme.llocal.app", body, now); err != nil {
		t.Fatalf("valid token: %v", err)
	}
	schedule := SignSchedule("k1", key, Schedule{Audience: "inventory.acme.llocal.app", Path: PeoplePath, Expires: now.Add(time.Minute).Unix()})
	for name, tc := range map[string]struct {
		token, aud, body string
		at               time.Time
		want             string
	}{
		"other app":    {good, "payroll.acme.llocal.app", string(body), now, "is for"},
		"other body":   {good, "inventory.acme.llocal.app", `{"people":[{"id":"u_1"}]}`, now, "another body"},
		"expired":      {good, "inventory.acme.llocal.app", string(body), now.Add(time.Minute), "expired"},
		"a schedule's": {schedule, "inventory.acme.llocal.app", string(body), now, "not a"},
	} {
		if err := VerifyPeople(keys, tc.token, tc.aud, []byte(tc.body), tc.at); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	if _, err := Verify(keys, good, "inventory.acme.llocal.app", now); err == nil {
		t.Error("the people call's token passed for a person")
	}
}

func TestRoles(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	now := time.Unix(1_800_000_000, 0)
	c, err := Verify(Keys{"k": pub}, Sign("k", key, Claims{Subject: "u_1", Audience: "a", Expires: now.Add(time.Minute).Unix(), Roles: []string{"Sales", "Manager"}}), "a", now)
	if err != nil || strings.Join(c.Roles, ",") != "Sales,Manager" {
		t.Fatalf("roles = %v, %v", c.Roles, err)
	}
	if p := strings.Split(Sign("k", key, Claims{Subject: "u_1"}), ".")[1]; strings.Contains(string(must(b64.DecodeString(p))), "roles") {
		t.Error("a token for an app with no roles names roles")
	}
	h := http.Header{}
	Set(h, "k", key, Claims{Subject: "u_1", Roles: []string{"Sales", "Manager"}})
	if h.Get("X-LLocal-Roles") != "Sales,Manager" {
		t.Errorf("headers = %v", h)
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

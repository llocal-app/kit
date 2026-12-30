// Package identity is the X-LLocal-Identity token the gateway adds to every request it
// forwards to an app for a signed-in person, or for their AI agent, the X-LLocal-Schedule
// token it adds to each call it makes on the app's timetable, the X-LLocal-People token on its
// call that tells the app who may open it, and the X-LLocal-Machine token on a call from another
// app with nobody present: JWTs signed with Ed25519 (alg EdDSA), each of its own type,
// checked against the public keys the runner hands the app in LLOCAL_JWKS.
package identity

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const (
	Header         = "X-LLocal-Identity"
	ScheduleHeader = "X-LLocal-Schedule"
	PeopleHeader   = "X-LLocal-People"
	MachineHeader  = "X-LLocal-Machine"
	// PeoplePath is where llocal sends an app the people who may open it.
	PeoplePath = "/_llocal/people"
	// EndedPath is where llocal names to an app the sessions of its people (Claims.Session) that
	// have ended, in a call signed as a schedule's is.
	EndedPath = "/_llocal/ended"
	// PhotoPath is where an app's pages find the photo of one of its people.
	PhotoPath = "/_llocal/photo"
)

// LookSubject is the identity of llocal's look, a test person that only reads, to photograph
// an app's pages: never one of the app's people.
const LookSubject = "u_llocal_look"

// The tokens' types, in their headers' typ, so neither passes for the other.
const (
	identityType = "JWT"
	scheduleType = "llocal-schedule+jwt"
	peopleType   = "llocal-people+jwt"
	machineType  = "llocal-machine+jwt"
)

type Claims struct {
	Subject  string   `json:"sub"`
	Audience string   `json:"aud"`
	IssuedAt int64    `json:"iat"`
	Expires  int64    `json:"exp"`
	Email    string   `json:"email"`
	Name     string   `json:"name"`
	Groups   []string `json:"groups"`
	Company  string   `json:"company"`
	Guest    bool     `json:"guest"`
	// Outside: the person is a guest at a company. Nobody is outside a personal space.
	Outside bool `json:"outside,omitempty"`
	// Owner: the person is the app's owner or one of its co-owners.
	Owner bool `json:"owner"`
	// Agent names the AI connection the call came through. A browser's request has none.
	Agent string `json:"agent,omitempty"`
	// Roles are the names of the app's roles (llocal.json) the person holds: every one for an
	// owner, the default for someone given none. None in an app that declares none.
	Roles []string `json:"roles,omitempty"`
	// ID names this token among those llocal issued. An app sends the token back to call a
	// linked app as the person.
	ID string `json:"jti,omitempty"`
	// Via is the slug of the linked app the call came through, on a call another app made for
	// the person.
	Via string `json:"via,omitempty"`
	// Cause is what set off a linked app's call (link.Next).
	Cause string `json:"cause,omitempty"`
	// Search: llocal is searching the app for the person, who is in another of their apps. It
	// opens only the tool named search.
	Search bool `json:"search,omitempty"`
	// Word is what llocal asks the app for the person, who is in another of their apps, like
	// cards or bell. It opens only the tool of that name. A search carries Search too.
	Word string `json:"word,omitempty"`
	// Session names the session the request came by, the same for each of its requests and
	// nothing outside the app. llocal says it again when that session ends.
	Session string `json:"sid,omitempty"`
}

// Machine is another app's call with nobody present: to the app at Audience, its host name, from
// the app whose llocal id is ID, at Address. App is the slug of one that runs the code llocal's
// catalog has for it, and Roles those the called app gives it (llocal.json's link_roles). An
// app of the company's own has neither, whatever it is called. It has no sub, so no identity
// check takes it for a person.
type Machine struct {
	Audience string   `json:"aud"`
	ID       string   `json:"id,omitempty"`
	Address  string   `json:"address,omitempty"`
	App      string   `json:"app"`
	Roles    []string `json:"roles"`
	Cause    string   `json:"cause"`
	IssuedAt int64    `json:"iat"`
	Expires  int64    `json:"exp"`
}

// Schedule is a call llocal makes on an app's timetable: to the app at Audience, its host
// name, and Path, the schedule's. It has no sub, so no identity check, even one that
// ignores typ, takes it for a person.
type Schedule struct {
	Audience string `json:"aud"`
	Path     string `json:"path"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

// People is llocal's call that tells an app everyone who may open it (PeoplePath): to the app
// at Audience, its host name, with Digest the call's body's (Digest).
type People struct {
	Audience string `json:"aud"`
	Digest   string `json:"digest"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

// Keys are Ed25519 public keys by key id.
type Keys map[string]ed25519.PublicKey

type jwk struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	Kid string `json:"kid"`
	X   string `json:"x"`
	Alg string `json:"alg"`
	Use string `json:"use"`
}

type jwks struct {
	Keys []jwk `json:"keys"`
}

type header struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

var b64 = base64.RawURLEncoding

func ParseJWKS(data []byte) (Keys, error) {
	var set jwks
	if err := json.Unmarshal(data, &set); err != nil {
		return nil, fmt.Errorf("jwks: %w", err)
	}
	keys := Keys{}
	for _, k := range set.Keys {
		x, err := b64.DecodeString(k.X)
		if k.Kty != "OKP" || k.Crv != "Ed25519" || k.Kid == "" || err != nil || len(x) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("jwks: key %q is not an Ed25519 public key with a kid", k.Kid)
		}
		keys[k.Kid] = ed25519.PublicKey(x)
	}
	if len(keys) == 0 {
		return nil, errors.New("jwks: no keys")
	}
	return keys, nil
}

func (k Keys) JWKS() []byte {
	var set jwks
	for _, kid := range slices.Sorted(maps.Keys(k)) {
		set.Keys = append(set.Keys, jwk{Kty: "OKP", Crv: "Ed25519", Kid: kid, X: b64.EncodeToString(k[kid]), Alg: "EdDSA", Use: "sig"})
	}
	data, _ := json.Marshal(set)
	return data
}

// Set puts c on a request the gateway forwards to an app: the signed token, and the plain
// headers a kept app reads, with the name, each group and the agent percent-encoded.
// X-LLocal-Owner is there only for an owner, X-LLocal-Agent only on an agent's call,
// X-LLocal-Via only on a call through a linked app, and X-LLocal-Roles (role names,
// comma-separated) only for someone who holds one.
func Set(h http.Header, kid string, key ed25519.PrivateKey, c Claims) {
	groups := make([]string, len(c.Groups))
	for i, g := range c.Groups {
		groups[i] = url.PathEscape(g)
	}
	h.Set(Header, Sign(kid, key, c))
	h.Set("X-LLocal-User-Id", c.Subject)
	h.Set("X-LLocal-User-Email", c.Email)
	h.Set("X-LLocal-User-Name", url.PathEscape(c.Name))
	h.Set("X-LLocal-Groups", strings.Join(groups, ","))
	if c.Owner {
		h.Set("X-LLocal-Owner", "true")
	}
	if c.Agent != "" {
		h.Set("X-LLocal-Agent", url.PathEscape(c.Agent))
	}
	if c.Via != "" {
		h.Set("X-LLocal-Via", c.Via)
	}
	if len(c.Roles) > 0 {
		h.Set("X-LLocal-Roles", strings.Join(c.Roles, ","))
	}
}

func Sign(kid string, key ed25519.PrivateKey, c Claims) string {
	return sign(kid, key, identityType, c)
}

func SignSchedule(kid string, key ed25519.PrivateKey, s Schedule) string {
	return sign(kid, key, scheduleType, s)
}

func SignPeople(kid string, key ed25519.PrivateKey, p People) string {
	return sign(kid, key, peopleType, p)
}

func SignMachine(kid string, key ed25519.PrivateKey, m Machine) string {
	return sign(kid, key, machineType, m)
}

func sign(kid string, key ed25519.PrivateKey, typ string, payload any) string {
	h, _ := json.Marshal(header{Alg: "EdDSA", Kid: kid, Typ: typ})
	p, _ := json.Marshal(payload)
	signed := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	return signed + "." + b64.EncodeToString(ed25519.Sign(key, []byte(signed)))
}

// Verify checks the token's signature, that it was made for audience (the app's host name)
// and that it has not expired.
func Verify(keys Keys, token, audience string, now time.Time) (Claims, error) {
	var c Claims
	if err := verify(keys, token, identityType, &c); err != nil {
		return c, err
	}
	switch {
	case c.Audience != audience:
		return c, fmt.Errorf("token is for %q, not %q", c.Audience, audience)
	case now.Unix() >= c.Expires:
		return c, errors.New("token expired")
	case c.Subject == "":
		return c, errors.New("token has no subject")
	}
	return c, nil
}

// VerifySchedule checks a scheduled call's token: its signature, that it was made for
// audience (the app's host name) and path, and that it has not expired.
func VerifySchedule(keys Keys, token, audience, path string, now time.Time) error {
	var s Schedule
	if err := verify(keys, token, scheduleType, &s); err != nil {
		return err
	}
	switch {
	case s.Audience != audience:
		return fmt.Errorf("token is for %q, not %q", s.Audience, audience)
	case s.Path != path:
		return fmt.Errorf("token is for %s, not %s", s.Path, path)
	case now.Unix() >= s.Expires:
		return errors.New("token expired")
	}
	return nil
}

// VerifyPeople checks the token on llocal's call that tells an app who may open it: its
// signature, that it was made for audience (the app's host name) and for body, and that it
// has not expired.
func VerifyPeople(keys Keys, token, audience string, body []byte, now time.Time) error {
	var p People
	if err := verify(keys, token, peopleType, &p); err != nil {
		return err
	}
	switch {
	case p.Audience != audience:
		return fmt.Errorf("token is for %q, not %q", p.Audience, audience)
	case p.Digest != Digest(body):
		return errors.New("token is for another body")
	case now.Unix() >= p.Expires:
		return errors.New("token expired")
	}
	return nil
}

// VerifyMachine checks the token on a linked app's call with nobody present: its signature,
// that it was made for audience (the app's host name) and that it has not expired.
func VerifyMachine(keys Keys, token, audience string, now time.Time) (Machine, error) {
	var m Machine
	if err := verify(keys, token, machineType, &m); err != nil {
		return m, err
	}
	switch {
	case m.Audience != audience:
		return m, fmt.Errorf("token is for %q, not %q", m.Audience, audience)
	case now.Unix() >= m.Expires:
		return m, errors.New("token expired")
	}
	return m, nil
}

// Digest is the SHA-256 of body, in hex.
func Digest(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// verify checks that token is of type typ and signed by one of keys, and reads its payload
// into v.
func verify(keys Keys, token, typ string, v any) error {
	parts := strings.Split(token, ".")
	switch {
	case token == "":
		return errors.New("no token")
	case len(parts) != 3:
		return errors.New("malformed token")
	}
	var h header
	if err := decode(parts[0], &h); err != nil {
		return err
	}
	switch {
	case h.Alg != "EdDSA":
		return fmt.Errorf("alg %q is not EdDSA", h.Alg)
	case h.Typ != typ:
		return fmt.Errorf("token is a %q, not a %q", h.Typ, typ)
	}
	key, ok := keys[h.Kid]
	if !ok {
		return fmt.Errorf("unknown key %q", h.Kid)
	}
	sig, err := b64.DecodeString(parts[2])
	if err != nil || !ed25519.Verify(key, []byte(parts[0]+"."+parts[1]), sig) {
		return errors.New("bad signature")
	}
	return decode(parts[1], v)
}

func decode(part string, v any) error {
	data, err := b64.DecodeString(part)
	if err != nil {
		return errors.New("malformed token")
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("malformed token: %w", err)
	}
	return nil
}

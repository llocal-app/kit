package main

import (
	"cmp"
	"crypto/ed25519"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"llocal.app/kit/cmd/internal/siblings"
)

// config is llocal-serve's one file: the one person, their password, the keys and tokens
// that open the app to machines and agents, the proxy it believes, and the key it signs
// identities with. Only its owner may read it.
type config struct {
	// ID is the person's id in the app, made once.
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
	// URL is the address people open the app at, like https://notes.example.com.
	URL string `json:"url,omitempty"`
	// Password is the person's, as passwordHash makes it. None: llocal-serve answers only
	// this machine, and everyone on it is the person.
	Password string `json:"password,omitempty"`
	// Proxy is the address of the proxy in front of llocal-serve, whose X-Forwarded-For and
	// X-Forwarded-Proto it believes. A prefix is taken too, and then everyone in it is believed.
	Proxy string `json:"proxy,omitempty"`
	// PlainHTTP lets the person sign in over plain HTTP from another machine.
	PlainHTTP bool `json:"plain_http,omitempty"`
	// Keys open the app's machine_paths, and Tokens its door for AI agents.
	Keys   []secret `json:"keys,omitempty"`
	Tokens []secret `json:"tokens,omitempty"`
	// Linked are the apps linked to this one, each with the token its own llocal-serve made:
	// kept as it is, since every call to the app carries it.
	Linked []siblings.Sibling `json:"linked,omitempty"`
	Mail   *mailServer        `json:"mail,omitempty"`
	// Links each sign a browser in once, until they lapse (newLink).
	Links []signInLink `json:"links,omitempty"`
	// SigningKey is the Ed25519 seed llocal-serve signs the app's identities with.
	SigningKey string `json:"signing_key"`
}

// secret is a key or token by its name, kept as its SHA-256.
type secret struct {
	Name string `json:"name"`
	Hash string `json:"sha256"`
}

// signInLink is a one-time way in, kept as its SHA-256, good until Until (Unix seconds).
type signInLink struct {
	Hash  string `json:"sha256"`
	Until int64  `json:"until"`
}

// linkLife is how long a link works.
const linkLife = 15 * time.Minute

// newLink adds a link and returns its secret, shown once. Lapsed links go.
func (c *config) newLink(now time.Time) string {
	shown, s := newSecret("")
	c.Links = append(slices.DeleteFunc(c.Links, func(l signInLink) bool { return l.Until <= now.Unix() }), signInLink{s.Hash, now.Add(linkLife).Unix()})
	return shown
}

// iterations is PBKDF2-HMAC-SHA256's count for a new password, as OWASP advises.
var iterations = 600_000

// readConfig reads the config at file, or makes a new one if there is none yet.
func readConfig(file string) (*config, error) {
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return &config{ID: "u_" + hex.EncodeToString(randomBytes(8)), Name: "Owner", SigningKey: base64.StdEncoding.EncodeToString(randomBytes(ed25519.SeedSize))}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s can be read by others (%v): it holds the password's hash and the signing key, so make it yours alone with chmod 600 %s", file, fi.Mode().Perm(), file)
	}
	var c config
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return &c, c.validate(file)
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func (c *config) validate(file string) error {
	if _, err := c.key(); err != nil {
		return fmt.Errorf("%s: signing_key: %w", file, err)
	}
	if c.Password != "" {
		if _, _, _, err := splitHash(c.Password); err != nil {
			return fmt.Errorf("%s: password: %w (set it with llocal-serve passwd)", file, err)
		}
	}
	if _, err := c.proxy(); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if _, err := c.url(); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	all := append(slices.Clone(c.Keys), c.Tokens...)
	for _, l := range c.Links {
		all = append(all, secret{"a link", l.Hash})
	}
	for _, l := range c.Linked {
		if _, err := siblingAt(l.Address); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	for _, s := range all {
		if h, err := hex.DecodeString(s.Hash); err != nil || len(h) != sha256.Size {
			return fmt.Errorf("%s: %q's sha256 isn't one: make another with llocal-serve key or token", file, s.Name)
		}
	}
	switch {
	case c.ID == "":
		return fmt.Errorf("%s: id is empty", file)
	case c.Password == "" && c.Proxy != "":
		return fmt.Errorf("%s names a proxy but no password, so anyone the proxy lets in would be you: set one with llocal-serve passwd", file)
	}
	return nil
}

func (c *config) key() (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(c.SigningKey)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("it isn't a base64 Ed25519 seed")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// proxy is the prefix of the addresses that may say who a request is for and how it came.
func (c *config) proxy() (netip.Prefix, error) {
	if c.Proxy == "" {
		return netip.Prefix{}, nil
	}
	if p, err := netip.ParsePrefix(c.Proxy); err == nil {
		return p.Masked(), nil
	}
	a, err := netip.ParseAddr(c.Proxy)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("proxy %q must be an address like 127.0.0.1, or a prefix like 172.16.0.0/12", c.Proxy)
	}
	return netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()), nil
}

// url is the address people open the app at, or "" when it is this machine's at -addr.
func (c *config) url() (*url.URL, error) {
	if c.URL == "" {
		return nil, nil
	}
	u, err := url.Parse(c.URL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.User != nil {
		return nil, fmt.Errorf("url %q must be the address people open the app at, like https://notes.example.com", c.URL)
	}
	u.Path = ""
	return u, nil
}

func (c *config) write(file string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(c, "", "  ")
	tmp, err := os.CreateTemp(filepath.Dir(file), ".llocal-serve-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

func passwordHash(password string) string {
	salt := randomBytes(16)
	key, err := pbkdf2.Key(sha256.New, password, salt, iterations, sha256.Size)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iterations, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key))
}

func splitHash(stored string) (n int, salt, key []byte, err error) {
	f := strings.Split(stored, "$")
	if len(f) != 4 || f[0] != "pbkdf2-sha256" {
		return 0, nil, nil, errors.New("it isn't a pbkdf2-sha256 hash")
	}
	n, err = strconv.Atoi(f[1])
	if err == nil {
		salt, err = base64.RawStdEncoding.DecodeString(f[2])
	}
	if err == nil {
		key, err = base64.RawStdEncoding.DecodeString(f[3])
	}
	if err != nil || n < 1 || len(salt) < 16 || len(key) != sha256.Size {
		return 0, nil, nil, errors.New("it isn't a pbkdf2-sha256 hash")
	}
	return n, salt, key, nil
}

// passwordIs: password is the one stored, compared in constant time once the whole hash is
// worked out, so a wrong try costs the same however close it was.
func passwordIs(stored, password string) bool {
	n, salt, want, err := splitHash(stored)
	if err != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, n, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// newSecret is a key or token: 32 random bytes as shown once, and the secret kept.
func newSecret(name string) (string, secret) {
	shown := base64.RawURLEncoding.EncodeToString(randomBytes(32))
	sum := sha256.Sum256([]byte(shown))
	return shown, secret{Name: name, Hash: hex.EncodeToString(sum[:])}
}

// match is the one of secrets that given is, comparing every one in constant time.
func match(secrets []secret, given string) (secret, bool) {
	sum := sha256.Sum256([]byte(given))
	var found secret
	ok := false
	for _, s := range secrets {
		h, _ := hex.DecodeString(s.Hash)
		if subtle.ConstantTimeCompare(h, sum[:]) == 1 {
			found, ok = s, true
		}
	}
	return found, ok && given != ""
}

// update changes the config at file, holding its lock: it reads it, change changes its one
// thing, and it writes it, so two writers at once never lose each other's change.
func update(file string, change func(*config) error) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(file+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	c, err := readConfig(file)
	if err != nil {
		return err
	}
	if err := change(c); err != nil {
		return err
	}
	return c.write(file)
}

// writeAddress records beside the config where the running server is, for linkURL.
func writeAddress(file, at string) error {
	return os.WriteFile(filepath.Join(filepath.Dir(file), "address"), []byte(at), 0o600)
}

// linkURL is the address people use, if the config names one, else where the server last
// listened.
func linkURL(file string, c *config) string {
	at, _ := os.ReadFile(filepath.Join(filepath.Dir(file), "address"))
	return cmp.Or(c.URL, string(at), "http://localhost:8370")
}

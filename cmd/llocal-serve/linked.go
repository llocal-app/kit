package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"llocal.app/kit/cmd/internal/siblings"
	"llocal.app/kit/identity"
	"llocal.app/kit/link"
)

// mailServer is where the app's mail to the person goes out through.
type mailServer struct {
	// Server is a host and port that speaks STARTTLS, like smtp.example.com:587.
	Server   string `json:"server"`
	From     string `json:"from"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
}

// siblingAt is the address of a linked app: over HTTPS, or on this machine, since the token
// goes with each call.
func siblingAt(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.User != nil {
		return "", fmt.Errorf("%q must be the address people open the linked app at, like https://crm.example.com", address)
	}
	ip := net.ParseIP(u.Hostname())
	if here := u.Hostname() == "localhost" || ip != nil && ip.IsLoopback(); u.Scheme != "https" && !(u.Scheme == "http" && here) {
		return "", fmt.Errorf("%s must be https, unless it is on this machine: its token goes with every call.", address)
	}
	return u.Scheme + "://" + u.Host, nil
}

// door is what LLOCAL_LINK leads the app to: the apps named by llocal-serve connect, and mail to
// its one person.
func (s *server) door() *siblings.Door {
	wd, _ := os.Getwd()
	name := filepath.Base(wd)
	return &siblings.Door{
		Here:     link.App{Slug: name, Name: name, Address: s.origin},
		Siblings: func() []siblings.Sibling { return s.config().Linked },
		Keys:     s.keys(),
		Audience: s.url.Hostname(),
		Mail:     func(m link.Mail) error { return s.config().mail(s.url.Hostname(), m) },
		Wake:     s.alarms.Set,
	}
}

func (c *config) mail(host string, m link.Mail) error {
	to, err := mail.ParseAddress(c.Email)
	switch {
	case m.Person != c.ID:
		return &link.Refused{Status: http.StatusForbidden, Say: "That person isn't one of the app's."}
	case c.Mail == nil:
		return &link.Refused{Status: http.StatusServiceUnavailable, Say: "There is no sender. Name a mail server with llocal-serve mail."}
	case err != nil:
		return &link.Refused{Status: http.StatusServiceUnavailable, Say: "There is no address to send to. Set yours with llocal-serve set email."}
	}
	sum := sha256.Sum256([]byte(m.Thread))
	thread := "<" + hex.EncodeToString(sum[:12]) + "@" + host + ">"
	var msg bytes.Buffer
	for _, h := range [][2]string{
		{"From", (&mail.Address{Name: host, Address: c.Mail.From}).String()}, {"To", to.String()},
		{"Subject", mime.QEncoding.Encode("utf-8", m.Subject)}, {"Date", time.Now().Format(time.RFC1123Z)},
		{"Message-ID", "<" + hex.EncodeToString(randomBytes(12)) + "@" + host + ">"}, {"In-Reply-To", thread}, {"References", thread},
		{"MIME-Version", "1.0"}, {"Content-Type", "text/plain; charset=utf-8"}, {"Content-Transfer-Encoding", "base64"},
	} {
		fmt.Fprintf(&msg, "%s: %s\r\n", h[0], h[1])
	}
	msg.WriteString("\r\n")
	lines := base64.StdEncoding.EncodeToString([]byte(m.Text))
	for len(lines) > 76 {
		msg.WriteString(lines[:76] + "\r\n")
		lines = lines[76:]
	}
	msg.WriteString(lines + "\r\n")
	var auth smtp.Auth
	if c.Mail.User != "" {
		server, _, _ := net.SplitHostPort(c.Mail.Server)
		auth = smtp.PlainAuth("", c.Mail.User, c.Mail.Password, server)
	}
	return smtp.SendMail(c.Mail.Server, auth, c.Mail.From, []string{to.Address}, msg.Bytes())
}

// signCaller puts on a request to the app who a linked app's call is for: the person, or
// nobody, with llocal.json's link_roles.
func (s *server) signCaller(h http.Header, c *config, who siblings.Caller) {
	if who.Nobody {
		who.SignMachine(h, kid, s.key, s.url.Hostname(), s.rec.LinkedRoles.For(who.Via))
		return
	}
	s.sign(h, who.Claims(s.owner(c, "")))
}

func (s *server) sign(h http.Header, c identity.Claims) {
	now := time.Now()
	c.IssuedAt, c.Expires = now.Unix(), now.Add(time.Minute).Unix()
	identity.Set(h, kid, s.key, c)
}

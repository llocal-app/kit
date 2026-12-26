package run

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"llocal.app/kit/identity"
)

var caller = &http.Client{Timeout: 5 * time.Minute}

// Call POSTs in, as JSON, or nothing if it is nil, to path on the app at to, as llocal calls it
// with nobody signed in: with the token of a schedule, made for the app's address at and the path.
func Call(to, at *url.URL, path, kid string, key ed25519.PrivateKey, in any) error {
	var body []byte
	if in != nil {
		body, _ = json.Marshal(in)
	}
	now := time.Now()
	req, _ := http.NewRequest(http.MethodPost, to.String()+path, bytes.NewReader(body))
	req.Host = at.Host
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(identity.ScheduleHeader, identity.SignSchedule(kid, key, identity.Schedule{Audience: at.Hostname(), Path: path, IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}))
	resp, err := caller.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("the app answered %d at %s", resp.StatusCode, path)
	}
	return nil
}

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// slowPage is a page whose connection stalls after the stream's first line.
type slowPage struct {
	*httptest.ResponseRecorder
	writes  int
	release chan struct{}
}

func (p *slowPage) Write(b []byte) (int, error) {
	if p.writes++; p.writes > 1 {
		<-p.release
	}
	return p.ResponseRecorder.Write(b)
}

func TestAPageThatFallsBehindStartsAgain(t *testing.T) {
	h := newHub()
	r := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	r.Header.Set("Accept", "text/event-stream")
	page := &slowPage{ResponseRecorder: httptest.NewRecorder(), release: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		h.serve(page, r)
		close(done)
	}()
	for open := 0; open == 0; {
		time.Sleep(time.Millisecond)
		h.mu.Lock()
		open = len(h.pages)
		h.mu.Unlock()
	}
	for range 20 {
		h.publish("items")
	}
	close(page.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a page that missed an event still has its stream: it would never read again")
	}
	if len(h.pages) != 0 {
		t.Error("the hub still sends to a page whose stream ended")
	}
}

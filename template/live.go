package main

import (
	"context"
	"io"
	"net/http"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// hub sends every open page the name of what changed ("items"), over GET /api/events, so
// a change one person makes shows on everyone's screen without a reload.
type hub struct {
	mu    sync.Mutex
	pages map[chan string]bool
	// stop ends every stream when the app is told to stop, which otherwise waits for them.
	stop context.Context
}

func newHub() *hub {
	stop, _ := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	return &hub{pages: map[chan string]bool{}, stop: stop}
}

// publish tells every open page what changed, one name or several:
// live.publish("requests", "contractors"). A page too far behind to take it has its stream
// ended: it opens it again and reads everything.
func (h *hub) publish(whats ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
pages:
	for page := range h.pages {
		for _, what := range whats {
			select {
			case page <- what:
			default:
				close(page)
				delete(h.pages, page)
				continue pages
			}
		}
	}
}

// serve is the stream of server-sent events a page opens with EventSource. A comment line
// after 25 quiet seconds keeps proxies from closing the stream; on llocal it is too small
// to keep the app awake, and it is no timer of the app's: it waits only on an open stream.
func (h *hub) serve(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		http.Error(w, "This is a stream of events: open it with EventSource.", http.StatusNotAcceptable)
		return
	}
	page := make(chan string, 16)
	h.mu.Lock()
	h.pages[page] = true
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.pages, page)
		h.mu.Unlock()
	}()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	rc := http.NewResponseController(w)
	for msg := ":\n\n"; ; {
		if _, err := io.WriteString(w, msg); err != nil {
			return
		}
		if err := rc.Flush(); err != nil {
			return
		}
		select {
		case what, open := <-page:
			if !open {
				return
			}
			msg = "data: " + what + "\n\n"
		case <-time.After(25 * time.Second):
			msg = ":\n\n"
		case <-r.Context().Done():
			return
		case <-h.stop.Done():
			return
		}
	}
}

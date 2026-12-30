package main

import (
	"fmt"
	"strconv"
	"sync"
	"time"
)

// Password tries: each address, or each browser that has signed in before (its device
// cookie), may get a few wrong, then waits after each one twice as long as after the one
// before, up to longest. Strangers' addresses also share one count, from more tries, so many
// addresses can't guess faster than one; a known browser and this machine are held only to
// their own. A count is forgotten a day after its last wrong try, and at most tracked counts
// are kept.
const (
	freeEach = 5
	freeAll  = 20
	longest  = 15 * time.Minute
	forgiven = 24 * time.Hour
	tracked  = 10_000
)

type limiter struct {
	mu  sync.Mutex
	by  map[string]*tries
	all tries
}

type tries struct {
	wrong int
	last  time.Time
}

// wait is how long t holds off the next try: nothing for the first free.
func (t tries) wait(now time.Time, free int) time.Duration {
	if t.wrong < free || now.Sub(t.last) > forgiven {
		return 0
	}
	return max(0, t.last.Add(min(time.Second<<min(t.wrong-free, 20), longest)).Sub(now))
}

// wait is how long a try counted under key waits before it is heard; shared, it is a
// stranger's, held to the shared count too.
func (l *limiter) wait(key string, shared bool, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	var w time.Duration
	if t := l.by[key]; t != nil {
		w = t.wait(now, freeEach)
	}
	if shared {
		w = max(w, l.all.wait(now, freeAll))
	}
	return w
}

func (l *limiter) failed(key string, shared bool, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if shared {
		if now.Sub(l.all.last) > forgiven {
			l.all.wrong = 0
		}
		l.all.wrong, l.all.last = l.all.wrong+1, now
	}
	t := l.by[key]
	if t == nil && len(l.by) >= tracked {
		for k, t := range l.by {
			if now.Sub(t.last) > forgiven {
				delete(l.by, k)
			}
		}
	}
	if t == nil && len(l.by) >= tracked {
		return
	}
	if t == nil {
		t = &tries{}
		l.by[key] = t
	}
	if now.Sub(t.last) > forgiven {
		t.wrong = 0
	}
	t.wrong, t.last = t.wrong+1, now
}

func (l *limiter) passed(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.by, key)
}

// The requests to pages open to anyone that one address may make in a minute signed out:
// reads, and the rest. A key the app says is good (llocal.json's keyed_paths) makes openKeyed
// of either. As llocal's own gateway allows.
const (
	openReads  = 600
	openWrites = 60
	openKeyed  = 600
)

// opens counts signed-out requests to open pages, each minute afresh, for at most tracked
// addresses a minute: once full, new addresses go through uncounted.
type opens struct {
	mu     sync.Mutex
	minute int64
	n      map[string]int
	// good are the hashes of the keys the app last said are good, tracked at most.
	good map[string]bool
}

// ok counts a request that shows key, by the key if it is good, else by at, and is false once
// that is past its minute's limit.
func (o *opens) ok(key, at string, read bool, now time.Time) bool {
	limit := openReads
	if !read {
		at, limit = at+" w", openWrites
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.good[key] {
		at, limit = "key "+key, openKeyed
	}
	if m := now.Unix() / 60; m != o.minute || o.n == nil {
		o.n, o.minute = map[string]int{}, m
	}
	if _, seen := o.n[at]; !seen && len(o.n) >= tracked {
		return true
	}
	o.n[at]++
	return o.n[at] <= limit
}

// judged keeps whether the app, answering a request that showed key, said it is good.
func (o *opens) judged(key string, good bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case !good:
		delete(o.good, key)
	case key != "" && len(o.good) < tracked:
		if o.good == nil {
			o.good = map[string]bool{}
		}
		o.good[key] = true
	}
}

func strconvSeconds(d time.Duration) string {
	return strconv.Itoa(int((d + time.Second - 1) / time.Second))
}

// humanWait is d in words, rounded up, like "2 minutes".
func humanWait(d time.Duration) string {
	n, unit := int((d+time.Second-1)/time.Second), "second"
	if d > time.Minute {
		n, unit = int((d+time.Minute-1)/time.Minute), "minute"
	}
	if n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

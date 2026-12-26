// Package alarms keeps when an app asked to be called (kit's App.WakeAt), for llocal-serve and
// llocal-dev, in a file that a restart leaves.
package alarms

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"slices"
	"sync"
	"time"

	"llocal.app/kit/link"
)

type Alarms struct {
	file string
	mu   sync.Mutex
	all  map[string]*alarm
}

type alarm struct {
	At    time.Time `json:"at"`
	Tries int       `json:"tries,omitempty"`
}

func Open(file string) (*Alarms, error) {
	a := &Alarms{file: file, all: map[string]*alarm{}}
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return nil, err
	}
	return a, json.Unmarshal(b, &a.all)
}

func (a *Alarms) save() error {
	b, err := json.Marshal(a.all)
	if err != nil {
		return err
	}
	if err := os.WriteFile(a.file+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(a.file+".new", a.file)
}

// Set keeps w in place of the alarm of its name.
func (a *Alarms) Set(w link.Wake) error {
	at, err := w.When()
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case at.IsZero():
		delete(a.all, w.Name)
	case a.all[w.Name] == nil && len(a.all) >= link.MostAlarms:
		return link.TooManyAlarms
	default:
		a.all[w.Name] = &alarm{At: at}
	}
	return a.save()
}

// Keep calls the app, by call, for what is due at the start of every minute, and at once for what
// fell due before it began.
func (a *Alarms) Keep(call func(link.Alarm) error) {
	for {
		now := time.Now()
		if err := a.ring(now, call); err != nil {
			log.Printf("alarms: %v", err)
		}
		time.Sleep(now.Truncate(time.Minute).Add(time.Minute).Sub(now))
	}
}

// ring drops what the app took, but not an alarm of the same name it set meanwhile.
func (a *Alarms) ring(now time.Time, call func(link.Alarm) error) error {
	a.mu.Lock()
	due, names := map[string]*alarm{}, []string{}
	for name, x := range a.all {
		if !x.At.After(now) {
			due[name], names = x, append(names, name)
		}
	}
	a.mu.Unlock()
	if len(due) == 0 {
		return nil
	}
	slices.Sort(names)
	refused := call(link.Alarm{Names: names})
	a.mu.Lock()
	defer a.mu.Unlock()
	for name, x := range due {
		if a.all[name] != x {
			continue
		}
		x.Tries++
		if wait, again := link.Again(x.Tries); refused != nil && again {
			x.At = now.Add(wait)
		} else {
			delete(a.all, name)
		}
	}
	return errors.Join(refused, a.save())
}

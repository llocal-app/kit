package link

import (
	"net/http"
	"time"
	"unicode/utf8"
)

// MostAlarms is how many alarms an app may have waiting.
const MostAlarms = 300

var TooManyAlarms = &Refused{Status: http.StatusConflict, Say: "The app has 300 alarms waiting, which is all llocal keeps. Set one for the next thing due."}

// Wake is the body of POST /wake: call the app at At (RFC 3339), in place of what it asked for by
// that name before, or with "" not at all.
type Wake struct {
	Name string `json:"name"`
	At   string `json:"at"`
}

// When is the first whole second w has come by, or zero for not at all.
func (w Wake) When() (time.Time, error) {
	if n := utf8.RuneCountInString(w.Name); n == 0 || n > 100 {
		return time.Time{}, &Refused{Status: http.StatusBadRequest, Say: "An alarm has a name of up to 100 characters."}
	}
	if w.At == "" {
		return time.Time{}, nil
	}
	at, err := time.Parse(time.RFC3339, w.At)
	if err != nil {
		return time.Time{}, &Refused{Status: http.StatusBadRequest, Say: "An alarm's time is like 2027-01-14T09:20:00Z."}
	}
	return time.Unix(at.Add(time.Second-1).Unix(), 0), nil
}

// Again is how long after the app didn't take an alarm, in that many tries, it is called again.
func Again(tries int) (time.Duration, bool) {
	return time.Minute << (tries - 1), tries < 6
}

// Alarm is the body of llocal's call at an alarm's time: the names of all that are due.
type Alarm struct {
	Names []string `json:"names"`
}

// Rang is the body of POST /rang, and of llocal's call to the app that carries notices: the
// llocal ids of people with a new one.
type Rang struct {
	People []string `json:"people"`
}

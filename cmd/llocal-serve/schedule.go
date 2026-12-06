package main

import (
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"llocal.app/kit/identity"
	"llocal.app/kit/recipe"
)

// cron is a five-field timetable (minute, hour, day of month, month, day of week), each
// field a list of ranges with optional steps, read as llocal reads it.
type cron [5][]span

// star: the range was written "*", which is what makes a day field unrestricted.
type span struct {
	lo, hi, step int
	star         bool
}

type schedule struct {
	path string
	cron cron
}

var cronBounds = [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}

func parseSchedules(rec *recipe.Recipe) ([]schedule, error) {
	var out []schedule
	for _, s := range rec.Schedules {
		c, err := parseCron(s.Cron)
		if err != nil {
			return nil, fmt.Errorf("llocal.json: schedule %s: %w", s.Path, err)
		}
		out = append(out, schedule{s.Path, c})
	}
	return out, nil
}

func parseCron(spec string) (cron, error) {
	var c cron
	fields := strings.Fields(spec)
	if len(fields) != 5 {
		return c, fmt.Errorf("cron %q needs five fields", spec)
	}
	for i, f := range fields {
		lo, hi := cronBounds[i][0], cronBounds[i][1]
		for part := range strings.SplitSeq(f, ",") {
			rng, step, stepped := strings.Cut(part, "/")
			s := span{lo, hi, 1, rng == "*"}
			var err error
			if rng != "*" {
				a, b, ranged := strings.Cut(rng, "-")
				if s.lo, err = strconv.Atoi(a); err == nil {
					s.hi = s.lo
					switch {
					case ranged:
						s.hi, err = strconv.Atoi(b)
					case stepped:
						s.hi = hi
					}
				}
			}
			if err == nil && stepped {
				s.step, err = strconv.Atoi(step)
			}
			if err != nil || s.lo < lo || s.hi > hi || s.lo > s.hi || s.step < 1 {
				return c, fmt.Errorf("cron %q: %q is not a range of %d-%d", spec, part, lo, hi)
			}
			c[i] = append(c[i], s)
		}
	}
	return c, nil
}

// matches: t is on the timetable. As in cron, when neither day field starts with "*", either
// one will do.
func (c cron) matches(t time.Time) bool {
	in := func(i, v int) bool {
		for _, s := range c[i] {
			if v >= s.lo && v <= s.hi && (v-s.lo)%s.step == 0 {
				return true
			}
		}
		return false
	}
	wd := int(t.Weekday())
	dom, dow := in(2, t.Day()), in(4, wd) || wd == 0 && in(4, 7)
	day := dom && dow
	if !c[2][0].star && !c[4][0].star {
		day = dom || dow
	}
	return in(0, t.Minute()) && in(1, t.Hour()) && in(3, int(t.Month())) && day
}

// schedules calls each schedule's path at the start of every minute it is due, in this
// machine's time zone (TZ).
func (s *server) schedules(all []schedule) {
	for {
		now := time.Now()
		time.Sleep(now.Truncate(time.Minute).Add(time.Minute).Sub(now))
		at := time.Now().Truncate(time.Minute)
		for _, sc := range all {
			if s.ready.Load() && sc.cron.matches(at) {
				go s.call(sc.path)
			}
		}
	}
}

var scheduled = &http.Client{Timeout: 5 * time.Minute}

// call POSTs to path on the app, as llocal does: with nobody signed in, and the schedule's
// token, made for the app's address and path, for a minute.
func (s *server) call(path string) {
	now := time.Now()
	req, _ := http.NewRequest(http.MethodPost, s.app.String()+path, nil)
	req.Host = s.url.Host
	req.Header.Set(identity.ScheduleHeader, identity.SignSchedule(kid, s.key, identity.Schedule{Audience: s.url.Hostname(), Path: path, IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}))
	resp, err := scheduled.Do(req)
	if err != nil {
		log.Printf("schedule %s: %v", path, err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		log.Printf("schedule %s: the app answered %d", path, resp.StatusCode)
	}
}

package recipe

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
)

// LinkRoles are the roles a linked app's call holds when nobody is present, by the calling
// app's slug, those of any other app under "*". An app given none has no such call taken.
// llocal.json may say a plain list, which is every app's.
type LinkRoles map[string][]string

var slug = regexp.MustCompile(`^(\*|[a-z0-9]+(-[a-z0-9]+)*)$`)

// For are the roles the calls of app hold.
func (l LinkRoles) For(app string) []string {
	if roles, named := l[app]; named {
		return roles
	}
	return l["*"]
}

// Beyond are the roles l gives some app that was didn't.
func (l LinkRoles) Beyond(was LinkRoles) []string {
	var more []string
	for _, apps := range []LinkRoles{l, was} {
		for app := range apps {
			for _, role := range l.For(app) {
				if !slices.Contains(was.For(app), role) {
					more = append(more, role)
				}
			}
		}
	}
	slices.Sort(more)
	return slices.Compact(more)
}

func (l LinkRoles) validate(roles []Role) error {
	for _, app := range slices.Sorted(maps.Keys(l)) {
		if !slug.MatchString(app) {
			return fmt.Errorf("link_roles names the app %q, which must be a linked app's slug, like crm, or * for the rest", app)
		}
		for _, name := range l[app] {
			if !slices.ContainsFunc(roles, func(o Role) bool { return o.Name == name }) {
				return fmt.Errorf("link_roles names %q, which isn't one of roles", name)
			}
		}
	}
	return nil
}

func (l *LinkRoles) UnmarshalJSON(data []byte) error {
	var every []string
	if json.Unmarshal(data, &every) == nil {
		*l = LinkRoles{"*": every}
		return nil
	}
	return json.Unmarshal(data, (*map[string][]string)(l))
}

// MarshalJSON writes what every app is given as the plain list, which older readers know.
func (l LinkRoles) MarshalJSON() ([]byte, error) {
	if every, ok := l["*"]; ok && len(l) == 1 {
		return json.Marshal(every)
	}
	return json.Marshal(map[string][]string(l))
}

package recipe

import "strings"

// KeyedPath is a public path, and below it, where a caller shows a key: in the path itself,
// right after Path, or in the Authorization header.
type KeyedPath struct {
	Path string `json:"path"`
	Key  string `json:"key"`
}

type Keyed []KeyedPath

// Key is the key a request to p with this Authorization header shows, "" for none. One in the
// path is all that follows the named path, and one in the header its last word, however the
// words before it are spelled.
func (k Keyed) Key(p, authorization string) string {
	if _, key := k.split(p); key != "" {
		return key
	}
	for _, x := range k {
		if x.Key == "authorization" && under(strings.ToLower(p), strings.TrimRight(strings.ToLower(x.Path), "/*")) {
			if words := strings.Fields(authorization); len(words) > 0 {
				return words[len(words)-1]
			}
		}
	}
	return ""
}

// Told is p as a log or a page may hold it: up to the key, if one is in it.
func (k Keyed) Told(p string) string {
	told, _ := k.split(p)
	return told
}

// split cuts p after the shortest path that is followed by a key.
func (k Keyed) split(p string) (told, key string) {
	told = p
	for _, x := range k {
		named := strings.TrimRight(x.Path, "/*")
		n := strings.Count(named, "/") + 1
		parts := strings.SplitN(p, "/", n+1)
		if x.Key != "path" || len(parts) <= n || !strings.EqualFold(strings.Join(parts[:n], "/"), named) {
			continue
		}
		if at := strings.TrimSuffix(p, parts[n]); len(at) < len(told) {
			told, key = at, parts[n]
		}
	}
	return told, key
}

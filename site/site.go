// Package site gives browsers the files of a built front end so that none stays on a version
// that is there no more: not after a new version, nor after going back to the one before.
package site

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

var loaded = map[string]bool{".js": true, ".mjs": true, ".css": true, ".map": true, ".json": true, ".wasm": true, ".webmanifest": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".svg": true, ".webp": true, ".avif": true, ".ico": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".mp3": true, ".mp4": true, ".webm": true}

// IsFile is whether r asks for name as a page asks for its scripts, styles and pictures. Where
// there is no such file the answer is a 404, never the front end's page, which a browser would
// take for the file and may keep as it. An address a person opens is the front end's to show,
// however it ends.
func IsFile(r *http.Request, name string) bool {
	return loaded[strings.ToLower(path.Ext(name))] && !strings.Contains(r.Header.Get("Accept"), "text/html")
}

// Serve answers with f, the file at name. A browser asks for it anew each time and is told that
// it has it by the file's version, not its age: after going back, the older file is the newer
// answer. A page's version is what is in it, any other file's its time and size. A file with a
// hash in its name is kept for a week, no longer, since a name may only look like one.
func Serve(w http.ResponseWriter, r *http.Request, name string, fi fs.FileInfo, f io.ReadSeeker) {
	version := fmt.Sprintf("%x-%x", fi.ModTime().UnixNano(), fi.Size())
	if path.Ext(name) == ".html" {
		sum := sha256.New()
		_, err := io.Copy(sum, f)
		if err == nil {
			_, err = f.Seek(0, io.SeekStart)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		version = fmt.Sprintf("%x", sum.Sum(nil)[:16])
	}
	h := w.Header()
	h.Set("ETag", `"`+version+`"`)
	if h.Get("Cache-Control") == "" {
		h.Set("Cache-Control", "no-cache")
		if isHashed(name) {
			h.Set("Cache-Control", "private, max-age=604800")
		}
	}
	http.ServeContent(w, r, name, time.Time{}, f)
}

const digits = "0123456789"

var ending = regexp.MustCompile(`[.-]([0-9a-f]{8,}|[\w-]{8})\.(?:js|css|woff2)$`)

// isHashed knows the names bundlers give, like main.8f3a9c21.js, main-4GYQYQOE.js and
// index-BkD3f_2a.css, from a person's, like app-settings.js and app-Version2.js.
func isHashed(name string) bool {
	m := ending.FindStringSubmatch(name)
	if m == nil || !strings.ContainsAny(m[1][:len(m[1])-1], digits) {
		return false
	}
	letters := strings.Trim(m[1], digits)
	return letters != "" && strings.Trim(m[1], digits+"abcdef") == "" || strings.ToLower(letters) != letters
}

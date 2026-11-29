package kit

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The template: its migrations make its tables on an empty database, api.go is the one file
// that registers a route, and every snippet in its DESIGN.md and AGENTS.md is code from one of
// its files, which its build compiles, so the documents can't drift from the code.
func TestTemplate(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := migrate(db, "template/db/migrations"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO items (title, user_id, by_name) VALUES ('Order paper', 'u_1', 'Dana')`); err != nil {
		t.Fatal(err)
	}

	sources := map[string]string{}
	err = filepath.WalkDir("template", func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && d.Name() == "node_modules":
			return fs.SkipDir
		case d.IsDir() || !regexp.MustCompile(`\.(go|ts|css|sql)$`).MatchString(p):
			return nil
		}
		b, err := os.ReadFile(p)
		sources[p] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	routes := regexp.MustCompile(`\b(app|r|router|mux)\.(Get|Post|Put|Patch|Delete|Head|Options|Method|MethodFunc|Handle|HandleFunc|Route|Mount|Group)\(|http\.Handle(Func)?\(`)
	for p, src := range sources {
		if strings.HasSuffix(p, ".go") && p != "template/api.go" && routes.MatchString(src) {
			t.Errorf("%s registers a route: every endpoint is in api.go", p)
		}
		// An app deletes the sample and keeps ui/, so nothing in ui/ may use the app's own code.
		if strings.HasPrefix(p, "template/web/src/app/ui/") && strings.Contains(src, "from '../") {
			t.Errorf("%s imports from the app: the design system must build without the sample", p)
		}
	}

	block := regexp.MustCompile("(?s)```(html|ts|go|css)\n(.*?)```")
	for _, doc := range []string{"template/DESIGN.md", "template/AGENTS.md"} {
		b, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range block.FindAllStringSubmatch(string(b), -1) {
			snippet := lines(m[2])
			found := false
			for _, src := range sources {
				if strings.Contains("\n"+lines(src)+"\n", "\n"+snippet+"\n") {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s has a snippet that is in no file of the template, so nothing builds it:\n%s", doc, m[2])
			}
		}
	}
}

// lines is code as its lines, each trimmed, the empty ones left out.
func lines(code string) string {
	var out []string
	for _, l := range strings.Split(code, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

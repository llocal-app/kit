// llocal-serve runs one kit app for one person, on their own machine or server: llocal's
// sign-in at its smallest. In the app's folder it runs llocal.json's build, migrate and start
// (as llocal-dev does), and stands in front of the app at -addr, where only the person gets
// in, behind one password. It signs who they are into each request with a key of its own
// (the app's LLOCAL_JWKS), always as the app's owner, holding every role llocal.json
// declares, and tells the app that this one person is everyone who may open it. It calls
// llocal.json's schedules on their timetable, opens public_paths to anyone and machine_paths
// to a request with one of its keys, and the app's door for AI agents (/_mcp) to a call with
// one of its tokens.
//
// It keeps its config in config/ and the app's data in app/data/ under -dir: $LLOCAL_SERVE_DIR,
// or llocal-serve/<the app's folder name> in your config folder. With no password set it
// answers this machine only, and a browser signs in through a one-time link it prints. It does
// no TLS: on a server, put it behind a proxy that does, like Caddy, and name the proxy.
//
//	llocal-serve [-addr localhost:8370] [-dir dir] [-build=false]
//	llocal-serve link                   print a link that signs a browser in, once, within 15 minutes
//	llocal-serve build                  run llocal.json's install and build, and stop
//	llocal-serve passwd                 set the password
//	llocal-serve key [name]             make a key for machine_paths, shown once
//	llocal-serve token [name]           make a token for the app's door for AI agents, shown once
//	llocal-serve connect slug address   link an app another llocal-serve runs, like crm https://crm.example.com;
//	                                    it reads the token that one made (llocal-serve token, with this app's slug as
//	                                    its name, which link_roles goes by) from standard input.
//	                                    Whoever holds a token can use every tool of the app it was made for, as its owner
//	llocal-serve mail server from [user]
//	                                    send the app's mail to you through a mail server, like smtp.example.com:587;
//	                                    it reads the user's password from standard input
//	llocal-serve forget name            remove the keys, tokens and linked app of that name
//	llocal-serve set setting value      name, email, url, proxy or plain_http
package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"llocal.app/kit/cmd/internal/run"
	"llocal.app/kit/cmd/internal/siblings"
	"llocal.app/kit/recipe"
)

func main() {
	log.SetFlags(0)
	addr := flag.String("addr", "localhost:8370", "where to serve the app")
	dir := flag.String("dir", os.Getenv("LLOCAL_SERVE_DIR"), "the folder llocal-serve keeps its config and the app's data in (default: llocal-serve/<folder name> in your config folder)")
	build := flag.Bool("build", true, "run llocal.json's build before starting; -build=false when it is built already")
	flag.Parse()
	if *dir == "" {
		home, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		wd, err := os.Getwd()
		if err != nil {
			log.Fatal(err)
		}
		*dir = filepath.Join(home, "llocal-serve", filepath.Base(wd))
	}
	file, data := paths(*dir)
	args := flag.Args()
	switch {
	case len(args) == 0:
		serve(file, data, *addr, *build)
		return
	case args[0] == "build" && len(args) == 1:
		rec := load()
		cmd := exec.Command("/bin/sh", "-c", run.Script(rec.Install, rec.Build))
		cmd.Stdout, cmd.Stderr, cmd.Env = os.Stdout, os.Stderr, append(os.Environ(), recipe.BuildEnv...)
		if err := cmd.Run(); err != nil {
			log.Fatalf("the build failed: %v", err)
		}
		return
	}
	var asked string
	switch {
	case args[0] == "passwd" && len(args) == 1:
		asked = ask("New password: ")
		if terminal() && ask("Again: ") != asked {
			log.Fatal("The two didn't match, so the password is as it was.")
		}
		if len([]rune(asked)) < 12 {
			log.Fatal("Use at least 12 characters: the password is all that keeps others out.")
		}
	case args[0] == "connect" && len(args) == 3:
		asked = ask("Its token, which gives full use of that app's tools: ")
	case args[0] == "mail" && len(args) == 4:
		asked = ask("The mail server's password: ")
	}
	if err := update(file, func(c *config) error { return command(file, c, args, asked) }); err != nil {
		log.Fatal(err)
	}
}

// command makes the change args ask for to c, with asked, the secret the person gave for it,
// and says what it did.
func command(file string, c *config, args []string, asked string) error {
	switch {
	case args[0] == "passwd" && len(args) == 1:
		c.Password = passwordHash(asked)
		fmt.Println("Password set. Anyone signed in before is signed out, and every browser forgotten.")
	case (args[0] == "key" || args[0] == "token") && len(args) <= 2:
		list := &c.Keys
		if args[0] == "token" {
			list = &c.Tokens
		}
		name := fmt.Sprintf("%s-%d", map[string]string{"key": "key", "token": "agent"}[args[0]], len(*list)+1)
		if len(args) == 2 {
			name = args[1]
		}
		shown, s := newSecret(name)
		*list = append(*list, s)
		at := linkURL(file, c)
		if args[0] == "key" {
			fmt.Printf("%s\n\nShown once: llocal-serve keeps only its hash. Send it in the X-LLocal-Key header; it opens llocal.json's machine_paths. llocal-serve forget %s removes it.\n", shown, name)
		} else {
			fmt.Printf("%s\n\nShown once: llocal-serve keeps only its hash. An AI agent sends it as Authorization: Bearer, at %s%s. In Claude Code:\n\n  claude mcp add --transport http %s %s%s --header \"Authorization: Bearer %s\"\n\nllocal-serve forget %s removes it.\n",
				shown, at, recipe.Door, name, at, recipe.Door, shown, name)
		}
	case args[0] == "link" && len(args) == 1:
		fmt.Printf("%s/_llocal/login?link=%s\n\nOpens the app as you in one browser, once, within 15 minutes.\n", linkURL(file, c), c.newLink(time.Now()))
	case args[0] == "connect" && len(args) == 3:
		at, err := siblingAt(args[2])
		if err != nil {
			return err
		}
		c.Linked = append(slices.DeleteFunc(c.Linked, func(l siblings.Sibling) bool { return l.Slug == args[1] }), siblings.Sibling{Slug: args[1], Address: at, Token: asked})
		fmt.Printf("%[1]s is linked. For it to call this app too, run llocal-serve token %[1]s here and llocal-serve connect there.\n", args[1])
	case args[0] == "mail" && (len(args) == 3 || len(args) == 4):
		c.Mail = &mailServer{Server: args[1], From: args[2], Password: asked}
		if len(args) == 4 {
			c.Mail.User = args[3]
		}
		fmt.Println("The app's mail to you goes out through " + args[1] + ".")
	case args[0] == "forget" && len(args) == 2:
		n := len(c.Keys) + len(c.Tokens) + len(c.Linked)
		named := func(s secret) bool { return s.Name == args[1] }
		c.Keys, c.Tokens = slices.DeleteFunc(c.Keys, named), slices.DeleteFunc(c.Tokens, named)
		c.Linked = slices.DeleteFunc(c.Linked, func(l siblings.Sibling) bool { return l.Slug == args[1] })
		if n == len(c.Keys)+len(c.Tokens)+len(c.Linked) {
			return fmt.Errorf("No key, token or linked app is named %q.", args[1])
		}
		fmt.Printf("%q no longer opens anything.\n", args[1])
	case args[0] == "set" && len(args) == 3:
		v := args[2]
		switch args[1] {
		case "name":
			c.Name = v
		case "email":
			c.Email = v
		case "url":
			c.URL = v
			fmt.Println("Start llocal-serve again to use it.")
		case "proxy":
			c.Proxy = v
		case "plain_http":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("plain_http is true or false.")
			}
			c.PlainHTTP = b
		default:
			return fmt.Errorf("llocal-serve sets name, email, url, proxy or plain_http, not %q.", args[1])
		}
		return c.validate(file)
	default:
		return fmt.Errorf("Usage: llocal-serve [-addr localhost:8370] [-dir dir] [-build=false] | build | link | passwd | key [name] | token [name] | connect slug address | mail server from [user] | forget name | set setting value")
	}
	return nil
}

func load() *recipe.Recipe {
	rec, err := recipe.Load("llocal.json")
	if err != nil {
		log.Fatal(err)
	}
	if rec.Shape == "static" {
		log.Fatal("A static app has no server to run: serve its folder with any web server.")
	}
	return rec
}

// paths are where, under dir, the config file and the app's data folder are: apart, so the
// app's data folder holds nothing of llocal-serve's, and nor does the folder beside it.
func paths(dir string) (config, data string) {
	return filepath.Join(dir, "config", "llocal-serve.json"), filepath.Join(dir, "app", "data")
}

func serve(file, data, addr string, build bool) {
	rec := load()
	var c *config
	var link string
	err := update(file, func(x *config) error {
		if x.Password == "" {
			link = x.newLink(time.Now())
		}
		c = x
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		log.Fatal(err)
	}
	ip := net.ParseIP(host)
	loopback := host == "localhost" || ip != nil && ip.IsLoopback()
	if c.Password == "" && !loopback {
		log.Fatalf("-addr %s reaches beyond this machine, and no password is set: set one first with llocal-serve passwd", addr)
	}
	scheds, err := parseSchedules(rec)
	if err != nil {
		log.Fatal(err)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	u, _ := c.url()
	if u == nil {
		u = &url.URL{Scheme: "http", Host: net.JoinHostPort("localhost", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))}
	}
	if err := writeAddress(file, u.String()); err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		log.Fatal(err)
	}
	steps := []string{rec.Migrate, rec.Start}
	if build {
		steps = append([]string{rec.Build}, steps...)
		if _, err := os.Stat(rec.Static); rec.Static != "" && os.IsNotExist(err) {
			steps = append([]string{rec.Install}, steps...)
		}
	}
	to := &url.URL{Scheme: "http"}
	s := newServer(file, c, rec, u, to, loopback)
	app := run.Start(steps,
		"LLOCAL_URL="+u.String(),
		"LLOCAL_DATA="+data,
		"LLOCAL_JWKS="+string(s.keys().JWKS()),
		"LLOCAL_LINK="+s.links.Listen(),
	)
	to.Host = app.Addr
	go func() {
		app.Ready(rec)
		s.ready.Store(true)
		s.tell()
		s.alarms.Keep(s.alarm)
	}()
	go s.schedules(scheds)
	log.Printf("The app is at %s, its data in %s.", u, data)
	if link != "" {
		log.Printf("No password is set, so llocal-serve answers this machine only. Open this once, within 15 minutes, to sign in (llocal-serve link prints another):\n\n  %s/_llocal/login?link=%s\n\nTo reach it from other machines, set a password: llocal-serve passwd", u, link)
	}
	log.Fatal(httpServer(s).Serve(ln))
}

// httpServer gives a request's headers 10 seconds to arrive, and an idle connection two
// minutes. ServeHTTP bounds the time a body takes.
func httpServer(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
}

var stdin = bufio.NewReader(os.Stdin)

func terminal() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// ask reads a line from the person, unseen at a terminal.
func ask(prompt string) string {
	if terminal() {
		fmt.Fprint(os.Stderr, prompt)
		stty := func(arg string) error {
			cmd := exec.Command("stty", arg)
			cmd.Stdin = os.Stdin
			return cmd.Run()
		}
		if err := stty("-echo"); err != nil {
			log.Fatalf("stty can't hide what you type: %v", err)
		}
		defer fmt.Fprintln(os.Stderr)
		defer stty("echo")
	}
	line, err := stdin.ReadString('\n')
	if err != nil && line == "" {
		log.Fatal("Nothing was given.")
	}
	return strings.TrimRight(line, "\r\n")
}

package kit

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"

	"llocal.app/kit/link"
	"llocal.app/kit/recipe"
)

// Tool is one thing a person's AI agent, or a linked app, can do in the app: one of the app's
// routes, named and described for a model. App.Tool gives it to them.
type Tool struct {
	// Name is what an agent calls it by: lowercase letters, digits and underscores, like
	// add_note.
	Name string
	// Title is its name for people, like "Add a note".
	Title string
	// Description tells the agent what it does, when to use it and what it answers.
	Description string
	// Input is a struct whose fields are the tool's arguments, named by their json tags and
	// described by their jsonschema tags; nil for a tool that takes none. A field that is a
	// pointer or has omitempty may be left out. Where a struct can't say it, Input is the
	// arguments' JSON schema itself, as a json.RawMessage.
	Input any
}

// Tool gives one of the app's routes to people's AI agents as a tool. route is its method
// and path as registered, like "POST /api/notes" or "PATCH /api/items/{id}". A call is a
// request to that route as the person the agent works for, through everything a browser's
// request goes through, so a tool does what that person may do in the app and no more. Its
// arguments fill the path's {names}; the rest are the query string of a GET or a DELETE, and
// the JSON body of anything else. What the route answers is the tool's answer, and an answer
// of 400 or more, which a route gives as a sentence, is the tool's failure.
//
// A tool on a GET reads: an AI agent may call it without asking its person, and the kit
// refuses any write it makes with the request's context (Reading). Every other tool changes
// things.
//
//	app.Post("/api/notes", addNote(app))
//	app.Tool("POST /api/notes", kit.Tool{Name: "add_note", Title: "Add a note",
//		Description: "Adds a note, signed with the person's name.", Input: noteInput{}})
//
// The kit serves the tools as MCP at /_mcp, which answers only a person's agent or a linked
// app, sent by llocal. A linked app's call with nobody present has a CurrentMachine and no
// CurrentUser. A tool named like one of link.Words is how llocal asks the app from the
// person's others, as search and cards do (STANDARD.md). A mistake in a tool stops the app at start.
func (a *App) Tool(route string, t Tool) {
	if err := a.addTool(route, t); err != nil {
		log.Fatalf("tool %q: %v", t.Name, err)
	}
}

// Reading says the request is a tool that reads, called through the app's door: a write it
// makes with its context is refused. A route that records a person on their first visit
// skips that here.
func Reading(r *http.Request) bool { return r.Context().Value(readingKey{}) != nil }

// tool is a Tool as MCP lists it, and its route.
type tool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations struct {
		Reads bool `json:"readOnlyHint"`
	} `json:"annotations"`
	// Meta names the route a call is a request to, so what stands in front of the app can
	// hold the person to the rules on the path the call will reach.
	Meta            map[string]string `json:"_meta"`
	method, pattern string
}

// RouteMeta is the key, in a listed tool's _meta, of the route a call to it is a request to,
// like "PATCH /api/items/{id}": its arguments fill the path's {names}.
const RouteMeta = link.RouteMeta

const (
	// protocol is the MCP revision the door speaks, in which every request stands alone.
	protocol = "2026-07-28"
	// toolCap is the most a tool answers with: about what a model takes in at once.
	toolCap = 32 << 10
)

var (
	// older are the revisions that open with initialize, which the door also answers.
	older    = []string{"2025-11-25", "2025-06-18", "2025-03-26"}
	toolName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,47}$`)
)

func (a *App) addTool(route string, t Tool) error {
	method, pattern, ok := strings.Cut(route, " ")
	schema, err := inputSchema(t.Input)
	switch {
	case !toolName.MatchString(t.Name):
		return errors.New("its name must be lowercase letters, digits and underscores, like add_note")
	case slices.ContainsFunc(a.tools, func(o *tool) bool { return o.Name == t.Name }):
		return errors.New("another tool has that name")
	case strings.TrimSpace(t.Description) == "":
		return errors.New("it needs a description, which tells an AI agent what it does and when to use it")
	case !ok || !strings.HasPrefix(pattern, "/"):
		return fmt.Errorf("its route %q must be a method and a path, like POST /api/notes", route)
	case err != nil:
		return err
	}
	fields, _ := schema["properties"].(map[string]any)
	for _, h := range recipe.Holes(pattern) {
		if fields[h] == nil {
			return fmt.Errorf("its route has {%s}, so its Input needs a field named %s", h, h)
		}
	}
	added := &tool{Name: t.Name, Title: t.Title, Description: t.Description, InputSchema: schema, Meta: map[string]string{RouteMeta: route}, method: method, pattern: pattern}
	added.Annotations.Reads = method == http.MethodGet
	a.tools = append(a.tools, added)
	return nil
}

// inputSchema is the JSON schema of a tool's arguments.
func inputSchema(in any) (map[string]any, error) {
	switch in := in.(type) {
	case nil:
		return map[string]any{"type": "object", "additionalProperties": false}, nil
	case json.RawMessage:
		var s map[string]any
		if err := json.Unmarshal(in, &s); err != nil || s["type"] != "object" {
			return nil, errors.New(`its Input, as a JSON schema, must be an object with "type": "object"`)
		}
		return s, nil
	}
	t := reflect.TypeOf(in)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil, errors.New("its Input must be a struct whose fields are its arguments, or their JSON schema as a json.RawMessage")
	}
	s := schemaOf(t)
	s["additionalProperties"] = false
	return s, nil
}

func schemaOf(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch k := t.Kind(); {
	case t == reflect.TypeFor[time.Time]():
		return map[string]any{"type": "string", "format": "date-time"}
	case k == reflect.Bool:
		return map[string]any{"type": "boolean"}
	case k >= reflect.Int && k <= reflect.Uintptr:
		return map[string]any{"type": "integer"}
	case k == reflect.Float32 || k == reflect.Float64:
		return map[string]any{"type": "number"}
	case k == reflect.String:
		return map[string]any{"type": "string"}
	case k == reflect.Slice || k == reflect.Array:
		return map[string]any{"type": "array", "items": schemaOf(t.Elem())}
	case k == reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": schemaOf(t.Elem())}
	case k != reflect.Struct:
		return map[string]any{}
	}
	fields, required := map[string]any{}, []string{}
	for _, f := range reflect.VisibleFields(t) {
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || f.Anonymous || name == "-" {
			continue
		}
		name = cmp.Or(name, f.Name)
		field := schemaOf(f.Type)
		if d := f.Tag.Get("jsonschema"); d != "" {
			field["description"] = d
		}
		fields[name] = field
		if f.Type.Kind() != reflect.Pointer && !strings.Contains(opts, "omit") {
			required = append(required, name)
		}
	}
	return map[string]any{"type": "object", "properties": fields, "required": required}
}

// bind finds each tool's route among the app's own, and notes for llocal's checker the
// routes that change things and no tool calls.
func (a *App) bind() error {
	routes := map[string]bool{}
	chi.Walk(a, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		routes[method+" "+route] = true
		return nil
	})
	for _, t := range a.tools {
		route := t.method + " " + t.pattern
		if !routes[route] {
			return fmt.Errorf("tool %q: the app has no route %s: give app.Tool a route as it is registered, like POST /api/notes", t.Name, route)
		}
		delete(routes, route)
	}
	var untooled []string
	for route := range routes {
		if method, path, _ := strings.Cut(route, " "); !strings.HasPrefix(path, "/_llocal/") && slices.Contains([]string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}, method) {
			untooled = append(untooled, route)
		}
	}
	slices.Sort(untooled)
	a.untooled = strings.Join(untooled, ", ")
	return nil
}

// door serves the app's tools at /_mcp as MCP over Streamable HTTP, each POST answered by
// itself with one JSON object. It answers only what llocal sent it: a person's AI agent, a
// linked app, for a person or with nobody present, and one of link.Words for a person.
func (a *App) door(next http.Handler) http.Handler {
	checked := os.Getenv("LLOCAL_CHECK") != ""
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != recipe.Door {
			next.ServeHTTP(w, r)
			return
		}
		u := CurrentUser(r)
		forPerson := u != nil && (u.Agent != "" || u.Via != "" || word(r) != "")
		switch {
		case r.Method != http.MethodPost:
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "The app's tools take a POST for each call.", http.StatusMethodNotAllowed)
			return
		case !forPerson && CurrentMachine(r) == nil:
			http.Error(w, "The app's tools answer only a person's AI agent or a linked app, which llocal sends.", http.StatusForbidden)
			return
		case r.Header.Get("Origin") != "" && r.Header.Get("Origin") != a.origin:
			http.Error(w, "Another site started this request.", http.StatusForbidden)
			return
		}
		if checked {
			w.Header().Set("X-LLocal-Untooled", a.untooled)
		}
		a.rpc(w, r)
	})
}

// word is the one of link.Words that llocal asks with r for a person, which opens only the tool
// of that name, or "".
func word(r *http.Request) string {
	w, _ := r.Context().Value(wordKey{}).(string)
	return w
}

// rpcError is a JSON-RPC error.
type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// rpc answers one MCP request: initialize, tools/list, tools/call and the few beside them.
func (a *App) rpc(w http.ResponseWriter, r *http.Request) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
			Version   string         `json:"protocolVersion"`
			Meta      struct {
				Version string `json:"io.modelcontextprotocol/protocolVersion"`
			} `json:"_meta"`
		} `json:"params"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m.Method == "" {
		reply(w, http.StatusBadRequest, nil, nil, &rpcError{Code: -32600, Message: "Send one JSON-RPC request of up to 1 MB."})
		return
	}
	if m.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	// A request that carries its protocol version stands alone, and its headers must agree
	// with it. One that doesn't comes from a client that opened with initialize.
	versions := append([]string{protocol}, older...)
	sent, alone := r.Header.Get("Mcp-Protocol-Version"), m.Params.Meta.Version
	if alone != "" || sent >= protocol {
		switch {
		case sent != alone || r.Header.Get("Mcp-Method") != m.Method || m.Method == "tools/call" && named(r.Header.Get("Mcp-Name")) != m.Params.Name:
			reply(w, http.StatusBadRequest, m.ID, nil, &rpcError{Code: -32020, Message: "The Mcp-Protocol-Version, Mcp-Method and Mcp-Name headers must say what the request's body says."})
			return
		case alone != protocol:
			reply(w, http.StatusBadRequest, m.ID, nil, &rpcError{Code: -32022, Message: "Unsupported protocol version", Data: map[string]any{"supported": versions, "requested": alone}})
			return
		}
	}
	info := map[string]string{"name": a.audience, "version": "1"}
	capabilities := map[string]any{"tools": map[string]any{}}
	const fresh = 5 * 60 * 1000
	var result map[string]any
	switch m.Method {
	case "initialize":
		v := m.Params.Version
		if !slices.Contains(older, v) {
			v = older[0]
		}
		result = map[string]any{"protocolVersion": v, "capabilities": capabilities, "serverInfo": info}
	case "ping":
		result = map[string]any{}
	case "server/discover":
		result = map[string]any{"supportedVersions": versions, "capabilities": capabilities, "ttlMs": fresh, "cacheScope": "public"}
	case "tools/list":
		result = map[string]any{"tools": a.tools, "ttlMs": fresh, "cacheScope": "public"}
	case "tools/call":
		i := slices.IndexFunc(a.tools, func(t *tool) bool { return t.Name == m.Params.Name })
		if i < 0 || word(r) != "" && (m.Params.Name != word(r) || !a.tools[i].Annotations.Reads) {
			reply(w, http.StatusOK, m.ID, nil, &rpcError{Code: -32602, Message: "Unknown tool: " + m.Params.Name})
			return
		}
		text, failed := a.call(r, a.tools[i], m.Params.Arguments)
		result = map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": failed}
	default:
		status := http.StatusOK
		if alone != "" {
			status = http.StatusNotFound
		}
		reply(w, status, m.ID, nil, &rpcError{Code: -32601, Message: "Method not found: " + m.Method})
		return
	}
	result["resultType"] = "complete"
	result["_meta"] = map[string]any{"io.modelcontextprotocol/serverInfo": info}
	reply(w, http.StatusOK, m.ID, result, nil)
}

func reply(w http.ResponseWriter, status int, id json.RawMessage, result map[string]any, e *rpcError) {
	JSON(w, status, struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id,omitempty"`
		Result  map[string]any  `json:"result,omitempty"`
		Error   *rpcError       `json:"error,omitempty"`
	}{"2.0", id, result, e})
}

// named is the value of an Mcp-Name header, which a client may send in base64.
func named(v string) string {
	if b, ok := strings.CutPrefix(v, "=?base64?"); ok && strings.HasSuffix(b, "?=") {
		if name, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(b, "?=")); err == nil {
			return string(name)
		}
	}
	return v
}

// call runs a tool: a request to its route as the person r came for, through the app's own
// router. It answers what to tell the agent, and whether the tool failed.
func (a *App) call(r *http.Request, t *tool, arguments map[string]any) (string, bool) {
	path, args, missing := recipe.Fill(t.pattern, arguments)
	if missing != "" {
		return fmt.Sprintf("%s needs %s.", t.Name, missing), true
	}
	var body io.Reader = http.NoBody
	if t.method == http.MethodGet || t.method == http.MethodDelete {
		q := url.Values{}
		for k, v := range args {
			list, ok := v.([]any)
			if !ok && v != nil {
				list = []any{v}
			}
			for _, v := range list {
				if recipe.Plain(v) == "" && v != "" {
					return fmt.Sprintf("%s takes %s as text, a number, true or false, or a list of them.", t.Name, k), true
				}
				q.Add(k, recipe.Plain(v))
			}
		}
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
	} else {
		b, _ := json.Marshal(args)
		body = bytes.NewReader(b)
	}
	// The app's router routes the request afresh, not as a part of the one to the door.
	ctx := context.WithValue(r.Context(), chi.RouteCtxKey, nil)
	var wrote atomic.Bool
	if t.Annotations.Reads {
		ctx = context.WithValue(ctx, readingKey{}, &wrote)
	}
	req, _ := http.NewRequestWithContext(ctx, t.method, path, body)
	req.Header.Set("Content-Type", "application/json")
	req.Host, req.RemoteAddr = r.Host, r.RemoteAddr
	res := &answer{header: http.Header{}}
	a.ServeHTTP(res, req)
	said := strings.TrimSpace(res.body.String())
	switch {
	case wrote.Load():
		return t.Name + " only reads, and it tried to write to the app's database, which was refused. That is a fault in the app: tell its owner.", true
	case res.status >= http.StatusInternalServerError:
		return fmt.Sprintf("The app failed to do this (it answered %d). Try again in a moment, and tell the app's owner if it keeps failing.", res.status), true
	case res.status >= http.StatusBadRequest:
		return cmp.Or(said, http.StatusText(res.status)), true
	case res.size > toolCap && t.Annotations.Reads:
		return "That is more than an AI agent can take in at once (over 32 KB). Narrow the ask with this tool's arguments, like a search or a smaller range.", true
	case res.size > toolCap:
		return "Done. The app's answer is left out: it is too long to pass on (over 32 KB).", false
	}
	return cmp.Or(said, "Done."), false
}

// answer is what a tool's route answered, its body kept up to the cap.
type answer struct {
	header http.Header
	status int
	body   bytes.Buffer
	size   int
}

func (a *answer) Header() http.Header { return a.header }

func (a *answer) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
}

func (a *answer) Write(p []byte) (int, error) {
	a.WriteHeader(http.StatusOK)
	a.size += len(p)
	a.body.Write(p[:min(len(p), toolCap-a.body.Len())])
	return len(p), nil
}

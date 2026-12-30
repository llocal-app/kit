package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"llocal.app/kit/identity"
	"llocal.app/kit/recipe"
)

// The checker calls an app's tools as the AI agent of a person the app has never seen, in
// the protocol's newest form, in which each request stands alone.
const (
	agentID    = "u_llocal_check_agent"
	agentName  = "llocal-check"
	agentEmail = "agent@llocal.app"
	protocol   = "2026-07-28"
)

// listed is a tool as the app's door lists it.
type listed struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema struct {
		Type       string `json:"type"`
		Properties map[string]struct {
			Type any `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	} `json:"inputSchema"`
	Annotations struct {
		Reads bool `json:"readOnlyHint"`
	} `json:"annotations"`
}

// tools checks the app's door for people's AI agents: it answers, each tool has a
// description and says what arguments it takes, and, in a standard app, a tool that reads
// takes no turn at the database's writer, called with something for each argument it needs.
// An app whose routes change things and that has no tools is warned, not failed.
func (c *checker) tools(ctx context.Context, db string) {
	door := c.rec.DoorPath()
	var routes []string
	for _, r := range c.survey.Routes {
		if m := strings.ToUpper(r.Method); m != "" && m != http.MethodGet && r.Removed == "" && !loginRoute.MatchString(r.Path) {
			routes = append(routes, m+" "+r.Path)
		}
	}
	res := Result{Name: "tools", OK: true}
	defer func() {
		if door != "" || res.Warn != "" {
			c.report.Checks = append(c.report.Checks, res)
		}
	}()
	fail := func(format string, a ...any) { res.OK, res.Reason = false, fmt.Sprintf(format, a...) }
	var list struct {
		Tools []listed `json:"tools"`
	}
	if door != "" {
		if c.rec.Shape == "standard" {
			if err := c.name(ctx); err != nil {
				fail("the kit didn't take the list of the app's people at %s: %v", identity.PeoplePath, err)
				return
			}
		}
		header, err := c.ask(ctx, door, "tools/list", map[string]any{}, &list)
		if err != nil {
			hint := `it must answer MCP's tools/list and tools/call, each POST by itself with one JSON object ("Tools for AI agents" in llocal.app/agent.md)`
			if c.rec.Shape == "standard" {
				hint = "the kit serves it, so update the kit: go get llocal.app/kit@latest"
			}
			fail("the app's door for AI agents, POST %s, didn't answer tools/list (%v): %s", door, err, hint)
			return
		}
		if c.rec.Shape == "standard" {
			routes = strings.Split(header.Get("X-LLocal-Untooled"), ", ")
		}
	}
	// A schedule's route and a webhook's are llocal's and a machine's to call, never a person's.
	routes = slices.DeleteFunc(routes, func(route string) bool {
		_, p, _ := strings.Cut(route, " ")
		return p == "" || slices.ContainsFunc(c.rec.Schedules, func(s recipe.Schedule) bool { return s.Path == p }) ||
			slices.ContainsFunc(c.rec.MachinePaths, func(mp string) bool { return p == mp || strings.HasPrefix(p, strings.TrimSuffix(mp, "/")+"/") })
	})
	if len(list.Tools) == 0 && len(routes) > 0 {
		how := `serve MCP from the app and name its path as "mcp" in llocal.json`
		if c.rec.Shape == "standard" {
			how = "give each such route one with app.Tool"
		}
		res.Warn = fmt.Sprintf(`the app has no tools for people's AI agents, and it has routes that change things, like %s: what a person can do in the app, their agent should be able to do through a tool, so %s ("Tools for AI agents" in llocal.app/agent.md)`, routes[0], how)
		return
	}
	for _, t := range list.Tools {
		switch {
		case t.Description == "":
			fail("tool %s has no description: say what it does and when to use it, for an AI agent to read", t.Name)
			return
		case t.InputSchema.Type != "object":
			fail(`tool %s doesn't say what arguments it takes: give it an input schema with "type": "object"`, t.Name)
			return
		}
	}
	if c.rec.Shape != "standard" {
		return
	}
	wrote, done, err := c.watch(ctx, db)
	if err != nil {
		fail("%v", err)
		return
	}
	defer done()
	for _, t := range list.Tools {
		if !t.Annotations.Reads {
			continue
		}
		args := map[string]any{}
		for _, name := range t.InputSchema.Required {
			switch t.InputSchema.Properties[name].Type {
			case "integer", "number":
				args[name] = 1
			case "boolean":
				args[name] = false
			case "array":
				args[name] = []any{}
			case "object":
				args[name] = map[string]any{}
			default:
				args[name] = "1"
			}
		}
		if _, err := c.ask(ctx, door, "tools/call", map[string]any{"name": t.Name, "arguments": args}, &struct{}{}); err != nil {
			fail("tool %s didn't answer a call: %v", t.Name, err)
			return
		}
		switch w, err := wrote(); {
		case err != nil:
			fail("%v", err)
			return
		case w:
			fail("tool %s reads (its route is a GET) but wrote to the database, called for a person the app hasn't seen: a tool that reads never writes, since an AI agent may call it without asking, so the kit refuses the write; record a person in the routes that change things, and where a GET records them on their first visit, skip that when kit.Reading(r)", t.Name)
			return
		}
	}
}

// name tells the kit that the agent's person is one of the app's, as llocal does before it lets an
// agent in: an app has nothing for somebody who isn't on that list, and lists no tool for them.
func (c *checker) name(ctx context.Context) error {
	body, _ := json.Marshal(map[string]any{"groups": []any{}, "forgotten": []any{}, "people": []map[string]any{
		{"id": agentID, "name": checkName, "email": agentEmail, "owner": true, "roles": []string{}, "groups": []string{}}}})
	now := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+identity.PeoplePath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set(identity.PeopleHeader, identity.SignPeople("check", c.key, identity.People{
		Audience: c.audience, Digest: identity.Digest(body), IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix()}))
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("it answered %d", resp.StatusCode)
	}
	return nil
}

// ask sends the app's door one MCP request, signed in as the checker's agent, and reads its
// result into v. It answers the reply's headers.
func (c *checker) ask(ctx context.Context, door, method string, params map[string]any, v any) (http.Header, error) {
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    protocol,
		"io.modelcontextprotocol/clientInfo":         map[string]string{"name": agentName, "version": "1"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+door, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", protocol)
	req.Header.Set("Mcp-Method", method)
	if name, ok := params["name"].(string); ok {
		req.Header.Set("Mcp-Name", name)
	}
	now := time.Now()
	identity.Set(req.Header, "check", c.key, identity.Claims{
		Subject: agentID, Audience: c.audience, IssuedAt: now.Unix(), Expires: now.Add(time.Minute).Unix(),
		Email: agentEmail, Name: checkName, Groups: []string{}, Company: "c_llocal_check", Agent: agentName, Owner: true,
	})
	by := client
	if method == "tools/call" {
		by = patient
	}
	resp, err := by.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	var m struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); kind != "application/json" || json.Unmarshal(b, &m) != nil {
		return nil, fmt.Errorf("it answered %d, not with JSON: %s", resp.StatusCode, firstLine(b))
	}
	if m.Error != nil {
		return nil, errors.New(clip(m.Error.Message))
	}
	return resp.Header, json.Unmarshal(m.Result, v)
}

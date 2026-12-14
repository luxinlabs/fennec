package board

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testStore(t *testing.T) Store {
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	return Store{Home: t.TempDir(), Now: func() time.Time { now = now.Add(time.Second); return now }}
}

func TestRequestLifecycle(t *testing.T) {
	s := testStore(t)
	p, err := s.CreateProject(Project{Name: "Fennec", Org: "runta"})
	if err != nil || p.ID != "fennec" || p.Key != "FEN" || p.Next != 1 {
		t.Fatal(p, err)
	}
	if _, err := s.CreateProject(Project{Name: "Fennec"}); !errors.Is(err, ErrNameTaken) {
		t.Fatal(err)
	}
	s.RunID = RunIDs("cone-leaf", "dreamy-meadow")
	r, err := s.CreateRequest("fennec", "jordan", "Projects page overflows", "On iPhone it scrolls sideways.")
	if err != nil || r.Number != 1 || r.Status != Working || r.Session != "cone-leaf" || r.Agent != "claude" || r.Delivered != 1 || !r.Starting() {
		t.Fatal(r, err)
	}
	if r2, _ := s.CreateRequest("fennec", "jordan", "Second", ""); r2.Number != 2 || r2.Messages[0].Body != "Second" || r2.Session != "dreamy-meadow" {
		t.Fatal(r2)
	}
	if r, err = s.Reply("fennec", 1, "claude", "claude", "Fixed."); err != nil || r.Status != NeedsYou || r.Delivered != 2 {
		t.Fatal(r, err)
	}
	if r, err = s.Reply("fennec", 1, "jordan", "", "Also Chrome?"); err != nil || r.Status != NeedsYou || r.Session != "cone-leaf" {
		t.Fatal(r, err)
	}
	if r, err = s.Release("fennec", 1, "cone-leaf"); err != nil || r.Session != "" || r.Status != NeedsYou {
		t.Fatal(r, err)
	}
	if r, err = s.Change("fennec", 1, Resolved); err != nil || r.Status != Resolved {
		t.Fatal(r, err)
	}
	if r, err = s.Change("fennec", 1, NeedsYou); err != nil || r.Status != NeedsYou {
		t.Fatal(r, err)
	}
	list, err := s.Requests("fennec")
	if err != nil || len(list) != 2 || list[0].Number != 1 || list[0].Replies != 2 || list[0].Latest.Body != "Also Chrome?" || list[0].Messages != nil {
		t.Fatal(list, err)
	}
	q, err := s.Running()
	if err != nil || len(q) != 1 || q[0].Project != "fennec" || q[0].Working != 1 || len(q[0].Active) != 1 || q[0].Active[0].Number != 2 || len(q[0].Active[0].Messages) != 1 {
		t.Fatal(q, err)
	}
	found, n, err := s.Find("fen-2")
	if err != nil || found.ID != "fennec" || n != 2 {
		t.Fatal(found, n, err)
	}
}

func TestProjectSettingsValidation(t *testing.T) {
	s := testStore(t)
	s.CreateProject(Project{Name: "Stone Age"})
	cases := map[string]string{
		"no worker on":    `{"workers":[{"agent":"claude","on":false}]}`,
		"unknown agent":   `{"workers":[{"agent":"vim","on":true}]}`,
		"key":             `{"key":"fen-1"}`,
		"icon":            `{"icon":"data:text/html;base64,PGI+"}`,
		"repository":      `{"repository":"https://github.com/a/b"}`,
		"color":           `{"color":"red"}`,
		"empty name":      `{"name":"  "}`,
		"unknown setting": `{"next": "x"}`,
	}
	for name, change := range cases {
		if _, err := s.UpdateProject("stone-age", json.RawMessage(change)); err == nil {
			t.Error(name, "accepted")
		}
	}
	p, err := s.UpdateProject("stone-age", json.RawMessage(`{"key":"STA","queue":5,"next":99,"id":"x","icon":"data:image/png;base64,iVBORw0KGgo=","workers":[{"agent":"codex","model":"GPT-5","on":true}]}`))
	if err != nil || p.Key != "STA" || p.Next != 1 || p.ID != "stone-age" || p.Workers[0].Agent != "codex" {
		t.Fatal(p, err)
	}
	if KeyFrom("runta.com") != "RUN" || KeyFrom("--") != "P" {
		t.Fatal(KeyFrom("runta.com"), KeyFrom("--"))
	}
}

const concept = `---
type: Playbook
title: "fen attach stuck at handshake: EOF"
description: Steps learned from FEN-40.
tags: [ssh, attach]
sources:
  - FEN-40
generated: {by: claude-code, at: 2026-11-18T09:12:00Z}
status: draft
custom: kept
---
1. Check the relay.
`

func TestKnowledge(t *testing.T) {
	s := testStore(t)
	s.CreateProject(Project{Name: "Fennec"})
	dir := filepath.Join(s.KnowledgePath("fennec"), "runbooks")
	os.MkdirAll(dir, 0700)
	os.WriteFile(filepath.Join(dir, "attach-eof.md"), []byte(concept), 0600)
	os.WriteFile(filepath.Join(dir, "no-type.md"), []byte("---\ntitle: x\n---\n"), 0600)
	os.WriteFile(filepath.Join(s.KnowledgePath("fennec"), "INDEX.md"), []byte("# Index\n"), 0600)
	list, err := s.Knowledge("fennec")
	// FEN-449: the fixed TASTE comes first, created when missing.
	// FEN-454: the global TASTE before it.
	if err != nil || len(list) != 4 || list[0].ID != "GLOBAL_TASTE" || !list[0].Global || list[1].ID != "TASTE" || !list[1].Fixed ||
		list[3].ID != "runbooks/no-type" || list[3].Title != "x" || list[3].Fixed {
		t.Fatal(list, err)
	}
	c := list[2]
	if c.ID != "runbooks/attach-eof" || c.Title != "fen attach stuck at handshake: EOF" || c.Status != "draft" || c.GeneratedBy != "claude-code" ||
		strings.Join(c.Tags, ",") != "ssh,attach" || strings.Join(c.Sources, ",") != "FEN-40" || c.Body != "1. Check the relay.\n" {
		t.Fatalf("%+v", c)
	}
}

func TestHandlerOverSocket(t *testing.T) {
	s := testStore(t)
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return s.Dial(ctx) }, DisableKeepAlives: true}}
	call := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, "http://board.fennec"+path, bytes.NewBufferString(body))
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out bytes.Buffer
		out.ReadFrom(res.Body)
		return res.StatusCode, out.String()
	}
	if code, body := call("POST", "/v1/projects", `{"name":"Fennec"}`); code != 200 || !strings.Contains(body, `"key":"FEN"`) {
		t.Fatal(code, body)
	}
	if code, _ := call("POST", "/v1/projects/fennec/requests", `{"author":"jordan","title":"Hi"}`); code != 200 {
		t.Fatal(code)
	}
	if code, body := call("GET", "/v1/projects", ""); code != 200 || !strings.Contains(body, `"open":1`) {
		t.Fatal(code, body)
	}
	if code, _ := call("GET", "/v1/projects/fennec/requests/9", ""); code != 404 {
		t.Fatal(code)
	}
	// Requests start when filed (FEN-332): there is no claim route.
	if code, _ := call("POST", "/v1/projects/fennec/requests/1/claim", `{"session":"calm-fox","agent":"claude"}`); code != 404 && code != 405 {
		t.Fatal(code)
	}
	req, _ := http.NewRequest("GET", "http://board.fennec/v1/projects", nil)
	req.Header.Set("Origin", "https://example.com")
	if res, err := client.Do(req); err != nil || res.StatusCode != 403 {
		t.Fatal(res, err)
	}
}

func TestCommandReplies(t *testing.T) {
	s := testStore(t)
	s.CreateProject(Project{Name: "Fennec"})
	s.CreateRequestForAgent("fennec", "jordan", "Hi", "", nil, "codex")
	var out bytes.Buffer
	if err := Command(s.Home, "reply", []string{"FEN-1", "-"}, strings.NewReader("Done.\n"), &out); err != nil {
		t.Fatal(err)
	}
	r, _ := s.Request("fennec", 1)
	if r.Status != NeedsYou || r.Messages[1].Agent != "codex" || r.Messages[1].Body != "Done." {
		t.Fatal(r)
	}
	out.Reset()
	if err := Command(s.Home, "request", []string{"FEN-1"}, nil, &out); err != nil || !strings.Contains(out.String(), "FEN-1: Hi") || !strings.Contains(out.String(), "codex (agent)") {
		t.Fatal(out.String(), err)
	}
	if err := Command(s.Home, "reply", []string{"FEN-9", "x"}, nil, &out); err == nil {
		t.Fatal("replied to a missing request")
	}
}

// FEN-491: a project's dispatch setting is checked, and a project set to
// one agent gives that agent the requests that asked for none.
func TestProjectDispatch(t *testing.T) {
	s := Store{Home: t.TempDir(), Role: "cloud"}
	p, err := s.CreateProject(Project{Name: "Dispatch", Key: "DS", Workers: []Worker{{Agent: "claude", On: true}, {Agent: "codex", On: true}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`{"dispatch":"round-robin"}`, `{"agent":"nobody"}`} {
		if _, err := s.UpdateProject(p.ID, json.RawMessage(bad)); err == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
	if p.FixedAgent() != "" {
		t.Fatalf("default fixed agent %q", p.FixedAgent())
	}
	p, err = s.UpdateProject(p.ID, json.RawMessage(`{"dispatch":"single","agent":"codex"}`))
	if err != nil || p.FixedAgent() != "codex" {
		t.Fatalf("single: %q, %v", p.FixedAgent(), err)
	}
	r, err := s.CreateRequest(p.ID, "jordanlee", "Nobody asked", "b")
	if err != nil || r.Agent != "codex" {
		t.Fatalf("request agent %q, %v", r.Agent, err)
	}
	p, err = s.UpdateProject(p.ID, json.RawMessage(`{"dispatch":"multiple"}`))
	if err != nil || p.FixedAgent() != "" {
		t.Fatalf("multiple: %q, %v", p.FixedAgent(), err)
	}
	r, _ = s.CreateRequest(p.ID, "jordanlee", "Back to the first", "b")
	if r.Agent != "claude" {
		t.Fatalf("multiple request agent %q", r.Agent)
	}
	// #896: the agents to pick among, saved in order, never none, no
	// repeats or unknown agents.
	for _, bad := range []string{`{"agents":[]}`, `{"agents":["kimi","kimi"]}`, `{"agents":["nobody"]}`} {
		if _, err := s.UpdateProject(p.ID, json.RawMessage(bad)); err == nil {
			t.Fatalf("%s accepted", bad)
		}
	}
	p, err = s.UpdateProject(p.ID, json.RawMessage(`{"agents":["kimi","codex"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p, _ = s.Project(p.ID); len(p.Agents) != 2 || p.Agents[0] != "kimi" || p.DefaultAgent() != "kimi" {
		t.Fatalf("reloaded agents %v, default %q", p.Agents, p.DefaultAgent())
	}
	r, _ = s.CreateRequest(p.ID, "jordanlee", "First chosen", "b")
	if r.Agent != "kimi" {
		t.Fatalf("chosen request agent %q", r.Agent)
	}
	if p, err = s.UpdateProject(p.ID, json.RawMessage(`{"name":"Renamed"}`)); err != nil || len(p.Agents) != 2 {
		t.Fatalf("other change dropped agents: %v, %v", p.Agents, err)
	}
}

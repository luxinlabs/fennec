package board

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// FEN-857: the run prompt points at `thread help form` instead of carrying the
// form format, and states the background-wait rules once; no rule is lost.
// FEN-862: commands take the short form from the run handle, the full form is
// spelled out once, and the link/merge/new commands moved to `thread help
// threads`.
func TestRunPromptKeepsRulesWithoutRepeatingThem(t *testing.T) {
	p := Project{ID: "this", Key: "THI", Name: "Fennec"}
	r := Request{Number: 29, Title: "Short", Status: Working, Agent: "agy", Session: "s1", RunLocation: "cloud",
		Messages: []Message{{ID: 1, Author: "jordan", Body: "Do it."}}}
	command := "/root/.local/fennec/bin/fennec-terminal thread"
	prompt := RunPrompt(p, r, command)
	for _, want := range []string{
		"`" + ShortCommand + " form`",
		"`" + ShortCommand + " help form`",
		"relay a native waiting question",
		"request credentials or payment data",
		"A final answer in the agent terminal does not post to this thread",
		"agent-native background completion notification or accepted scheduled wakeup",
		"external systemd/nohup monitor is not one",
		"Do not rely on the request becoming stalled",
		"saying you will continue later keeps nothing running",
		"These commands release the execution slot; do not use them for progress updates",
		"`" + ShortCommand + " progress`",
		"`" + ShortCommand + " reply resolved`",
		"`" + ShortCommand + " read`",
		"$" + RunHandleEnv,
		command + " reply this 29 agy s1 resolved",
		// Threads: search the mirror first, merge a repeat, the rest on demand.
		"projects/this/threads/",
		"Search it (rg, grep) for earlier requests",
		// Reworded when the Queue concept went (FEN-879); the rules stay.
		"Mentioning THI-<n> in your reply links the two threads",
		"merge this request into one it repeats",
		"`" + ShortCommand + " help threads`",
		"file a new request for the person",
		// Credentials on the cloud: what AGENTS.md does not say.
		"restore it yourself as AGENTS.md's Authentication says",
		"sign-in link or one-time code",
		"Never ask for passwords or tokens, never put a token in a message or report",
		"do not ssh/scp/probe hosts you were not given",
		// The owner's request goes to review.
		"never close it yourself",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	for _, moved := range []string{"Field kinds", "question_id", "stepwise", "background-wait exception", "[related|duplicate|none]", "title on the first line", "starts at once", "gh auth login --web"} {
		if strings.Contains(prompt, moved) {
			t.Errorf("prompt still carries %q:\n%s", moved, prompt)
		}
	}
	// The run's full form is spelled out once, as the fallback.
	if n := strings.Count(prompt, command+" "); n != 1 {
		t.Errorf("full command appears %d times:\n%s", n, prompt)
	}
	if n := strings.Count(prompt, " s1"); n != 1 {
		t.Errorf("run token appears %d times", n)
	}
	for _, verb := range []string{"form`", "reply resolved"} {
		if n := strings.Count(prompt, "`"+ShortCommand+" "+verb); n != 1 {
			t.Errorf("%s command appears %d times", verb, n)
		}
	}
}

// FEN-862: what left the prompt is in `thread help threads`.
func TestThreadHelpThreadsCarriesTheCommands(t *testing.T) {
	var out bytes.Buffer
	if err := AgentCommand(t.TempDir(), []string{"help", "threads"}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"FENNEC_THREAD_RUN", "thread link <workspace> <number> <agent> <run> <KEY-n> [related|duplicate|none]", "Mentioning KEY-n in your reply also links them", "thread merge <workspace> <number> <agent> <run> <KEY-n>", "instead of working on it twice", "thread new <workspace> <number> <agent> <run>", "work they ask you to file, or a follow-up you both agreed on", "title is the first line on stdin, its body the rest", "It is theirs, starts at once, and links to this request"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help threads lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := AgentCommand(t.TempDir(), []string{"help"}, strings.NewReader(""), &out); err != nil || !strings.Contains(out.String(), "thread help threads") {
		t.Fatalf("help: %v %s", err, out.String())
	}
	if err := AgentCommand(t.TempDir(), []string{"help", "nothing"}, strings.NewReader(""), &out); err == nil {
		t.Fatal("unknown help topic accepted")
	}
}

// Follow-up and steer prompts end with the scheduler's command and short
// arguments: no run token, and it works in a terminal started before
// fennec-terminal was on PATH.
func TestContinuedPromptsUseTheShortForm(t *testing.T) {
	store := Store{Home: t.TempDir(), RunID: RunIDs("calm-fox", "green-leaf")}
	p, _ := store.CreateProject(Project{Name: "Thread"})
	r, _ := store.CreateRequest(p.ID, "me", "Push", "Push the branch.")
	store.Complete(p.ID, r.Number, "calm-fox", "claude", "Done", NeedsYou)
	r, _ = store.FollowUp(p.ID, r.Number, "me", "And the tag.", nil)
	command := "/root/.local/fennec/bin/fennec-terminal thread"
	for name, got := range map[string]string{
		"follow-up": FollowUpPrompt(p, r, command),
		"steer":     SteerPrompt(p, r, []Message{{Author: "me", Body: "More."}}, command),
	} {
		if strings.Contains(got, "green-leaf") || strings.Contains(got, " "+p.ID+" 1 ") {
			t.Errorf("%s spells out the run:\n%s", name, got)
		}
		for _, want := range []string{command + " reply resolved|you|failed", command + " progress (stdin)", "keep an agent-native wait", "do not close it with done", credentialHint} {
			if !strings.Contains(got, want) {
				t.Errorf("%s lacks %q:\n%s", name, want, got)
			}
		}
	}
}

func TestRunHandleRoundTripsAndRejectsJunk(t *testing.T) {
	for _, h := range []RunHandle{{Project: "fennec-c98514", Number: 862, Agent: "claude", Session: "c6c9"}, {Project: "p", Number: 1, Agent: "kimi", Session: "s", Scope: "ns1"}} {
		got, err := ParseRunHandle(h.String())
		if err != nil || got != h {
			t.Fatalf("%v -> %v %v", h, got, err)
		}
	}
	for _, bad := range []string{"", "p/1/claude", "p/x/claude/s", "p/0/claude/s", "/1/claude/s", "p/1/claude/s/ns/extra"} {
		if _, err := ParseRunHandle(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestShortRunArgs(t *testing.T) {
	for _, c := range []struct {
		args    []string
		missing int
	}{
		{[]string{"reply", "resolved"}, 4},
		{[]string{"reply", "done", "Not a bug"}, 4},
		{[]string{"reply", "done", "42"}, 4},
		{[]string{"progress"}, 4},
		{[]string{"form"}, 4},
		{[]string{"new"}, 4},
		{[]string{"link", "FEN-1", "related"}, 4},
		{[]string{"merge", "FEN-1"}, 4},
		{[]string{"released", "1.4.2"}, 4},
		{[]string{"describe"}, 4},
		{[]string{"icon", "a.svg", "indigo"}, 4},
		{[]string{"read"}, 2},
		{[]string{"retry"}, 2},
		{[]string{"project"}, 1},
		{[]string{"threads"}, 1},
		{[]string{"list"}, 1},
		{[]string{"reply", "p", "1", "claude", "s", "resolved"}, 0},
		{[]string{"progress", "p", "1", "claude", "s"}, 0},
		{[]string{"read", "p", "1"}, 0},
		{[]string{"project", "p"}, 0},
		{[]string{"help", "form"}, 0},
		{nil, 0},
	} {
		if got := ShortRunArgs(c.args); got != c.missing {
			t.Errorf("%q: %d, want %d", c.args, got, c.missing)
		}
	}
}

// FEN-862: with the run handle set, every short command reaches the same
// request as its full form, and a session the run moved away from is refused.
func TestAgentCommandShortFormUsesTheRunHandle(t *testing.T) {
	s := testStore(t)
	s.RunID = RunIDs("calm-fox", "green-leaf")
	p, _ := s.CreateProject(Project{Name: "Delivery", Key: "DEL"})
	r, _ := s.CreateRequestForAgent(p.ID, "me", "Sync stalls again", "", nil, "codex")
	s.CreateRequest(p.ID, "me", "Sync stalls", "")
	r, _ = s.Request(p.ID, r.Number)
	run := func(stdin string, args ...string) (string, error) {
		var out bytes.Buffer
		err := AgentCommand(s.Home, args, strings.NewReader(stdin), &out)
		return out.String(), err
	}
	if _, err := s.Reconcile(p.ID, 1, r.Session, "live"); err != nil {
		t.Fatal(err)
	}
	t.Setenv(RunHandleEnv, RunHandle{Project: p.ID, Number: 1, Agent: "codex", Session: r.ExecutionSession()}.String())
	if out, err := run("", "read"); err != nil || !strings.Contains(out, `"number":1`) {
		t.Fatalf("read: %v %s", err, out)
	}
	if out, err := run("", "threads"); err != nil || !strings.Contains(out, p.ID) {
		t.Fatalf("threads: %v %s", err, out)
	}
	if _, err := run("", "list"); err != nil {
		t.Fatalf("list: %v", err)
	}
	if _, err := run("checking", "progress"); err != nil {
		t.Fatalf("progress: %v", err)
	}
	if _, err := run("", "link", "DEL-2", "related"); err != nil {
		t.Fatalf("link: %v", err)
	}
	if _, err := run("Follow-up\nBody", "new"); err != nil {
		t.Fatalf("new: %v", err)
	}
	if _, err := run("Short one.", "reply", "resolved"); err != nil {
		t.Fatalf("reply: %v", err)
	}
	got, _ := s.Request(p.ID, 1)
	if got.Status != Review || got.Messages[len(got.Messages)-1].Body != "Short one." || len(got.Links) == 0 {
		t.Fatalf("%s %+v", got.Status, got.Links)
	}

	// A follow-up run continues in the same terminal: the handle still works.
	got, err := s.FollowUp(p.ID, 1, "me", "One more.", nil)
	if err != nil || got.Session == r.Session {
		t.Fatal(got.Session, err)
	}
	if err := s.BindSession(p.ID, 1, got.Session, r.ExecutionSession()); err != nil {
		t.Fatal(err)
	}
	if _, err := run("Again.", "reply", "you"); err != nil {
		t.Fatalf("reply after follow-up: %v", err)
	}

	// A run in another terminal: this one's handle no longer owns it.
	got, _ = s.FollowUp(p.ID, 1, "me", "And again.", nil)
	if err := s.BindSession(p.ID, 1, got.Session, "other-terminal"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("Stale.", "reply", "resolved"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale handle replied: %v", err)
	}
	// The full form is untouched by the handle.
	if _, err := run("Full.", "reply", p.ID, "1", "codex", got.Session, "resolved"); err != nil {
		t.Fatalf("full form: %v", err)
	}
	// Without a handle a short command is a usage error, as before.
	t.Setenv(RunHandleEnv, "")
	if _, err := run("", "reply", "resolved"); err == nil {
		t.Fatal("short form without a handle")
	}
}

func TestThreadHelpFormCarriesTheFormatRules(t *testing.T) {
	var out bytes.Buffer
	if err := AgentCommand(t.TempDir(), []string{"help", "form"}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"kind decision", "task for an action", "single, multi, text", "{id,label}", "other permits", "stepwise", "question_id", "Password entry is unavailable", "never request credentials or payment data"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("help form lacks %q:\n%s", want, out.String())
		}
	}
}

func TestThreadFormReturnsTheFormatWhenStdinIsNotAForm(t *testing.T) {
	err := AgentCommand(t.TempDir(), []string{"form", "this", "1", "claude", "s1"}, strings.NewReader("not json"), &bytes.Buffer{})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Field kinds") {
		t.Fatalf("err = %v", err)
	}
}

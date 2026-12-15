package threadrunner

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
)

type steerExecutor struct {
	executorFixture
	sent []string
	put  func(name string, data []byte) (string, error)
}

func (e *steerExecutor) Query(_ context.Context, method string, params any) (json.RawMessage, error) {
	if method == "terminal.list" {
		return e.terminals()
	}
	if method == "terminal.put" && e.put != nil {
		args := params.(map[string]any)
		data := args["data"].([]byte)
		path, err := e.put(args["name"].(string), data)
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"path": path, "bytes": int64(len(data))})
	}
	if method == "terminal.send" {
		e.sent = append(e.sent, params.(map[string]any)["text"].(string))
	}
	return json.RawMessage(`{}`), nil
}

// FEN-169: replies posted while the agent works reach its session at once,
// once each, and the run's reply then answers them instead of queuing again.
func TestReplyWhileWorkingIsTypedIntoTheSession(t *testing.T) {
	store := board.Store{Home: t.TempDir(), Role: "local"}
	p, _ := store.CreateProject(board.Project{Name: "Thread", Workers: []board.Worker{{Agent: "claude", On: true}}})
	store.SetPrimary(true) // the Mac starts its own runs while it is the cloud's peer
	request, _ := store.CreateRequest(p.ID, "me", "Question", "Start")
	e := &steerExecutor{}
	s := Runner{Store: store, Executor: e, Command: "fen"}
	step(t, s)
	request, _ = store.Request(p.ID, request.Number)
	if request.Status != board.Working {
		t.Fatal(request.Status)
	}
	e.sessions = []Session{{ID: request.Session, State: "live", Status: "working", Address: "t1"}}
	store.FollowUp(p.ID, request.Number, "me", "How is it going?", nil)
	step(t, s)
	step(t, s)
	if len(e.sent) != 1 || !strings.Contains(e.sent[0], "How is it going?") || !strings.Contains(e.sent[0], " reply resolved|you|failed") || strings.Contains(e.sent[0], request.Session) {
		t.Fatalf("%q", e.sent)
	}
	if e.starts != 1 {
		t.Fatal("started another run", e.starts)
	}
	done, err := store.Complete(p.ID, request.Number, request.Session, "claude", "Done, and going well", board.Resolved)
	if err != nil || done.Status != board.Review {
		t.Fatal(done.Status, err)
	}
}

// agentSteerExecutor serves a steer from the fake terminal of submit_confirm_test.go.
type agentSteerExecutor struct {
	executorFixture
	agent *fakeAgent
}

func (e *agentSteerExecutor) Query(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if method == "terminal.list" {
		return e.terminals()
	}
	return e.agent.query(ctx, method, params)
}

// steerFixture has a run working in a live session and a reply typed into it.
func steerFixture(t *testing.T, agent *fakeAgent) (Runner, board.Store, board.Project, board.Request) {
	t.Helper()
	fastConfirm(t)
	store := board.Store{Home: t.TempDir(), Role: "local"}
	p, _ := store.CreateProject(board.Project{Name: "Thread", Workers: []board.Worker{{Agent: "claude", On: true}}})
	store.SetPrimary(true)
	request, _ := store.CreateRequest(p.ID, "me", "Question", "Start")
	e := &agentSteerExecutor{agent: agent}
	s := Runner{Store: store, Executor: e, Command: "fen"}
	step(t, s)
	request, _ = store.Request(p.ID, request.Number)
	e.sessions = []Session{{ID: request.Session, State: "live", Status: "working", Address: "t1"}}
	store.FollowUp(p.ID, request.Number, "me", "How is it going?", nil)
	return s, store, p, request
}

// A steer is confirmed like a first prompt: its Enter can be swallowed too.
func TestSteerWhosePlaceholderClearsAfterEnterIsRecordedAsSent(t *testing.T) {
	agent := &fakeAgent{status: "working", turn: 4, drops: 1, readable: true, chrome: "Working...\n"}
	s, store, p, request := steerFixture(t, agent)
	confirmWindow = 5 * time.Second
	step(t, s)
	step(t, s)
	if !agent.sent || agent.presses == 0 {
		t.Fatalf("the steer was never submitted: sent=%v presses=%d", agent.sent, agent.presses)
	}
	current, _ := store.Request(p.ID, request.Number)
	if current.Status != board.Working || current.HasPendingFollowUp() {
		t.Fatal("steer not recorded as sent:", current.Status, current.HasPendingFollowUp())
	}
}

func TestSteerWhosePlaceholderNeverClearsFails(t *testing.T) {
	agent := &fakeAgent{status: "working", turn: 4, persist: true, readable: true, chrome: "Working...\n"}
	s, store, p, request := steerFixture(t, agent)
	err := s.Step(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	current, _ := store.Request(p.ID, request.Number)
	if current.Status != board.Unknown || !current.HasPendingFollowUp() {
		t.Fatal("unconfirmed steer left the session working:", current.Status, current.HasPendingFollowUp())
	}
	if agent.presses <= maxResubmits {
		t.Fatal("Enter was not retried while the placeholder was visible:", agent.presses)
	}
}

func TestSteerWithoutPlaceholderIsConfirmedAtOnce(t *testing.T) {
	agent := &fakeAgent{status: "working", turn: 4, readable: true}
	s, store, p, request := steerFixture(t, agent)
	confirmWindow = time.Minute
	step(t, s)
	current, _ := store.Request(p.ID, request.Number)
	if current.Status != board.Working || current.HasPendingFollowUp() || agent.presses != 0 {
		t.Fatal(current.Status, current.HasPendingFollowUp(), agent.presses)
	}
}

// A steer typed into Cursor while it runs a long shell is queued in its
// follow-ups box; the steer is recorded as sent only once Enter took it.
func TestSteerQueuedInFollowUpsIsSubmitted(t *testing.T) {
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, drops: 1, readable: true, queued: "enter steer · ↑ select/edit · esc cancel"}
	s, store, p, request := steerFixture(t, agent)
	confirmWindow = 5 * time.Second
	step(t, s)
	current, _ := store.Request(p.ID, request.Number)
	if !agent.sent || current.Status != board.Working || current.HasPendingFollowUp() {
		t.Fatal("queued steer not submitted:", agent.sent, current.Status, current.HasPendingFollowUp())
	}
}

func TestSteerStuckInFollowUpsFailsWithAReason(t *testing.T) {
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, persist: true, readable: true, queued: "enter steer · ↑ select/edit · esc cancel"}
	s, store, p, request := steerFixture(t, agent)
	step(t, s)
	current, _ := store.Request(p.ID, request.Number)
	if current.Status != board.Unknown || !current.HasPendingFollowUp() {
		t.Fatal("stuck steer left the session working:", current.Status, current.HasPendingFollowUp())
	}
}

// An unconfirmed steer is reported as "queued, not submitted: <reason>" (what
// `fen session steer` shows), and the request is not counted as delivered.
func TestSteerStuckInFollowUpsReportsNotSubmittedAndKeepsDelivered(t *testing.T) {
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, persist: true, readable: true, queued: "enter steer · ↑ select/edit · esc cancel"}
	s, store, p, request := steerFixture(t, agent)
	before, _ := store.Request(p.ID, request.Number)
	step(t, s)
	current, _ := store.Request(p.ID, request.Number)
	if !strings.HasPrefix(current.Failure, board.NotSubmittedPrefix) || !strings.Contains(current.Failure, "follow-ups") || strings.Contains(current.Failure, "input delivery was not confirmed") {
		t.Fatalf("failure is not a not-submitted status: %q", current.Failure)
	}
	if current.Delivered != before.Delivered {
		t.Fatalf("delivered moved without confirmation: %d -> %d", before.Delivered, current.Delivered)
	}
}

// Cursor queues a steer typed while it works in its follow-ups box, shown
// under the paste's placeholder, and sends it itself when the turn ends. It
// is neither a draft for more Enters nor a failed steer: a later pass finishes
// it once Cursor is idle, with one Enter only if it is still waiting.
func TestSteerQueuedWhileCursorWorksIsFinishedOnceIdle(t *testing.T) {
	for name, cursorSendsIt := range map[string]bool{"Enter once idle": false, "Cursor sent it": true} {
		agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, persist: true, readable: true, busy: true, queued: "enter steer · ↑ select/edit · esc cancel"}
		s, store, p, request := steerFixture(t, agent)
		step(t, s)
		step(t, s)
		current, _ := store.Request(p.ID, request.Number)
		if current.Status != board.Working || current.Failure != "" || !current.HasPendingFollowUp() || agent.presses != 1 {
			t.Fatalf("%s: busy steer: %s %q pending=%v presses=%d", name, current.Status, current.Failure, current.HasPendingFollowUp(), agent.presses)
		}
		agent.busy, agent.persist, agent.queued = false, false, "enter send now · ↑ select/edit · esc cancel"
		want := 2
		if cursorSendsIt {
			agent.submit()
			want = 1
		}
		step(t, s)
		step(t, s)
		current, _ = store.Request(p.ID, request.Number)
		if !agent.sent || current.Status != board.Working || current.HasPendingFollowUp() || agent.presses != want {
			t.Fatalf("%s: idle steer: sent=%v %s pending=%v presses=%d want %d", name, agent.sent, current.Status, current.HasPendingFollowUp(), agent.presses, want)
		}
	}
}

func TestSteerRetriesEnterOnlyWhenItWouldNotInterrupt(t *testing.T) {
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, persist: true, readable: true, queued: "enter interrupt and send · esc cancel"}
	s, store, p, request := steerFixture(t, agent)
	step(t, s)
	current, _ := store.Request(p.ID, request.Number)
	if agent.presses != 0 || current.Status != board.Unknown || !strings.HasPrefix(current.Failure, board.NotSubmittedPrefix) {
		t.Fatalf("pressed Enter where it would interrupt the agent: presses=%d %s %q", agent.presses, current.Status, current.Failure)
	}
}

func steerWithAttachment(t *testing.T, store board.Store, attachment board.Attachment, body string) (string, string) {
	t.Helper()
	p, err := store.CreateProject(board.Project{Name: "Thread", Workers: []board.Worker{{Agent: "claude", On: true}}})
	if err != nil {
		t.Fatal(err)
	}
	store.SetPrimary(true)
	request, err := store.CreateRequest(p.ID, "me", "Question", "Start")
	if err != nil {
		t.Fatal(err)
	}
	staged := ""
	e := &steerExecutor{put: func(name string, _ []byte) (string, error) {
		staged = "/tmp/staged/" + name
		return staged, nil
	}}
	s := Runner{Store: store, Executor: e, Command: "fen"}
	step(t, s)
	request, err = store.Request(p.ID, request.Number)
	if err != nil {
		t.Fatal(err)
	}
	e.sessions = []Session{{ID: request.Session, State: "live", Status: "working", Address: "t1"}}
	if _, err := store.FollowUp(p.ID, request.Number, "me", body, []board.Attachment{attachment}); err != nil {
		t.Fatal(err)
	}
	step(t, s)
	if len(e.sent) != 1 || staged == "" {
		t.Fatalf("expected 1 steer send with staged path, got sent=%q staged=%q", e.sent, staged)
	}
	return e.sent[0], staged
}

func TestSteerWithFileAttachmentNamesStagedPath(t *testing.T) {
	store := board.Store{Home: t.TempDir(), Role: "local"}
	attachment, err := store.SaveFile("notes.txt", "text/plain", []byte("follow-up file body"))
	if err != nil {
		t.Fatal(err)
	}
	sent, staged := steerWithAttachment(t, store, attachment, "Please check the file")
	wantLine := "Attached file(s) staged for you (read the full content from disk, it is not in this message): " + staged
	lineIdx := strings.Index(sent, wantLine)
	promptIdx := strings.Index(sent, "Please check the file")
	if lineIdx < 0 || promptIdx < 0 || lineIdx >= promptIdx {
		t.Fatalf("steer did not name staged file before prompt: %q", sent)
	}
}

func TestSteerWithImageAttachmentKeepsBarePathPrefix(t *testing.T) {
	store := board.Store{Home: t.TempDir(), Role: "local"}
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	attachment, err := store.SaveAttachment(pngBytes.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	sent, staged := steerWithAttachment(t, store, attachment, "Inspect the screenshot")
	if strings.Contains(sent, "Attached file(s) staged for you") {
		t.Fatalf("image steer gained a file reference line: %q", sent)
	}
	if !strings.HasPrefix(sent, staged+" \n\n") || !strings.Contains(sent, "Inspect the screenshot") {
		t.Fatalf("image steer format changed: %q", sent)
	}
}

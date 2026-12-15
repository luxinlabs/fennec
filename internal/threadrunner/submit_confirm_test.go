package threadrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
	r "fennec/internal/runtime"
)

// fakeAgent models a herdr-core terminal whose agent swallows the first
// `drops` Enters after a paste, as Claude Code does while starting up.
type fakeAgent struct {
	status        string // "" means the agent has not reported a status yet
	reportAfter   int    // terminal.get calls before a status appears
	turn          uint64
	drops         int
	pending, sent bool
	presses, gets int
	starting      int    // terminal.send calls refused while the TUI settles
	refuse        string // refuse every send with this kind
	readable      bool   // terminal.read works (otherwise it is an error)
	statusless    bool   // never reports status or advances turn (Cursor CLI)
	reads         int
	persist       bool   // the placeholder never leaves the input box, whatever is pressed
	chrome        string // other screen text, such as a Working spinner, shown with the placeholder
	queued        string // Cursor queues the typed prompt in its follow-ups box; this is the footer hint
	startScreen   bool   // the screen is Cursor's empty chat, whatever was typed
	busy          bool   // Cursor generates: its empty input shows "ctrl+c to stop" and a queued paste shows its placeholder
	sendAt        time.Time
	renderDelay   time.Duration // placeholder stays hidden this long after send
	ignoreEnter   time.Duration // Enters are ignored this long after send
}

func (a *fakeAgent) query(_ context.Context, method string, params any) (json.RawMessage, error) {
	switch method {
	case "terminal.send":
		if a.refuse != "" {
			return nil, r.HerdrRefusal(a.refuse)
		}
		if a.starting > 0 {
			a.starting--
			return nil, r.HerdrRefusal("unavailable")
		}
		a.sendAt = time.Now()
		a.pending = true
		turn := a.turn
		if a.persist || a.ignoreEnter > 0 {
			// Typed, never submitted.
		} else if a.drops == 0 {
			a.submit()
		} else {
			a.drops--
		}
		out := map[string]any{"turn": turn}
		if a.status != "" {
			out["started"] = a.turn > turn
		}
		return json.Marshal(out)
	case "terminal.keys":
		if keys := params.(map[string]any)["keys"].([]string); len(keys) != 1 || keys[0] != "enter" {
			return nil, errors.New("unexpected keys")
		}
		a.presses++
		if a.persist || (a.ignoreEnter > 0 && time.Since(a.sendAt) < a.ignoreEnter) {
			// The Enter does nothing.
		} else if a.drops > 0 {
			a.drops--
		} else if a.pending {
			a.submit()
		}
		return json.RawMessage(`{"turn":0}`), nil
	case "terminal.read":
		a.reads++
		if !a.readable {
			return nil, errors.New("unexpected core operation terminal.read")
		}
		input, row := "→ \n", "fix it                "
		if a.busy {
			input, row = "→ Add a follow-up                ctrl+c to stop\n", "[Pasted text #1 +36 lines]"
		}
		text := a.chrome + input
		if a.startScreen {
			text = "Plan, search, build anything\n" + text
		}
		visible := a.pending && (a.renderDelay == 0 || time.Since(a.sendAt) >= a.renderDelay)
		if visible && a.queued != "" {
			text = a.chrome + "┌─ follow-ups ─────────────┐\n│ ○ " + row + " │\n│ " + a.queued + " │\n└──────────────────────────┘\n" + input
		} else if visible {
			text = a.chrome + "→ [Pasted text #1 +35 lines]\n"
		}
		return json.Marshal(map[string]any{"text": text, "complete": true, "how": "screen"})
	case "terminal.get":
		a.gets++
		if a.status == "" && a.gets > a.reportAfter {
			a.status = "idle"
		}
		out := map[string]any{"state": "live", "turn": a.turn}
		if a.status != "" {
			out["status"] = map[string]any{"state": a.status}
		}
		return json.Marshal(out)
	}
	return nil, errors.New("unexpected core operation " + method)
}

func (a *fakeAgent) submit() {
	a.pending, a.sent = false, true
	if !a.statusless {
		a.turn++
		a.status = "working"
	}
}

func fastConfirm(t *testing.T) {
	window, poll, settle, settlePolls, resubmit, maxWait, quiet := confirmWindow, confirmPoll, settleWindow, settlePoll, resubmitAfter, resubmitMaxWait, confirmQuiet
	confirmWindow, confirmPoll, resubmitAfter, resubmitMaxWait, confirmQuiet = 300*time.Millisecond, time.Millisecond, 5*time.Millisecond, 20*time.Millisecond, 20*time.Millisecond
	settleWindow, settlePoll = 300*time.Millisecond, time.Millisecond
	t.Cleanup(func() {
		confirmWindow, confirmPoll, settleWindow, settlePoll, resubmitAfter, resubmitMaxWait, confirmQuiet = window, poll, settle, settlePolls, resubmit, maxWait, quiet
	})
}

func textRequest(session string) board.Request {
	return board.Request{Session: session, Messages: []board.Message{{ID: 1, Body: "fix it"}}}
}

func TestSwallowedEnterIsPressedAgainUntilTheTurnStarts(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{status: "done", turn: 3, drops: 1}
	if err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("11111111111111111111111111111111"), "prompt"); err != nil {
		t.Fatal(err)
	}
	if !agent.sent || agent.presses != 1 {
		t.Fatalf("prompt not submitted once more: sent=%v presses=%d", agent.sent, agent.presses)
	}
}

func TestFreshAgentWithoutStatusIsNotTakenAsRunning(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	// started is null at send time; the agent reports idle a moment later with
	// the prompt still unsent in its input box.
	agent := &fakeAgent{reportAfter: 2, drops: 1}
	if err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("22222222222222222222222222222222"), "prompt"); err != nil {
		t.Fatal(err)
	}
	if !agent.sent {
		t.Fatal("an unsent prompt was reported as started")
	}
}

func TestUnsubmittedPromptStaysUnconfirmed(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{status: "idle", drops: 100}
	err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("33333333333333333333333333333333"), "prompt")
	if !errors.Is(err, ErrInputUnconfirmed) {
		t.Fatal("unsubmitted prompt accepted:", err)
	}
	if agent.presses != maxResubmits {
		t.Fatalf("pressed Enter %d times, want %d", agent.presses, maxResubmits)
	}
}

func TestEnterIsNeverPressedIntoADialog(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{status: "blocked", drops: 1}
	err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("44444444444444444444444444444444"), "prompt")
	if !errors.Is(err, ErrInputUnconfirmed) || agent.presses != 0 {
		t.Fatalf("pressed Enter into a dialog: err=%v presses=%d", err, agent.presses)
	}
}

// An agent that never reports a status and whose screen cannot be read gives
// nothing to confirm the submit by. It used to count as submitted anyway,
// which left a session working with its draft unsent.
func TestAgentWithoutStatusAndUnreadableScreenIsNotConfirmed(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	// It never reports a status, so its turn never moves either.
	agent := &fakeAgent{reportAfter: 1 << 30, drops: 1 << 30}
	err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("55555555555555555555555555555555"), "prompt")
	if !errors.Is(err, ErrInputUnconfirmed) {
		t.Fatal("unconfirmed submit reported as delivered:", err)
	}
	if agent.presses != 0 {
		t.Fatal("pressed Enter without knowing the agent's state")
	}
}

// FEN-153: Codex animates its input box right after launch, and herdr-core
// refuses input ("unavailable", nothing typed) until the output settles.
func TestSendWaitsForAStartingAgentToSettle(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{status: "idle", starting: 5}
	if err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("66666666666666666666666666666666"), "prompt"); err != nil {
		t.Fatal("startup refusal ended the delivery:", err)
	}
	if !agent.sent {
		t.Fatal("prompt was never typed")
	}
}

// A refusal types nothing, so it must not leave the delivery marked pending:
// that would block every later retry of the same session.
func TestRefusedSendCanBeRetried(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	request := textRequest("77777777777777777777777777777777")
	agent := &fakeAgent{status: "idle", refuse: "unavailable"}
	if err := SendRequest(context.Background(), store, agent.query, "t1", request, "prompt"); !errors.Is(err, ErrInputUnconfirmed) {
		t.Fatal("refusal reported as delivered:", err)
	}
	agent.refuse = ""
	if err := SendRequest(context.Background(), store, agent.query, "t1", request, "prompt"); err != nil || !agent.sent {
		t.Fatalf("retry after a refusal did not send: err=%v sent=%v", err, agent.sent)
	}
}

// Cursor CLI reports no status, so its turn never moves. A swallowed Enter
// leaves "[Pasted text #1 +35 lines]" in the input box, and only the screen
// shows it.
func TestStatuslessAgentWithPastedPlaceholderGetsEnterAgain(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, drops: 1, readable: true}
	if err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("88888888888888888888888888888888"), "prompt"); err != nil {
		t.Fatal(err)
	}
	if !agent.sent || agent.presses != 1 {
		t.Fatalf("placeholder was not submitted once more: sent=%v presses=%d", agent.sent, agent.presses)
	}
}

func TestStatuslessAgentWithSubmittedPromptIsLeftAlone(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, readable: true}
	if err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("99999999999999999999999999999999"), "prompt"); err != nil {
		t.Fatal(err)
	}
	if agent.reads == 0 || agent.presses != 0 {
		t.Fatalf("expected screen reads without Enter presses: reads=%d presses=%d", agent.reads, agent.presses)
	}
}

// The placeholder is the proof that the draft is in the input box, so Enter
// is pressed for it past the idle maxResubmits bound, up to maxPlaceholderResubmits.
func TestPlaceholderThatClearsAfterManyEntersIsConfirmed(t *testing.T) {
	fastConfirm(t)
	confirmWindow = 5 * time.Second // the confirmation ends on the clear, not on the window
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, drops: 6, readable: true}
	if err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"), "prompt"); err != nil {
		t.Fatal(err)
	}
	if !agent.sent || agent.presses <= maxResubmits || agent.presses > maxPlaceholderResubmits {
		t.Fatalf("placeholder did not get Enter until it cleared: sent=%v presses=%d", agent.sent, agent.presses)
	}
}

// Real dogfood: the placeholder sat in Cursor's input box for over 30 seconds
// and the session stayed working. It must fail instead.
func TestPlaceholderThatNeverClearsFailsTheSend(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	n := 0
	for name, agent := range map[string]*fakeAgent{
		"statusless":                 {statusless: true, reportAfter: 1 << 30, persist: true, readable: true},
		"working spinner":            {status: "working", turn: 4, persist: true, readable: true, chrome: "Working...\n"},
		"reports idle":               {status: "idle", turn: 4, persist: true, readable: true},
		"reports a status late":      {reportAfter: 3, persist: true, readable: true},
		"statusless and Enter eaten": {statusless: true, reportAfter: 1 << 30, drops: 1 << 30, readable: true},
		"working and Enter eaten":    {status: "working", drops: 1 << 30, readable: true, chrome: "Working...\n"},
	} {
		n++
		started := time.Now()
		err := SendRequest(context.Background(), store, agent.query, "t1", textRequest(fmt.Sprintf("%032d", n)), "prompt")
		if !errors.Is(err, ErrInputUnconfirmed) {
			t.Fatalf("%s: unsubmitted prompt accepted: %v", name, err)
		}
		if time.Since(started) < confirmWindow || agent.presses == 0 || agent.presses > maxPlaceholderResubmits || agent.sent {
			t.Fatalf("%s: gave up early or pressed outside the bound: waited=%v presses=%d sent=%v", name, time.Since(started), agent.presses, agent.sent)
		}
	}
}

// A working status alone is not proof: the spinner can show while the draft is
// still in the input box. Once the placeholder is gone, it is.
func TestWorkingStatusConfirmsOnlyOnceThePlaceholderIsGone(t *testing.T) {
	fastConfirm(t)
	confirmWindow = 5 * time.Second
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{status: "working", turn: 4, drops: 2, readable: true, chrome: "Working...\n"}
	if err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("cccccccccccccccccccccccccccccccc"), "prompt"); err != nil {
		t.Fatal(err)
	}
	if !agent.sent || agent.presses == 0 {
		t.Fatalf("returned with the draft still in the input box: sent=%v presses=%d", agent.sent, agent.presses)
	}
}

// The agent says it works and the placeholder is gone: no need to wait out
// the window or press anything.
func TestWorkingStatusWithoutPlaceholderEndsConfirmationEarly(t *testing.T) {
	fastConfirm(t)
	confirmWindow = time.Minute
	agent := &fakeAgent{status: "working", turn: 3, readable: true}
	started := time.Now()
	if err := confirmSubmitted(context.Background(), agent.query, "t1", 3, true); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) > 5*time.Second || agent.presses != 0 {
		t.Fatalf("waited %v, pressed %d", time.Since(started), agent.presses)
	}
}

func TestTurnAdvanceEndsConfirmationEarly(t *testing.T) {
	fastConfirm(t)
	confirmWindow = time.Minute
	agent := &fakeAgent{status: "idle", turn: 4, readable: true}
	started := time.Now()
	if err := confirmSubmitted(context.Background(), agent.query, "t1", 3, true); err != nil {
		t.Fatal(err)
	}
	if time.Since(started) > 5*time.Second || agent.presses != 0 {
		t.Fatalf("waited %v, pressed %d", time.Since(started), agent.presses)
	}
}

// With a blocked agent and no placeholder on screen, Enter would answer a
// dialog.
func TestBlockedAgentWithoutPlaceholderGetsNoEnter(t *testing.T) {
	fastConfirm(t)
	agent := &fakeAgent{status: "blocked", turn: 3, readable: true}
	if err := confirmSubmitted(context.Background(), agent.query, "t1", 3, true); err == nil || agent.presses != 0 {
		t.Fatalf("err=%v presses=%d", err, agent.presses)
	}
}

// Cursor queues a prompt typed while it works in a "follow-ups" box and does
// not submit it. Enter on the empty input sends it into the turn.
func TestQueuedFollowUpIsSubmittedWithEnter(t *testing.T) {
	fastConfirm(t)
	confirmWindow = 5 * time.Second
	store := board.Store{Home: t.TempDir()}
	for hint, name := range map[string]string{"enter steer · ↑ select/edit · esc cancel": "d1", "enter send now · ↑ select/edit · esc cancel": "d2"} {
		agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, drops: 1, readable: true, queued: hint}
		if err := SendRequest(context.Background(), store, agent.query, "t1", textRequest(fmt.Sprintf("%032s", name)), "prompt"); err != nil {
			t.Fatal(hint, err)
		}
		if !agent.sent || agent.presses != 1 {
			t.Fatalf("%s: queued prompt was not sent with Enter: sent=%v presses=%d", hint, agent.sent, agent.presses)
		}
	}
}

// A queue Enter that does not clear the box is not repeated: with a delivery
// already under way it would interrupt the agent. The send fails, saying why.
func TestQueuedFollowUpThatStaysIsPressedOnceAndFails(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, persist: true, readable: true, queued: "enter steer · ↑ select/edit · esc cancel"}
	err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"), "prompt")
	if !errors.Is(err, ErrInputUnconfirmed) || !strings.Contains(err.Error(), "follow-ups") {
		t.Fatal("queued prompt accepted or unexplained:", err)
	}
	if agent.presses != 1 {
		t.Fatalf("pressed Enter %d times for a queued prompt, want 1", agent.presses)
	}
}

// "enter interrupt and send" would stop the agent's work: never pressed.
func TestQueuedFollowUpThatNeedsAnInterruptIsNotPressed(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, drops: 1, readable: true, queued: "enter interrupt and send · ↑ select/edit"}
	err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("fffffffffffffffffffffffffffffff0"), "prompt")
	if !errors.Is(err, ErrInputUnconfirmed) || agent.presses != 0 {
		t.Fatalf("err=%v presses=%d", err, agent.presses)
	}
}

// Session 30 never left the welcome screen. An empty start screen with no
// placeholder is not a submitted prompt, however long it stays quiet.
func TestStatuslessAgentOnItsStartScreenIsNotConfirmed(t *testing.T) {
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, readable: true, startScreen: true}
	err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("fffffffffffffffffffffffffffffff1"), "prompt")
	if !errors.Is(err, ErrInputUnconfirmed) || !strings.Contains(err.Error(), "start screen") {
		t.Fatal("prompt that never left the start screen was accepted:", err)
	}
}

// A placeholder fen did not inject must not get Enter: the person may be typing.
func TestUnownedPlaceholderIsNotResubmitted(t *testing.T) {
	fastConfirm(t)
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, persist: true, readable: true}
	agent.pending = true
	err := confirmSubmitted(context.Background(), agent.query, "t1", 3, false)
	if err == nil || agent.presses != 0 {
		t.Fatalf("unowned draft was submitted: err=%v presses=%d", err, agent.presses)
	}
}

// A pending delivery marker must not be retried with Enter: the send outcome
// is ambiguous and the person may be editing the draft.
func TestPendingDeliveryMarkerDoesNotAutoEnter(t *testing.T) {
	store := board.Store{Home: t.TempDir()}
	session := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if err := beginDelivery(store, session); err != nil {
		t.Fatal(err)
	}
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, readable: true}
	agent.pending = true
	err := SendRequest(context.Background(), store, agent.query, "t1", textRequest(session), "prompt")
	if !errors.Is(err, ErrInputUnconfirmed) || agent.presses != 0 {
		t.Fatalf("pending marker was auto-submitted: err=%v presses=%d", err, agent.presses)
	}
}

func TestLatePlaceholderIsNotConfirmedBeforeSubmission(t *testing.T) {
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{
		statusless:  true,
		reportAfter: 1 << 30,
		readable:    true,
		renderDelay: 800 * time.Millisecond,
		ignoreEnter: 3 * time.Second,
	}
	err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("10000000000000000000000000000001"), "prompt")
	if err != nil {
		t.Fatalf("send failed: %v (sent=%v presses=%d)", err, agent.sent, agent.presses)
	}
	if !agent.sent || agent.presses == 0 {
		t.Fatalf("send returned success before submission: sent=%v presses=%d", agent.sent, agent.presses)
	}
}

func TestIgnoredEnterForEightSecondsSubmitsWithBackoff(t *testing.T) {
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{
		statusless:  true,
		reportAfter: 1 << 30,
		readable:    true,
		ignoreEnter: 8 * time.Second,
	}
	err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("10000000000000000000000000000002"), "prompt")
	if err != nil {
		t.Fatalf("send did not survive 8s of ignored Enters: %v (sent=%v presses=%d)", err, agent.sent, agent.presses)
	}
	if !agent.sent || agent.presses == 0 || agent.presses > maxPlaceholderResubmits {
		t.Fatalf("unexpected submission state: sent=%v presses=%d", agent.sent, agent.presses)
	}
}

func TestStuckPlaceholderGivesUpAfterExactMaxPresses(t *testing.T) {
	var total time.Duration
	for i := 0; i < maxPlaceholderResubmits; i++ {
		total += placeholderBackoff(i)
	}
	if total >= confirmWindow {
		t.Fatalf("shipped backoff schedule %s does not fit in confirmWindow %s", total, confirmWindow)
	}
	fastConfirm(t)
	store := board.Store{Home: t.TempDir()}
	agent := &fakeAgent{statusless: true, reportAfter: 1 << 30, persist: true, readable: true}
	err := SendRequest(context.Background(), store, agent.query, "t1", textRequest("10000000000000000000000000000003"), "prompt")
	if !errors.Is(err, ErrInputUnconfirmed) {
		t.Fatalf("expected ErrInputUnconfirmed, got %v", err)
	}
	if agent.presses != maxPlaceholderResubmits {
		t.Fatalf("pressed Enter %d times, want %d", agent.presses, maxPlaceholderResubmits)
	}
}

func TestWatchdogRetriesOwnedPlaceholderThenStallsAndSkipsUnowned(t *testing.T) {
	t.Run("owned placeholder", func(t *testing.T) {
		agent := &fakeAgent{statusless: true, readable: true, pending: true, persist: true}
		s, p, req := runningCursorOnCloud(t, agent)
		if err := beginDelivery(s.Store, req.Session); err != nil {
			t.Fatal(err)
		}
		if err := finishDelivery(s.Store, req.Session); err != nil {
			t.Fatal(err)
		}
		t0 := req.Runs[len(req.Runs)-1].Started
		at := t0
		s.Now = func() time.Time { return at }
		s.Store.Now = s.Now
		step(t, s)
		if agent.presses != 0 {
			t.Fatalf("pressed immediately before hold: presses=%d", agent.presses)
		}
		for i := 1; i <= watchdogMaxEnters; i++ {
			at = at.Add(watchdogHold)
			step(t, s)
			if agent.presses != i {
				t.Fatalf("step %d: presses=%d, want %d", i, agent.presses, i)
			}
		}
		at = at.Add(watchdogHold)
		step(t, s)
		got, err := s.Store.Request(p.ID, req.Number)
		if err != nil {
			t.Fatal(err)
		}
		if agent.presses != watchdogMaxEnters {
			t.Fatalf("exceeded max watchdog Enters: presses=%d, want %d", agent.presses, watchdogMaxEnters)
		}
		if got.Status != board.NeedsYou || got.Runs[len(got.Runs)-1].State != "stalled" || got.Failure != watchdogReason {
			t.Fatalf("expected stalled run with reason %q, got status=%s state=%s failure=%q", watchdogReason, got.Status, got.Runs[len(got.Runs)-1].State, got.Failure)
		}
	})
	t.Run("unowned placeholder", func(t *testing.T) {
		agent := &fakeAgent{statusless: true, readable: true, pending: true, persist: true}
		s, p, req := runningCursorOnCloud(t, agent)
		t0 := req.Runs[len(req.Runs)-1].Started
		at := t0
		s.Now = func() time.Time { return at }
		s.Store.Now = s.Now
		for i := 0; i < 5; i++ {
			step(t, s)
			at = at.Add(watchdogHold)
		}
		got, err := s.Store.Request(p.ID, req.Number)
		if err != nil {
			t.Fatal(err)
		}
		if agent.presses != 0 || got.Status != board.Working {
			t.Fatalf("unowned draft was touched: presses=%d status=%s failure=%q", agent.presses, got.Status, got.Failure)
		}
	})
}

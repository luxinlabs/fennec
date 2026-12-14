package owner

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"fennec/internal/board"
)

// FEN-1238: a second runner must not claim or release a held project's wake.
func TestOwnerProjectSerialWake(t *testing.T) {
	s, p := setup(t)
	release, locked, err := lockProjectOwner(s.MainDir(p.ID))
	if err != nil || !locked {
		t.Fatalf("first lock: %v, %v", locked, err)
	}
	defer release()
	if _, locked, err := lockProjectOwner(s.MainDir(p.ID)); err != nil || locked {
		t.Fatalf("overlapping owner: %v, %v", locked, err)
	}
	r := Runner{Store: s}
	// A skipped wake returns before starting any model or claiming messages.
	r.start(context.Background(), p.ID, board.MainChannel{}, time.Now())
	otherRelease, locked, err := lockProjectOwner(s.MainDir(p.ID) + "-other")
	if err != nil || !locked {
		t.Fatalf("independent project blocked: %v, %v", locked, err)
	}
	otherRelease()
}

func TestOwnerProjectLockReleased(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		release, locked, err := lockProjectOwner(dir)
		if err != nil || !locked {
			t.Fatalf("lock %d: %v, %v", i, locked, err)
		}
		release()
	}
}

func TestOwnerDispatchIdleBackoff(t *testing.T) {
	var sessions []board.AgendaSession
	for i, want := range []time.Duration{10 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 4 * time.Hour} {
		if got := dispatchCapacityGap(dispatchGap, sessions); got != want {
			t.Fatalf("idle streak %d: %s, want %s", i, got, want)
		}
		sessions = append(sessions, board.AgendaSession{Outcome: "nothing"})
	}
	for _, outcome := range []string{"acted", "pending"} {
		active := append(append([]board.AgendaSession(nil), sessions...), board.AgendaSession{Outcome: outcome})
		if got := dispatchCapacityGap(dispatchGap, active); got != dispatchGap {
			t.Fatalf("%s did not reset gap: %s", outcome, got)
		}
		active = append(active, board.AgendaSession{Outcome: "nothing"})
		if got := dispatchCapacityGap(dispatchGap, active); got != 30*time.Minute {
			t.Fatalf("new streak after %s: %s", outcome, got)
		}
	}
}

func TestOwnerThreadActionsDeduplicate(t *testing.T) {
	s, p := setup(t)
	tools := Tools{Store: s, Project: p.ID, Author: "jordanlee"}
	call := func(args string) {
		t.Helper()
		if _, err := tools.Call("thread", json.RawMessage(args)); err != nil {
			t.Fatal(err)
		}
	}
	call(`{"action":"create","title":"Ship update","body":"Ship it."}`)
	call(`{"action":"create","title":"  SHIP   update ","body":"Ship it."}`)
	list, err := s.Requests(p.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("duplicate create: %d, %v", len(list), err)
	}
	n := list[0].Number
	call(fmt.Sprintf(`{"action":"follow_up","ref":"NR-%d","text":"Please proceed"}`, n))
	before, _ := s.Request(p.ID, n)
	call(fmt.Sprintf(`{"action":"follow_up","ref":"NR-%d","text":" PLEASE  proceed "}`, n))
	after, _ := s.Request(p.ID, n)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("duplicate follow-up mutated request")
	}
	call(fmt.Sprintf(`{"action":"status","ref":"NR-%d","status":"done"}`, n))
	before, _ = s.Request(p.ID, n)
	call(fmt.Sprintf(`{"action":"status","ref":"NR-%d","status":"done"}`, n))
	after, _ = s.Request(p.ID, n)
	if before.Status != board.Resolved || !reflect.DeepEqual(before, after) {
		t.Fatal("repeated done mutated request")
	}
}

func TestOwnerThreadDeduplicationExpires(t *testing.T) {
	s, p := setup(t)
	old := time.Now().Add(-idempotentWindow - time.Minute)
	s.Now = func() time.Time { return old }
	request, err := s.CreateRequest(p.ID, "jordanlee", "Ship update", "Ship it.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.FollowUp(p.ID, request.Number, "jordanlee", "Please proceed", nil); err != nil {
		t.Fatal(err)
	}
	s.Now = nil
	tools := Tools{Store: s, Project: p.ID, Author: "jordanlee"}
	if _, err := tools.Call("thread", json.RawMessage(fmt.Sprintf(`{"action":"follow_up","ref":"NR-%d","text":"Please proceed"}`, request.Number))); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Request(p.ID, request.Number)
	if len(after.Messages) != 3 {
		t.Fatalf("expired last follow-up was suppressed: %d messages", len(after.Messages))
	}
	if _, err := tools.Call("thread", json.RawMessage(`{"action":"create","title":"Ship update","body":"Ship it again."}`)); err != nil {
		t.Fatal(err)
	}
	list, err := s.Requests(p.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("expired create suppressed: %d, %v", len(list), err)
	}
}

// Real agenda changes still wake at the normal minimum during a long idle streak.
func TestOwnerActivityBypassesIdleBackoff(t *testing.T) {
	r, s, p, now, _ := agendaRunner(t, QuotaPlenty)
	text := "## Goals\nShip useful work\n## Working\n## Next\n- [ ] Deliver milestone\n"
	withAgenda(t, s, p, text)
	drain(t, s, p)
	start := *now
	_, err := s.ChangeAgenda(p.ID, func(b *board.AgendaBook) error {
		b.Woke = start
		b.Dispatch = &board.AgendaDispatch{IdleSince: start}
		for i := 0; i < 4; i++ {
			b.Sessions = append(b.Sessions, board.AgendaSession{At: start, Outcome: "nothing"})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	mem := &agendaMem{}
	check := func() {
		t.Helper()
		if _, err := r.agendaIfDue(p.ID, mem, *now); err != nil {
			t.Fatal(err)
		}
	}
	check()
	*now = start.Add(time.Minute)
	request, err := s.CreateRequest(p.ID, "jordanlee", "New activity", "Work")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stop(p.ID, request.Number, "jordanlee", board.StopDone); err != nil {
		t.Fatal(err)
	}
	check()
	*now = start.Add(dispatchGap - time.Second)
	check()
	if len(agendaWakes(t, s, p)) != 0 {
		t.Fatal("activity woke before minimum gap")
	}
	*now = start.Add(dispatchGap)
	check()
	if len(agendaWakes(t, s, p)) != 1 {
		t.Fatal("activity remained blocked by four-hour idle backoff")
	}
	if got := dispatchCapacityGap(dispatchGap, book(t, s, p).Sessions); got != dispatchGap {
		t.Fatalf("activity did not reset backoff: %s", got)
	}
}

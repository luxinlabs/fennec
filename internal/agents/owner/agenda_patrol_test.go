package owner

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"fennec/internal/board"
)

// patrolProject is a project with an undispatched candidate and spare
// capacity whose first capacity wake has come and ended without an action.
// sessions counts the work sessions so far; idle lets time pass in
// half-hour looks, ending every session that starts without an action.
func patrolProject(t *testing.T) (s board.Store, p board.Project, now *time.Time, sessions func() int, idle func(time.Duration)) {
	t.Helper()
	r, s, p, now, _ := agendaRunner(t, QuotaPlenty)
	withAgenda(t, s, p, "## Goals\nShip useful work\n## Working\n## Next\n- [ ] Deliver milestone\n")
	drain(t, s, p)
	if _, err := s.ChangeAgenda(p.ID, func(b *board.AgendaBook) error {
		b.Woke = *now
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	mem := &agendaMem{}
	sessions = func() int { return len(book(t, s, p).Sessions) }
	idle = func(d time.Duration) {
		t.Helper()
		for end := now.Add(d); !now.After(end); *now = now.Add(30 * time.Minute) {
			if _, err := r.agendaIfDue(p.ID, mem, *now); err != nil {
				t.Fatal(err)
			}
			drain(t, s, p)
			if err := s.FinishAgendaSession(p.ID, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	idle(time.Hour)
	if sessions() != 1 {
		t.Fatalf("first capacity wake: %d sessions", sessions())
	}
	return s, p, now, sessions, idle
}

// FEN-1383: while nothing changes, spare dispatch capacity wakes no work
// session, however long it lasts.
func TestCapacityPatrolWaitsForAChange(t *testing.T) {
	_, _, _, sessions, idle := patrolProject(t)
	idle(48 * time.Hour)
	if sessions() != 1 {
		t.Fatalf("%d sessions while nothing changed", sessions())
	}
}

// FEN-1383: each kind of change wakes one work session, and none follows
// while the project stays as that session found it. A thread that stalls
// is a change; the owner agent's own knowledge edit is not.
func TestCapacityPatrolWakesOncePerChange(t *testing.T) {
	s, p, _, sessions, idle := patrolProject(t)
	want := 1
	once := func(what string) {
		t.Helper()
		want++
		idle(8 * time.Hour)
		if sessions() != want {
			t.Fatalf("%s: %d sessions, want %d", what, sessions(), want)
		}
		idle(24 * time.Hour)
		if sessions() != want {
			t.Fatalf("%s: %d sessions while nothing else changed, want %d", what, sessions(), want)
		}
	}

	if _, err := s.PostMain(p.ID, "jordanlee", "Any news?", false); err != nil {
		t.Fatal(err)
	}
	once("a message from the person")

	if _, err := s.WakeOwner(p.ID, board.OwnerWake{Ingestion: "error-watch", Kind: "watcher", Finding: "new error"}, "Trigger error-watch fired"); err != nil {
		t.Fatal(err)
	}
	once("a trigger fired")

	s.RunID = board.RunIDs("calm-fox")
	req, err := s.CreateRequest(p.ID, "jordanlee", "Independent work", "Work")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reconcile(p.ID, req.Number, "calm-fox", "live"); err != nil {
		t.Fatal(err)
	}
	once("a thread started")

	if _, err := s.Stall(p.ID, req.Number, "calm-fox"); err != nil {
		t.Fatal(err)
	}
	once("a thread stalled")

	if err := os.MkdirAll(s.KnowledgePath(p.ID), 0o755); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(s.KnowledgePath(p.ID), "release-notes.md")
	if err := os.WriteFile(note, []byte("---\ntype: Note\ntitle: Release notes\n---\n\nShip on Fridays.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	once("a knowledge note was written")

	if err := os.WriteFile(note, []byte("---\ntype: Note\ntitle: Release notes\n---\n\nShip on Fridays, never on holidays.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	patrolKnowledgeSeen(s, p.ID)
	idle(24 * time.Hour)
	if sessions() != want {
		t.Fatalf("the owner agent's own knowledge edit woke a session: %d sessions, want %d", sessions(), want)
	}
}

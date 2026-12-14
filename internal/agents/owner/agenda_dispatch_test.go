package owner

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
)

func TestDispatchSkipsDeletedProject(t *testing.T) {
	r, store, project, now, _ := agendaRunner(t, QuotaPlenty)
	if _, err := store.CreateProject(board.Project{Name: "Remaining project", Key: "RP", Color: "#6b7cff"}); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteProject(project.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.agendaIfDue(project.ID, &agendaMem{}, *now); err != nil {
		t.Fatalf("deleted project's remaining channel: %v", err)
	}
	ledger, err := store.WatcherBook(project.ID)
	if err != nil || ledger.Agenda != nil {
		t.Fatalf("deleted project was scheduled: %+v, %v", ledger.Agenda, err)
	}
}

func TestDispatchQuotaUsesProjectPool(t *testing.T) {
	r, store, project, now, _ := agendaRunner(t, QuotaPlenty)
	r.Usage = func() *Usage { return quotaOf(*now, map[string]float64{"claude": 95, "codex": 5}) }
	for _, test := range []struct {
		settings, want string
	}{
		{`{"dispatch":"multiple","agents":["claude","codex"]}`, QuotaPlenty},
		{`{"dispatch":"single","agent":"claude"}`, QuotaTight},
		{`{"dispatch":"multiple","agents":["claude"]}`, QuotaTight},
		{`{"dispatch":"multiple","agents":["grok"]}`, QuotaTight},
	} {
		if _, err := store.UpdateProject(project.ID, json.RawMessage(test.settings)); err != nil {
			t.Fatal(err)
		}
		if got := r.dispatchQuota(project.ID, *now).Level(*now); got != test.want {
			t.Fatalf("%s: %s, want %s", test.settings, got, test.want)
		}
	}
}

func TestDispatchQuotaUsesNonblockingReading(t *testing.T) {
	r, _, project, now, _ := agendaRunner(t, QuotaPlenty)
	r.Usage = func() *Usage {
		t.Fatal("dispatch check waited for a quota refresh")
		return nil
	}
	r.ModelUsage = func() *Usage { return quotaOf(*now, map[string]float64{"claude": 5, "codex": 5}) }
	if got := r.dispatchQuota(project.ID, *now).Level(*now); got != QuotaPlenty {
		t.Fatalf("cached level = %s", got)
	}
}

func TestWorkSessionDispatchesWithoutChanges(t *testing.T) {
	r, store, project, now, _ := agendaRunner(t, QuotaPlenty)
	if _, err := store.UpdateProject(project.ID, json.RawMessage(`{"agents":["claude","codex"]}`)); err != nil {
		t.Fatal(err)
	}
	r.Usage = func() *Usage { return quotaOf(*now, map[string]float64{"claude": 95, "codex": 5}) }
	withAgenda(t, store, project, "## Goals\n1. Ship useful work\n## Working\n- [ ] Await acceptance\n  - [ ] Review (NR-1)\n## Next\n- [ ] Deliver an independent milestone\n## Shipped\n")
	reviewEvents(t, store, project, "Await acceptance")
	drain(t, store, project)
	store.ChangeAgenda(project.ID, func(book *board.AgendaBook) error {
		book.Woke = *now
		return nil
	})
	r.tickAgenda(*now, []string{project.ID})
	if len(agendaWakes(t, store, project)) != 0 {
		t.Fatal("woke before spare capacity persisted")
	}
	*now = now.Add(dispatchGap - time.Minute)
	r.tickAgenda(*now, []string{project.ID})
	if len(agendaWakes(t, store, project)) != 0 {
		t.Fatal("woke early")
	}
	r.agenda = newAgendaState()
	*now = now.Add(time.Minute)
	r.tickAgenda(*now, []string{project.ID})
	wakes := agendaWakes(t, store, project)
	if len(wakes) != 1 || !strings.Contains(wakes[0].Body, "Quota: plenty") || !strings.Contains(wakes[0].Body, "Dispatch capacity") {
		t.Fatalf("capacity wake: %+v", wakes)
	}
	state := book(t, store, project)
	if state.Dispatch.IdleSeconds != 600 || state.Dispatch.Running != 0 || state.Dispatch.Candidates != 1 || state.Dispatch.Capacity != 3 || state.Sessions[0].Why[0] != "unused dispatch capacity" {
		t.Fatalf("dispatch state: %+v, sessions: %+v", state.Dispatch, state.Sessions)
	}
	*now = now.Add(dispatchGap)
	r.tickAgenda(*now, []string{project.ID})
	if len(agendaWakes(t, store, project)) != 1 {
		t.Fatal("duplicated pending capacity wake")
	}
	drain(t, store, project)
	*now = now.Add(time.Minute)
	r.tickAgenda(*now, []string{project.ID})
	if len(agendaWakes(t, store, project)) != 0 {
		t.Fatal("retried capacity wake while nothing changed (FEN-1383)")
	}
}

func TestDispatchProgressCapacityAndQuota(t *testing.T) {
	r, store, project, now, _ := agendaRunner(t, QuotaPlenty)
	withAgenda(t, store, project, "")
	state, err := r.dispatchProgress(project.ID, QuotaTight, nil, *now)
	if err != nil || !state.IdleSince.IsZero() || state.Capacity != 0 {
		t.Fatalf("tight at zero running: %+v, %v", state, err)
	}
	for count := 0; count < 3; count++ {
		if _, err := store.CreateRequest(project.ID, "person", "Independent work", "Work"); err != nil {
			t.Fatal(err)
		}
		state, err := r.dispatchProgress(project.ID, QuotaPlenty, nil, *now)
		if err != nil || state.IdleSince.IsZero() != (count == 2) {
			t.Fatalf("capacity with %d working: %+v, %v", count+1, state, err)
		}
	}
	for _, level := range []string{QuotaPlenty, QuotaNormal, QuotaTight} {
		state, err := r.dispatchProgress(project.ID, level, nil, *now)
		if err != nil || !state.IdleSince.IsZero() {
			t.Fatalf("full or tight must not be idle: %+v, %v", state, err)
		}
	}
}

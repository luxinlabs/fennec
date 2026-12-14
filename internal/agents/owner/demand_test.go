package owner

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
)

// FEN-451: the demand tool posts a proposal card with evidence and credits the
// demand flow.
func TestDemandTool(t *testing.T) {
	r, s, p, _ := reviewRunner(t)
	if _, err := s.CreateRequest(p.ID, "jordanlee", "Split the owner agent", "body"); err != nil {
		t.Fatal(err)
	}
	tools := Tools{Store: s, Author: "jordanlee", Project: p.ID, Credit: r.newCredit(p.ID)}
	out, err := tools.Call("demand", json.RawMessage(`{"action":"propose","title":"Fix watcher shutdown panic","what":"Wait for the reader before closing the inotify fd.","evidence":[{"ref":"NR-1","text":"watch_linux.go panics at shutdown"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Proposal card #") || !tools.Credit.has(board.DemandReviewName) {
		t.Fatal(out)
	}
	c := mustMain(t, s, p)
	card := c.Messages[len(c.Messages)-1]
	if card.Proposal == nil || card.Proposal.Demand == nil || card.Proposal.Demand.Evidence[0].Ref != "NR-1" {
		t.Fatalf("%+v", card.Proposal)
	}
}

// FEN-451 / FEN-914: the system prompt instructs the owner agent to read
// recent conversation and threads itself rather than using regex candidates.
func TestSystemPromptHasTheDemandGuide(t *testing.T) {
	prompt := withReviewGuide("x\nWhen the person answers a thread's question here, y")
	for _, want := range []string{"Spotting missed work:", "demand action=propose", "thread action=create", "release prerequisites"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt lacks %q", want)
		}
	}
	if strings.Contains(prompt, "AGENDA.md") {
		t.Fatal("demand guide restored the removed roadmap (FEN-1378)")
	}
}

// #570: a thread filed while acting on a trigger's wake records the
// trigger; one the person asked for doesn't.
func TestThreadsRecordTheTriggerThatOpenedThem(t *testing.T) {
	s, p := setup(t)
	woken := []string{"ci-main"}
	tools := Tools{Store: s, Author: "jordanlee", Project: p.ID, Watchers: &woken}
	out, err := tools.Call("thread", json.RawMessage(`{"action":"create","title":"Fix CI","body":"CI fails."}`))
	if err != nil || !strings.Contains(out, "Opened by the trigger ci-main") {
		t.Fatalf("%s %v", out, err)
	}
	if r, _ := s.Request(p.ID, 1); r.Trigger != "ci-main" {
		t.Fatalf("trigger %q", r.Trigger)
	}
	person := Tools{Store: s, Author: "jordanlee", Project: p.ID}
	if _, err := person.Call("thread", json.RawMessage(`{"action":"create","title":"Add dark mode","body":"Please."}`)); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.Request(p.ID, 2); r.Trigger != "" {
		t.Fatalf("a person's thread got trigger %q", r.Trigger)
	}
}

// #572: what triggers did reaches the channel at most once a day, through
// the work session; with nothing done, nothing.
func TestTriggerActivityIsSummedUpOnceADay(t *testing.T) {
	r, s, p, now, _ := agendaRunner(t, QuotaPlenty)
	withAgenda(t, s, p, testAgenda)
	s.ChangeAgenda(p.ID, func(a *board.AgendaBook) error {
		a.Woke = *now
		return nil
	})
	r.tickAgenda(*now, []string{p.ID})
	if len(agendaWakes(t, s, p)) != 0 {
		t.Fatal("a wake with nothing to say")
	}
	s.AddIngestionEvent(p.ID, board.IngestionEvent{Ingestion: "ci-main", Kind: board.IngestionFinding, Ref: "NR-1", Number: 1, Text: "CI on main: NR-1", Code: "fix"})
	*now = now.Add(24*time.Hour + time.Minute)
	r.tickAgenda(*now, []string{p.ID})
	got := agendaWakes(t, s, p)
	if len(got) != 1 || !strings.Contains(got[0].Body, "Daily summary") || !strings.Contains(got[0].Body, "ci-main") {
		t.Fatalf("summary: %+v", got)
	}
	s.TakeMain(p.ID)
	// More activity a few hours later: no second summary the same day.
	s.AddIngestionEvent(p.ID, board.IngestionEvent{Ingestion: "ci-main", Kind: board.IngestionAction, Ref: "NR-1", Number: 1, Text: "NR-1 done", Code: "closed"})
	*now = now.Add(4 * time.Hour)
	r.tickAgenda(*now, []string{p.ID})
	for _, m := range agendaWakes(t, s, p) {
		if strings.Contains(m.Body, "Daily summary") {
			t.Fatalf("a second summary the same day: %+v", m)
		}
	}
}

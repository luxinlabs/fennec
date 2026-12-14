package owner

import (
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
)

// withAgenda seeds a project message so the project has activity for work-session tests.
func withAgenda(t *testing.T, s board.Store, p board.Project, _ string) {
	t.Helper()
	if _, err := s.PostMain(p.ID, "jordanlee", "seed project activity", false); err != nil {
		t.Fatal(err)
	}
}

const testAgenda = `# Agenda

## Goals
1. Responsive desktop

## Working
- [ ] Keep idle CPU low
  - [ ] 留下的 flaky test (FEN-12)

## Next
`

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func reviewRunner(t *testing.T) (Runner, board.Store, board.Project, *time.Time) {
	t.Helper()
	now := t0
	s := board.Store{Home: t.TempDir(), Role: "cloud", Now: func() time.Time { return now }}
	p, err := s.CreateProject(board.Project{Name: "Nebula Run", Key: "NR", Color: "#6b7cff"})
	if err != nil {
		t.Fatal(err)
	}
	r := Runner{Store: s, agenda: newAgendaState(), sessions: newSessionStore(), Agenda: AgendaConfig{Off: true}, clock: func() time.Time { return now }}
	return r, s, p, &now
}

func agendaRunner(t *testing.T, level string) (Runner, board.Store, board.Project, *time.Time, *string) {
	t.Helper()
	r, s, p, now := reviewRunner(t)
	r.Agenda = AgendaConfig{}
	lv := level
	r.Usage = func() *Usage { return fakeUsage(lv, *now) }
	return r, s, p, now, &lv
}

// fakeUsage is a reading at a level.
func fakeUsage(level string, now time.Time) *Usage {
	reset := now.Add(4 * time.Hour)
	used := map[string]float64{QuotaPlenty: 10, QuotaNormal: 30, QuotaTight: 92}[level]
	if level == QuotaUnknown {
		return nil
	}
	return &Usage{Providers: []UsageProvider{{Provider: "claude", Name: "Claude", Windows: []UsageWindow{{Name: "5h", Used: used, ResetsAt: &reset, WindowSecs: 5 * 3600}}}}}
}

func agendaWakes(t *testing.T, s board.Store, p board.Project) []board.MainMessage {
	t.Helper()
	var out []board.MainMessage
	for _, m := range mustMain(t, s, p).MainPending() {
		if m.Quiet && m.Wake != nil && m.Wake.Kind == "agenda" {
			out = append(out, m)
		}
	}
	return out
}

func book(t *testing.T, s board.Store, p board.Project) board.AgendaBook {
	t.Helper()
	b, err := s.WatcherBook(p.ID)
	if err != nil || b.Agenda == nil {
		t.Fatalf("no agenda book: %v", err)
	}
	return *b.Agenda
}

func TestWindowLevel(t *testing.T) {
	now := t0
	at := func(d time.Duration) *time.Time { x := now.Add(d); return &x }
	five := int64(5 * 3600)
	for _, c := range []struct {
		name string
		w    UsageWindow
		want string
	}{
		{"almost out", UsageWindow{Used: 90, ResetsAt: at(time.Hour), WindowSecs: five}, QuotaTight},
		{"burning fast", UsageWindow{Used: 60, ResetsAt: at(4 * time.Hour), WindowSecs: five}, QuotaTight},
		{"slow burn", UsageWindow{Used: 20, ResetsAt: at(2 * time.Hour), WindowSecs: five}, QuotaPlenty},
		{"resets soon, lots left", UsageWindow{Used: 65, ResetsAt: at(time.Hour)}, QuotaPlenty},
		{"on pace", UsageWindow{Used: 45, ResetsAt: at(2*time.Hour + 30*time.Minute), WindowSecs: five}, QuotaNormal},
		{"no length, mostly left", UsageWindow{Used: 20}, QuotaPlenty},
		{"no length, half", UsageWindow{Used: 50}, QuotaNormal},
		{"unlimited", UsageWindow{Unlimited: true}, QuotaPlenty},
	} {
		if got := windowLevel(c.w, now); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
	u := &Usage{Providers: []UsageProvider{
		{Provider: "claude", Name: "Claude", Windows: []UsageWindow{{Name: "5h", Used: 10}, {Name: "7d", Used: 30}}},
		{Provider: "codex", Name: "Codex", Windows: []UsageWindow{{Name: "5h", Used: 95, ResetsAt: at(3 * time.Hour)}}},
	}}
	if got := u.Level(now); got != QuotaPlenty {
		t.Fatalf("level = %s", got)
	}
	line := u.Line(now, time.FixedZone("UTC+8", 8*3600))
	if !strings.Contains(line, "Quota: plenty") || !strings.Contains(line, "Codex tight (5h 5% left, resets 12-01 20:00 (UTC+8))") || !strings.Contains(line, "Claude plenty (") {
		t.Fatalf("line = %q", line)
	}
	week := int64(7 * 24 * 3600)
	live := &Usage{Providers: []UsageProvider{
		{Provider: "claude", Name: "Claude Code", Windows: []UsageWindow{{Name: "5 hours", Used: 3, ResetsAt: at(4 * time.Hour), WindowSecs: 18000}, {Name: "7 days", Used: 83, ResetsAt: at(43 * time.Hour), WindowSecs: week}}},
		{Provider: "cursor", Name: "Cursor", Windows: []UsageWindow{{Name: "Cursor Models", Used: 8}, {Name: "Other Models", Used: 100}}},
		{Provider: "codex", Name: "Codex", Windows: []UsageWindow{{Name: "7 days", Used: 0, ResetsAt: at(100 * time.Hour), WindowSecs: week}}},
		{Provider: "kimi", Name: "Kimi Code", Windows: []UsageWindow{{Name: "5 hours", Used: 0}, {Name: "7 days", Used: 0}}},
		{Provider: "zai", Name: "Z.ai", Windows: []UsageWindow{{Name: "5 hours", Used: 0}, {Name: "7 days", Used: 100, ResetsAt: at(60 * time.Hour), WindowSecs: week}}},
	}}
	if got := live.Level(now); got != QuotaPlenty {
		t.Fatalf("live level = %s", got)
	}
	live.Providers[0].Windows[1].Used = 95
	if got := live.Level(now); got != QuotaPlenty {
		t.Fatalf("claude out: %s", got)
	}
	// No Claude reading: the best provider's.
	if got := (&Usage{Providers: live.Providers[1:]}).Level(now); got != QuotaPlenty {
		t.Fatalf("without claude: %s", got)
	}
	if got := (*Usage)(nil).Level(now); got != QuotaUnknown {
		t.Fatalf("nil level = %s", got)
	}
}

// The pace follows the quota: hourly when plenty, every 3 h when normal,
// tick runs the work sessions at the test clock's time.
func tick(r Runner, p board.Project, now time.Time) { r.tickAgenda(now, []string{p.ID}) }

func drain(t *testing.T, s board.Store, p board.Project) {
	t.Helper()
	if _, err := s.TakeMainThrough(p.ID, mustMain(t, s, p).Next-1, false); err != nil {
		t.Fatal(err)
	}
}

// #686: right after a start, a project without a Focus gets its session
// at once; a restart while the alignment card waits doesn't ask again.

// Sessions follow changes: none while nothing changes, whatever the time;
// a change wakes one once it settles (5 min), at most 15 min after the
// first change, at least 10 min after the last session; the quota only
// shapes what the session does.
func TestWorkSessionFollowsChanges(t *testing.T) {
	r, s, p, now, level := agendaRunner(t, QuotaTight)
	withAgenda(t, s, p, testAgenda)
	start := *now
	at := func(d time.Duration) { *now = start.Add(d); tick(r, p, *now) }
	at(0)
	at(time.Minute)
	if len(agendaWakes(t, s, p)) != 0 {
		t.Fatal("a session with nothing new")
	}
	req, _ := s.CreateRequest(p.ID, "jordanlee", "Lower idle CPU", "do it")
	*now = start.Add(2 * time.Minute)
	finishNum(t, s, p, req.Number)
	at(3 * time.Minute)
	at(7 * time.Minute)
	if len(agendaWakes(t, s, p)) != 0 {
		t.Fatal("a session before the change settled")
	}
	at(8 * time.Minute)
	w := agendaWakes(t, s, p)
	if len(w) != 1 {
		t.Fatalf("no session 5 min after the change: %d", len(w))
	}
	for _, want := range []string{"NR-" + itoa(req.Number) + " done: Lower idle CPU", "Quota: tight"} {
		if !strings.Contains(w[0].Body, want) {
			t.Errorf("body lacks %q:\n%s", want, w[0].Body)
		}
	}
	if strings.Contains(w[0].Body, "子项不算") || strings.Contains(w[0].Body, "## Weekly") {
		t.Errorf("body:\n%s", w[0].Body)
	}
	drain(t, s, p)
	// Another change a minute later: the next session keeps 10 min from
	// the last one (18), though it settled at 14.
	*level = QuotaPlenty
	*now = start.Add(9 * time.Minute)
	s.PostMain(p.ID, "jordanlee", "顺便看看发送延迟", false)
	at(9 * time.Minute)
	at(14 * time.Minute)
	at(17 * time.Minute)
	if len(agendaWakes(t, s, p)) != 0 {
		t.Fatal("a session within 10 min of the last")
	}
	at(18 * time.Minute)
	if w := agendaWakes(t, s, p); len(w) != 1 || !strings.Contains(w[0].Body, "The person wrote 1 message") {
		t.Fatalf("second session: %+v", w)
	}
	drain(t, s, p)
	// Changes every 4 minutes never settle: the session comes 15 min
	// after the first.
	*level = QuotaTight
	for m := 30; m <= 45; m++ {
		if m%4 == 2 {
			*now = start.Add(time.Duration(m) * time.Minute)
			s.PostMain(p.ID, "jordanlee", "still here", false)
		}
		at(time.Duration(m) * time.Minute)
		if n := len(agendaWakes(t, s, p)); n > 0 {
			if m != 45 {
				t.Fatalf("session at +%d min, want +45 (15 min after the first change at +30)", m)
			}
			drain(t, s, p)
			break
		}
		if m == 45 {
			t.Fatal("no session 15 min after the first change")
		}
	}
	// Nothing for hours: no session.
	for h := 1; h <= 6; h++ {
		at(45*time.Minute + time.Duration(h)*time.Hour)
	}
	if len(agendaWakes(t, s, p)) != 0 {
		t.Fatal("a session with nothing new")
	}
}

// The system prompt tells the owner agent about its agenda, the quota and
// accepting threads itself; a trigger's wake carries the quota.
func TestAgendaPrompt(t *testing.T) {
	r, s, p, _, _ := agendaRunner(t, QuotaTight)
	sys := r.systemPrompt(p.ID)
	for _, removed := range []string{"AGENDA.md", "Goals / Working / Next", "agenda action=", "Roadmap"} {
		if strings.Contains(sys, removed) {
			t.Fatalf("prompt still mentions removed %q", removed)
		}
	}
	for _, want := range []string{"Work sessions:", "Self-acceptance", "Quota:", "tight: necessary repairs", "Review, decisions and credentials"} {
		if !strings.Contains(sys, want) {
			t.Errorf("system prompt lacks %q", want)
		}
	}
	m, err := s.WakeOwner(p.ID, board.OwnerWake{Ingestion: "ci-main", Kind: "finding", Finding: "CI failed"}, "CI failed on main")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	r.writeTurn(&b, p.ID, board.MainChannel{}, []board.MainMessage{m})
	if !strings.Contains(b.String(), "Quota: tight") {
		t.Fatalf("trigger wake lacks the quota:\n%s", b.String())
	}
	person, _ := s.PostMain(p.ID, "jordanlee", "hi", false)
	b.Reset()
	r.writeTurn(&b, p.ID, board.MainChannel{}, []board.MainMessage{person})
	if strings.Contains(b.String(), "Quota:") {
		t.Fatal("a person's message carries the quota")
	}
}

// finishNum takes a thread through its agent's report to done.
func finishNum(t *testing.T, s board.Store, p board.Project, n int) {
	t.Helper()
	s.Reply(p.ID, n, "claude", "claude", "Done: pushed.")
	if r, err := s.Change(p.ID, n, board.Resolved); err != nil || r.Status != board.Resolved {
		t.Fatalf("finish NR-%d: %s %v", n, r.Status, err)
	}
}

package owner

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
)

func alignWakes(t *testing.T, s board.Store, p board.Project) []board.MainMessage {
	t.Helper()
	var out []board.MainMessage
	for _, m := range mustMain(t, s, p).MainPending() {
		if m.Quiet && m.Wake != nil && m.Wake.Kind == "align" {
			out = append(out, m)
		}
	}
	return out
}

func takeAll(t *testing.T, s board.Store, p board.Project) {
	t.Helper()
	s.TakeMainThrough(p.ID, mustMain(t, s, p).Next-1, false)
}

func onboardWakes(t *testing.T, s board.Store, p board.Project) []board.MainMessage {
	t.Helper()
	var out []board.MainMessage
	for _, m := range mustMain(t, s, p).MainPending() {
		if m.Quiet && m.Wake != nil && m.Wake.Kind == "onboard" {
			out = append(out, m)
		}
	}
	return out
}

// FEN-727: a brand-new empty project sends an immediate onboarding wake
// (greeting + multi-select form) and suppresses Roadmap metrics alignment
// until the person answers or adds context.
func TestNewProjectOnboarding(t *testing.T) {
	r, s, _, now, _ := agendaRunner(t, QuotaTight) // onboarding runs even when quota is tight
	p, err := s.CreateProject(board.Project{
		Name:      "工作",
		CreatedBy: "Jordan Lee",
		Language:  "zh-CN",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, next, err := r.onboardIfDue(p.ID, board.AgendaBook{}, *now)
	if err != nil || !next.Equal(now.Add(time.Hour)) {
		t.Fatalf("onboard tick: next %v, err %v", next, err)
	}
	if aw := alignWakes(t, s, p); len(aw) != 0 {
		t.Fatalf("empty project must not get metrics alignment wake: %+v", aw)
	}
	ow := onboardWakes(t, s, p)
	if len(ow) != 1 {
		t.Fatalf("onboard wakes = %d, want 1", len(ow))
	}
	if !ready(ow, *now) {
		t.Fatal("onboard wake must be ready immediately without waiting eventSettle")
	}
	if !onlyOnboard(ow) || !onlyReview(ow) {
		t.Fatalf("onboard wake classification: onlyOnboard=%v onlyReview=%v", onlyOnboard(ow), onlyReview(ow))
	}
	for _, want := range []string{"## Project onboarding", "Person: Jordan Lee", "Language: zh-CN", "Project: 工作", `kind="single"`, "Picking one option submits immediately", "do NOT ask them to write project goals"} {
		if !strings.Contains(ow[0].Body, want) {
			t.Errorf("onboard body lacks %q:\n%s", want, ow[0].Body)
		}
	}
	takeAll(t, s, p)

	// Even after 10 minutes and 7 days, if the person hasn't answered or sent
	// anything, neither a second onboarding nor a metrics alignment card fires.
	for _, d := range []time.Duration{10 * time.Minute, 24 * time.Hour, 7 * 24 * time.Hour} {
		*now = now.Add(d)
		if _, _, err := r.onboardIfDue(p.ID, book(t, s, p), *now); err != nil {
			t.Fatal(err)
		}
		if len(onboardWakes(t, s, p)) != 0 || len(alignWakes(t, s, p)) != 0 {
			t.Fatalf("at +%s: unexpected wakes onboard=%d align=%d", d, len(onboardWakes(t, s, p)), len(alignWakes(t, s, p)))
		}
	}

	// Owner posts the onboarding multi-select form; person submits it.
	formMsg, err := s.PostForm(p.ID, "你最想让我先接手哪类工作？", board.MessageForm{
		Kind: "form",
		Fields: []board.FormField{{
			ID:       "first_tasks",
			Label:    "你最想让我先接手哪类工作？",
			Kind:     "single",
			Required: true,
			Other:    true,
			Options: []board.FormOption{
				{ID: "code", Label: "代码和 GitHub 相关工作"},
				{ID: "docs", Label: "文档、调研和写作"},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SubmitForm(p.ID, formMsg.ID, board.FormSubmission{
		Author: "Jordan Lee",
		Values: map[string]board.FormValue{"first_tasks": {Picks: []string{"code"}}},
	}); err != nil {
		t.Fatal(err)
	}
	pending := mustMain(t, s, p).MainPending()
	if len(pending) != 1 || pending[0].Wake == nil || pending[0].Wake.Kind != "form-response" {
		t.Fatalf("expected form-response wake, got %+v", pending)
	}
	if !strings.Contains(pending[0].Body, "This answers the project onboarding form") {
		t.Fatalf("form-response wake lacks onboarding guidance:\n%s", pending[0].Body)
	}
	if !ready(pending, *now) {
		t.Fatal("form-response wake must be ready immediately")
	}
	if !r.hasActivity(p.ID) {
		t.Fatal("submitting onboarding form should count as project activity")
	}
	if b := book(t, s, p); b.OnboardAnswered.IsZero() {
		t.Fatal("expected OnboardAnswered to be recorded")
	}
}

// FEN-727: older empty projects (>24h old) are not disturbed by onboarding
// and also do not receive metrics alignment cards while empty.
func TestOldEmptyProjectSkipsOnboarding(t *testing.T) {
	r, s, p, _, _ := agendaRunner(t, QuotaPlenty)
	later := p.Created.Add(48 * time.Hour)
	if _, _, err := r.onboardIfDue(p.ID, board.AgendaBook{}, later); err != nil {
		t.Fatal(err)
	}
	if len(onboardWakes(t, s, p)) != 0 || len(alignWakes(t, s, p)) != 0 {
		t.Fatalf("old empty project got wakes: onboard=%d align=%d", len(onboardWakes(t, s, p)), len(alignWakes(t, s, p)))
	}
}

// FEN-727 live Magpie test: verify real owner agent produces a Grok-Bot-style
// greeting + multi-select form in both Chinese and English, and drafts
// AGENDA.md after the user submits the form.
func TestLiveNewProjectOnboarding(t *testing.T) {
	if os.Getenv("FENNEC_LIVE_ONBOARD") != "1" {
		t.Skip("set FENNEC_LIVE_ONBOARD=1 to run against live Magpie")
	}
	for _, tc := range []struct {
		name string
		lang string
		dump string
	}{
		{name: "\u5de5\u4f5c", lang: "zh-CN", dump: os.Getenv("FENNEC_LIVE_ONBOARD_ZH")},
		{name: "Work", lang: "en-US", dump: os.Getenv("FENNEC_LIVE_ONBOARD_EN")},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			store := board.Store{Home: t.TempDir(), Role: "cloud"}
			p, err := store.CreateProject(board.Project{
				Name:      tc.name,
				CreatedBy: "Jordan Lee",
				Language:  tc.lang,
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			runOwner(t, ctx, Runner{Store: store, Magpie: NewMagpie()})
			var greeting, formMsg board.MainMessage
			waitFor(t, 2*time.Minute, func() bool {
				c, err := store.Main(p.ID)
				if err != nil {
					return false
				}
				greeting, formMsg = board.MainMessage{}, board.MainMessage{}
				for _, m := range c.Messages {
					if m.Agent && !m.System && !m.Quiet {
						if m.Form != nil {
							formMsg = m
						} else if greeting.ID == 0 {
							greeting = m
						}
					}
				}
				return greeting.ID > 0 && formMsg.ID > 0 && !c.Working && c.InFlight == nil
			})
			if formMsg.Form == nil || formMsg.Form.Kind != "form" || len(formMsg.Form.Fields) != 1 {
				t.Fatalf("unexpected form: %+v", formMsg.Form)
			}
			f := formMsg.Form.Fields[0]
			if f.Kind != "multi" || !f.Other || len(f.Options) < 4 {
				t.Fatalf("expected multi+other with >=4 options, got %+v", f)
			}
			c, _ := store.Main(p.ID)
			for _, m := range c.Messages {
				if m.Proposal != nil {
					t.Fatalf("must not post proposal/metrics card on empty project: %+v", m)
				}
			}
			t.Logf("[%s] Greeting: %s", tc.lang, greeting.Body)
			rawForm, _ := json.MarshalIndent(formMsg.Form, "", "  ")
			t.Logf("[%s] Form (body=%q):\n%s", tc.lang, formMsg.Body, string(rawForm))
			if tc.dump != "" {
				rawCh, _ := json.MarshalIndent(c, "", "  ")
				_ = os.WriteFile(tc.dump, rawCh, 0o644)
			}
			// Submit the first two options and verify AGENDA.md gets drafted.
			picks := []string{f.Options[0].ID}
			if len(f.Options) > 1 {
				picks = append(picks, f.Options[1].ID)
			}
			if _, err := store.SubmitForm(p.ID, formMsg.ID, board.FormSubmission{
				Author: "Jordan Lee",
				Values: map[string]board.FormValue{f.ID: {Picks: picks}},
			}); err != nil {
				t.Fatal(err)
			}
			waitFor(t, 2*time.Minute, func() bool {
				c, _ := store.Main(p.ID)
				if c.Working || c.InFlight != nil || len(c.MainPending()) > 0 {
					return false
				}
				for _, m := range c.Messages {
					if m.ID > formMsg.ID && m.Agent && !m.System && !m.Quiet {
						return true
					}
				}
				return false
			})
		})
	}
}

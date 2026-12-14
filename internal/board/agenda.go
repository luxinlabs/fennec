package board

import (
	"time"
)

// The owner agent's work sessions (FEN-471, #648, #650, #652, #654).
// Besides being woken by events, each project's owner agent runs periodic
// work sessions paced by subscription allowance, reading open threads and
// recent channel history to pick the next work worth moving.
//
// The sessions' state is the "agenda" section of watcher-ledger.json,
// under the ledger's lock (like the demand review's).

// AgendaName is the work sessions' persisted name among the triggers.
const AgendaName = "agenda"

// ProposeAgenda is the legacy agenda proposal action hidden by withoutAgendaEvents.
const ProposeAgenda = "agenda"

// AgendaAlignName is the retired alignment trigger name filtered from legacy feeds.
const AgendaAlignName = "agenda-align"

// AgendaWeek is the legacy agenda proposal payload hidden by withoutAgendaEvents.
type AgendaWeek struct {
	Kind      string   `json:"kind,omitempty"`
	Topic     string   `json:"topic,omitempty"`
	Direction []string `json:"direction,omitempty"`
	Week      string   `json:"week"`
	Done      []string `json:"done,omitempty"`
	Plan      []string `json:"plan,omitempty"`
}

// AgendaSession is one work session: when, why it started, and whether
// the owner agent was woken.
type AgendaSession struct {
	At time.Time `json:"at"`
	// Why: the changes since the last session it saw ("2 threads finished",
	// "the person edited the agenda"), or "week" for the weekly card.
	Why []string `json:"why,omitempty"`
	// Outcome: "quiet" (nothing changed, the model was not called),
	// "pending" (woken), "acted" or "nothing" (how the run ended).
	Outcome string `json:"outcome"`
	Actions int    `json:"actions,omitempty"`
	// Quota is how much allowance was left (owner/usage.go): it set the
	// pace.
	Quota string `json:"quota,omitempty"`
}

// AgendaBook is the work sessions' state.
type AgendaBook struct {
	Dispatch *AgendaDispatch `json:"dispatch,omitempty"`
	// Patrol is what the last work session saw (FEN-1383): spare dispatch
	// capacity wakes another one only after this differs.
	Patrol *AgendaPatrol `json:"patrol,omitempty"`
	// Last is the last session (quiet or not); Woke the last one that woke
	// the owner agent: what changed since then decides whether the next
	// one does.
	Last     time.Time       `json:"last,omitzero"`
	Woke     time.Time       `json:"woke,omitzero"`
	Sessions []AgendaSession `json:"sessions,omitempty"`
	// Onboarded is when the new-project onboarding wake was sent (FEN-727),
	// and OnboardAnswered when the person submitted the onboarding form.
	Onboarded       time.Time `json:"onboarded,omitzero"`
	OnboardAnswered time.Time `json:"onboard_answered,omitzero"`
}

// AgendaPatrol is the project's state as a work session found it
// (FEN-1383): the newest channel message that is neither the owner agent's
// nor a work session's own wake (the person's messages, thread events and
// trigger fires), a digest of every thread's status and whether it stalled,
// and a digest of the knowledge notes' file stats.
type AgendaPatrol struct {
	Message   int    `json:"message"`
	Threads   string `json:"threads"`
	Knowledge string `json:"knowledge"`
}

type AgendaDispatch struct {
	Checked     time.Time `json:"checked"`
	IdleSince   time.Time `json:"idle_since,omitzero"`
	IdleSeconds int64     `json:"idle_seconds"`
	Candidates  int       `json:"candidates"`
	Running     int       `json:"running"`
	Capacity    int       `json:"capacity"`
	Quota       string    `json:"quota"`
}

const agendaSessionsKept = 60

// ChangeAgenda changes a project's work-session state under the ledger's
// lock and returns it as written.
func (s Store) ChangeAgenda(project string, change func(*AgendaBook) error) (AgendaBook, error) {
	var out AgendaBook
	_, err := s.ChangeLedger(project, func(b *WatcherBook) error {
		if b.Agenda == nil {
			b.Agenda = &AgendaBook{}
		}
		if err := change(b.Agenda); err != nil {
			return err
		}
		if n := len(b.Agenda.Sessions); n > agendaSessionsKept {
			b.Agenda.Sessions = append([]AgendaSession(nil), b.Agenda.Sessions[n-agendaSessionsKept:]...)
		}
		out = *b.Agenda
		return nil
	})
	return out, err
}

// FinishAgendaSession records how the latest woken session ended.
func (s Store) FinishAgendaSession(project string, actions []string) error {
	_, err := s.ChangeAgenda(project, func(a *AgendaBook) error {
		for i := len(a.Sessions) - 1; i >= 0; i-- {
			if a.Sessions[i].Outcome == "pending" {
				a.Sessions[i].Outcome, a.Sessions[i].Actions = "nothing", len(actions)
				if len(actions) > 0 {
					a.Sessions[i].Outcome = "acted"
				}
				break
			}
		}
		return nil
	})
	return err
}

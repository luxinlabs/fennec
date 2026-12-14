package board

import (
	"time"
)

// The owner agent's work sessions (FEN-471, #648, #650, #652, #654).
// Besides being woken by events, each project's owner agent works its
// agenda (AGENDA.md: Goal, Recently done, Now, Next, Later; FEN-484) around the
// clock, at a pace set by how much of the subscriptions' allowance is
// left: it picks the next thing most worth moving, does it, and keeps the
// agenda up to date.
//
// The sessions' state is the "agenda" section of watcher-ledger.json,
// under the ledger's lock (like the demand review's).

// AgendaName is the work sessions' name among the triggers.
const AgendaName = "agenda"

// ProposeAgenda is an agenda card (WatcherProposal.Agenda): the person's
// one light way to align the owner agent's priorities (#659).
const ProposeAgenda = "agenda"

// Agenda card kinds.
const (
	// AgendaCardWeek: once a week, what moved and what is planned.
	AgendaCardWeek = "week"
	// AgendaCardAlign: whenever progress calls for it (a milestone reached,
	// a Focus done or stuck, the direction looking wrong): the next
	// milestone or a change of priorities, for the person's yes (#659).
	AgendaCardAlign = "align"
)

// AgendaAlignName (FEN-475) is the agenda alignment's name among the
// triggers: when the agenda is empty, thin or long unconfirmed, it wakes the
// owner agent to ask the person what the project should be measured by,
// with its own recommendation, on an alignment card.
const AgendaAlignName = "agenda-align"

// AgendaTopicMetrics marks an alignment card that asks for the project's
// north-star metrics (FEN-475): its list is the recommended metrics.
const AgendaTopicMetrics = "metrics"

// AgendaWeek is an agenda card's content.
type AgendaWeek struct {
	// Kind is AgendaCardWeek (the default) or AgendaCardAlign.
	Kind string `json:"kind,omitempty"`
	// Topic is AgendaTopicMetrics on an alignment card asking for the
	// project's metrics (FEN-475), else empty.
	Topic string `json:"topic,omitempty"`
	// Direction is, on a metrics card for an agenda with none yet, the
	// Direction the owner agent drafted for the person to confirm
	// (FEN-475, #691).
	Direction []string `json:"direction,omitempty"`
	// Week is the ISO week it was posted in, e.g. "2026-W49", in the
	// person's zone.
	Week string `json:"week"`
	// Done is what moved (last week, or since the last alignment), Plan
	// what is planned or proposed next: one short line each, in the
	// person's language.
	Done []string `json:"done,omitempty"`
	Plan []string `json:"plan,omitempty"`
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
	Aligned  time.Time       `json:"aligned,omitzero"`
	Sessions []AgendaSession `json:"sessions,omitempty"`
	// Reformat is when a session last asked the owner agent to rewrite an
	// agenda not yet in the format (FEN-484), so it asks at most daily.
	Reformat        time.Time `json:"reformat,omitzero"`
	Reviewed        string    `json:"reviewed,omitempty"`
	ReviewRequested string    `json:"review_requested,omitempty"`
	// Onboarded is when the new-project onboarding wake was sent (FEN-727),
	// and OnboardAnswered when the person submitted the onboarding form.
	Onboarded       time.Time `json:"onboarded,omitzero"`
	OnboardAnswered time.Time `json:"onboard_answered,omitzero"`
}

// AgendaPatrol is the project's state as a work session found it
// (FEN-1383): the newest channel message that is neither the owner agent's
// nor a work session's own wake (the person's messages, thread events and
// trigger fires), a digest of every thread's status and whether it stalled,
// and a digest of the knowledge notes' file stats (AGENDA.md included).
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

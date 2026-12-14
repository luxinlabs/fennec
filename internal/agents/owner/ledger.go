package owner

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"fennec/internal/board"
	"fennec/internal/ingestion"
)

func orDuration(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// agendaState keeps each project's in-memory work-session and onboarding
// deadlines.
type agendaState struct {
	mu          sync.Mutex
	agenda      map[string]*agendaMem
	onboardNext map[string]time.Time
}

func newAgendaState() *agendaState {
	return &agendaState{agenda: map[string]*agendaMem{}, onboardNext: map[string]time.Time{}}
}

func (s *agendaState) agendaOf(project string) *agendaMem {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.agenda == nil {
		s.agenda = map[string]*agendaMem{}
	}
	m := s.agenda[project]
	if m == nil {
		m = &agendaMem{}
		s.agenda[project] = m
	}
	return m
}

func (s *agendaState) onboardDue(project string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	next, known := s.onboardNext[project]
	return !known || next.IsZero() || !now.Before(next)
}

func (s *agendaState) setOnboardNext(project string, next time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.onboardNext == nil {
		s.onboardNext = map[string]time.Time{}
	}
	s.onboardNext[project] = next
}

// Credit is which watchers a run did something about.
type Credit struct {
	mu       sync.Mutex
	watchers map[string]bool
}

func (r Runner) newCredit(project string) *Credit {
	return &Credit{watchers: map[string]bool{}}
}

// give credits a watcher: the run did something about its wake.
func (c *Credit) give(watcher string) {
	if c == nil || watcher == "" {
		return
	}
	c.mu.Lock()
	c.watchers[watcher] = true
	c.mu.Unlock()
}

func (c *Credit) has(watcher string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.watchers[watcher]
}

// wakesOf are the watchers' wakes among messages.
func wakesOf(messages []board.MainMessage) []board.OwnerWake {
	var out []board.OwnerWake
	for _, m := range messages {
		if m.Quiet && m.Wake != nil && m.Wake.Ingestion != "" {
			out = append(out, *m.Wake)
		}
	}
	return out
}

// allQuiet reports whether messages are only watchers' wakes.
func allQuiet(messages []board.MainMessage) bool {
	for _, m := range messages {
		if !m.Quiet || m.Event != nil {
			return false
		}
	}
	return true
}

// onlyReview reports whether the quiet wakes among messages are all
// work-session / demand / onboarding wakes.
func onlyReview(messages []board.MainMessage) bool {
	n := 0
	for _, m := range messages {
		if m.Quiet && m.Wake != nil {
			if m.Wake.Kind != "demand" && m.Wake.Kind != "agenda" && m.Wake.Kind != "align" && m.Wake.Kind != "onboard" {
				return false
			}
			n++
		}
	}
	return n > 0
}

// actionName is a tool call as tool:action, e.g. "thread:follow_up".
func actionName(name string, raw []byte) string {
	var in struct{ Action string }
	if json.Unmarshal(raw, &in) == nil && in.Action != "" {
		return name + ":" + in.Action
	}
	return name
}

// settleLedger records, at the end of a run, what it made of each watcher
// wake it was given: acted on or not.
func (r Runner) settleLedger(project string, a *run, wakes []board.OwnerWake, onlyWatchers bool) {
	if len(wakes) == 0 {
		return
	}
	for _, w := range wakes {
		if w.Kind == "align" {
			continue
		}
		if w.Kind == "agenda" {
			if err := r.Store.FinishAgendaSession(project, a.actions); err != nil {
				log.Printf("work session %s: %v", project, err)
			}
			if err := r.Store.LedgerActed(project, w.Ingestion, len(a.actions) > 0); err != nil {
				log.Printf("work ledger %s: %v", project, err)
			}
			continue
		}
		acted := a.tools.Credit.has(w.Ingestion) || (onlyWatchers && a.acted)
		if err := r.Store.LedgerActed(project, w.Ingestion, acted); err != nil {
			log.Printf("watcher ledger %s: %v", project, err)
		}
	}
}

func writeLedgerLine(b *strings.Builder, name, title string, cadence time.Duration, health string, l board.WatcherLedger, now time.Time) {
	fmt.Fprintf(b, "- %s", name)
	if title != "" {
		fmt.Fprintf(b, " (%s", title)
		if cadence > 0 {
			fmt.Fprintf(b, ", every %s", board.Span(cadence).String())
		}
		b.WriteString(")")
	}
	if health != "" && health != string(ingestion.OK) {
		fmt.Fprintf(b, " [%s]", health)
	}
	fmt.Fprintf(b, ": fired %d, acted %d, accepted %d, rejected %d, ignored %d", l.Fired, l.Acted, l.Accepted, l.Rejected, l.Ignored)
	if !l.LastFired.IsZero() {
		fmt.Fprintf(b, ", last fired %s ago", ago(now.Sub(l.LastFired)))
	} else if !l.Since.IsZero() {
		fmt.Fprintf(b, ", never fired in %s", ago(now.Sub(l.Since)))
	}
	b.WriteString("\n")
}

// writeLedger is the ledger in the ingestion tool's status.
func writeLedger(b *strings.Builder, book board.WatcherBook, statuses []ingestion.Status, now time.Time) {
	if len(book.Ledger) == 0 {
		return
	}
	b.WriteString("## Ledger\n")
	for _, st := range statuses {
		if l := book.Ledger[st.Name]; l != nil {
			writeLedgerLine(b, st.Name, "", 0, "", *l, now)
		}
	}
	b.WriteString("\n")
}

// withReviewGuide puts the demand, work-session and completion guides before the
// prompt's last paragraph.
func withReviewGuide(prompt string) string {
	guide := demandGuide + workSessionGuide + completionGuide
	const before = "\nWhen the person answers a thread's question here"
	if i := strings.LastIndex(prompt, before); i >= 0 {
		return prompt[:i] + "\n" + guide + prompt[i:]
	}
	return prompt + "\n\n" + guide
}

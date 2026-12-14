package owner

import (
	"crypto/sha256"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"fennec/internal/board"
)

const (
	dispatchGap            = 10 * time.Minute
	maxDispatchNoopBackoff = 4 * time.Hour
)

// dispatchCapacityGap backs off repeated "unused dispatch capacity" wakes when
// consecutive prior work sessions ended with no action ("nothing"), preventing
// idle projects from burning 144 no-op wakes/day (FEN-1238). Any acted session
// or pending session resets the gap back to minGap.
func dispatchCapacityGap(minGap time.Duration, sessions []board.AgendaSession) time.Duration {
	streak := 0
	for i := len(sessions) - 1; i >= 0; i-- {
		if sessions[i].Outcome != "nothing" {
			break
		}
		streak++
	}
	if streak == 0 {
		return minGap
	}
	gap := 30 * time.Minute
	if minGap*3 > gap {
		gap = minGap * 3
	}
	for i := 1; i < streak && gap < maxDispatchNoopBackoff; i++ {
		gap = min(gap*2, maxDispatchNoopBackoff)
	}
	return gap
}

// patrolState is the project's state that a capacity wake compares with the
// last work session's (FEN-1383): spare capacity alone, however long it
// lasts, wakes nobody while the channel, the threads and the knowledge
// notes are as that session found them. A stalled thread differs from a
// running one, so a stall is a change too.
func (r Runner) patrolState(project string) board.AgendaPatrol {
	var seen board.AgendaPatrol
	if c, err := r.Store.Main(project); err == nil {
		for _, m := range c.Messages {
			if m.Agent || m.Wake != nil && m.Wake.Ingestion == board.AgendaName {
				continue
			}
			seen.Message = max(seen.Message, m.ID)
		}
	}
	if list, err := r.Store.Requests(project); err == nil {
		states := make([]string, 0, len(list))
		for _, s := range list {
			states = append(states, fmt.Sprintf("%08d:%s:%t", s.Number, s.Status, s.Stalled()))
		}
		sort.Strings(states)
		seen.Threads = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(states, ";"))))[:16]
	}
	seen.Knowledge = knowledgeStamp(r.Store.KnowledgePath(project))
	return seen
}

// knowledgeStamp changes whenever a knowledge note is written, added or
// removed: a digest of the notes' names, sizes and modification times.
func knowledgeStamp(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		if info, err := e.Info(); err == nil {
			fmt.Fprintf(&b, "%s:%d.%d;", e.Name(), info.ModTime().UnixNano(), info.Size())
		}
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(b.String())))[:16]
}

// patrolKnowledgeSeen keeps the owner agent's own knowledge edits from
// counting as a change for the next capacity wake (FEN-1383).
func patrolKnowledgeSeen(store Board, project string) {
	book, err := store.WatcherBook(project)
	if err != nil || book.Agenda == nil || book.Agenda.Patrol == nil {
		return
	}
	stamp := knowledgeStamp(store.KnowledgePath(project))
	_, _ = store.ChangeAgenda(project, func(agenda *board.AgendaBook) error {
		if agenda.Patrol != nil {
			agenda.Patrol.Knowledge = stamp
		}
		return nil
	})
}

func (r Runner) dispatchProgress(project, level string, previous *board.AgendaDispatch, now time.Time) (*board.AgendaDispatch, error) {
	state := &board.AgendaDispatch{Checked: now, Quota: level}
	switch level {
	case QuotaPlenty:
		state.Capacity = 3
	case QuotaNormal, QuotaUnknown:
		state.Capacity = 1
	}
	threads, err := r.Store.Requests(project)
	if err != nil {
		return nil, err
	}
	for _, thread := range threads {
		if thread.Status == board.Working {
			state.Running++
		} else if thread.Status != board.Resolved {
			state.Candidates++
		}
	}
	if state.Running < state.Capacity && (state.Candidates > 0 || r.hasActivity(project)) {
		state.IdleSince = now
		if previous != nil && !previous.IdleSince.IsZero() {
			state.IdleSince = previous.IdleSince
		}
		state.IdleSeconds = int64(now.Sub(state.IdleSince).Seconds())
	}
	_, err = r.Store.ChangeAgenda(project, func(book *board.AgendaBook) error {
		book.Dispatch = state
		return nil
	})
	return state, err
}

func (r Runner) dispatchPending(project string) bool {
	channel, err := r.Store.Main(project)
	if err != nil {
		return true
	}
	for _, message := range channel.MainPending() {
		if message.Wake != nil && message.Wake.Ingestion == board.AgendaName {
			return true
		}
	}
	return false
}

func dispatchSection(state *board.AgendaDispatch) string {
	return fmt.Sprintf("\n## Dispatch capacity\n\n%d open non-working threads, %d working threads, target %d concurrent threads; spare capacity has persisted for %d seconds. Review and requests awaiting a decision or credentials block only their own dependent work. Check recent channel messages and open threads (thread_list / thread_search) to follow up, retry failed or stalled work, or start independent next work until capacity is filled.\n", state.Candidates, state.Running, state.Capacity, state.IdleSeconds)
}

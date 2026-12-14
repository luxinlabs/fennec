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

func agendaCandidates(body string) int {
	type item struct {
		indent                   int
		eligible, children, done bool
	}
	var stack []item
	count := 0
	flush := func(indent int) {
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			last := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if last.eligible && !last.children {
				count++
			}
		}
	}
	role := ""
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			flush(-1)
			role, _ = board.AgendaRole(strings.TrimPrefix(trimmed, "## "))
			continue
		}
		if role != board.AgendaWorking && role != board.AgendaNext {
			continue
		}
		text, _, done, ok := board.AgendaItem(line)
		if !ok {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " \t"))
		flush(indent)
		if len(stack) > 0 {
			parent := &stack[len(stack)-1]
			parent.children = true
			done = done || parent.done
		}
		stack = append(stack, item{indent: indent, done: done, eligible: !done && text != "" && len(board.AgendaThreads(line)) == 0 && !board.IsAgendaMaintenance(text)})
	}
	flush(-1)
	return count
}

func (r Runner) dispatchProgress(project, text, level string, previous *board.AgendaDispatch, now time.Time) (*board.AgendaDispatch, error) {
	state := &board.AgendaDispatch{Checked: now, Candidates: agendaCandidates(text), Quota: level}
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
		}
	}
	if state.Candidates > 0 && state.Running < state.Capacity {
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
	return fmt.Sprintf("\n## Dispatch capacity\n\n%d unthreaded agenda candidates, %d working threads, target %d concurrent threads; spare capacity has persisted for %d seconds. Review and requests awaiting a decision or credentials block only their own dependent work. Search existing threads, then dispatch independent work from Working, then Next until capacity is filled. When Working has no actionable work, promote the next item from Next into Working and replenish Next within the project's Goals. If a candidate is blocked, record its concrete dependency and continue with others.\n", state.Candidates, state.Running, state.Capacity, state.IdleSeconds)
}

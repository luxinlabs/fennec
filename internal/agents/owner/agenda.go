package owner

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"fennec/internal/board"
	"fennec/internal/ingestion"
)

// Work sessions (FEN-471, #648, #650, #652, #654, #686): besides events,
// the owner agent keeps moving its agenda (AGENDA.md) forward, around the
// clock. Changes are coalesced; unused dispatch capacity also wakes a
// session after ten minutes, but only when the channel, the threads or the
// knowledge notes are not as the last session found them (FEN-1383).
//
//  1. Every minute, per project, a few stats (the threads' directory, the
//     channel, the triggers' feed and declarations) tell whether anything
//     was written; only then the cheap pass in code reads what changed
//     since the last session that woke the agent, other than by the agent
//     itself: threads that finished, failed or went to review, the
//     person's messages, edits to the agenda by anyone else, the Focus
//     triggers' fires.
//  2. A quiet wake hands that to the owner agent, which picks the next
//     thing most worth moving, does it, and updates AGENDA.md with why.
//     It comes once the changes settle (Settle, 5 min without another),
//     at most MaxWait (15 min) after the first, and at least MinGap
//     (10 min) after the last session. Basis: thread events on 11-30 and
//     12-01 (121) came a median 3.2 min apart (p75 6.7, p90 13.1); waiting
//     5 quiet minutes folds a burst into one session (41 sessions instead
//     of 84 at 2 min), and each thread event already gets its own event
//     run at once, so a session needn't be quicker than that.
//
// The quota (usage.go) decides how much work a session starts, not when it
// comes (#686): its wake carries the Quota line, and an unknown reading is
// the middle level. A session costs about what an event run does (median
// 30k base-input tokens, p90 83k, over 110 runs on 2026-12-01).

// AgendaConfig paces the work sessions.
type AgendaConfig struct {
	Off bool
	// Settle, MaxWait and MinGap pace sessions after changes (5, 15 and
	// 10 min).
	Settle, MaxWait, MinGap time.Duration
	// Repos is where the projects' repositories are checked out (default
	// ~/repos/<owner>/<name>); a new project's README comes from there.
	Repos string
}

func (c AgendaConfig) repos() string {
	if c.Repos != "" {
		return c.Repos
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "repos")
}

func (c AgendaConfig) settle() time.Duration  { return orDuration(c.Settle, 5*time.Minute) }
func (c AgendaConfig) maxWait() time.Duration { return orDuration(c.MaxWait, 15*time.Minute) }
func (c AgendaConfig) minGap() time.Duration  { return orDuration(c.MinGap, 10*time.Minute) }

// agendaCheck is how often each project's few stats are looked at.
const agendaCheck = time.Minute

// AgendaConfigFromEnv: FENNEC_AGENDA=off, FENNEC_AGENDA_SETTLE (5m),
// FENNEC_AGENDA_MAX_WAIT (15m), FENNEC_AGENDA_MIN_GAP (10m),
// FENNEC_AGENDA_ALIGN=off.
func AgendaConfigFromEnv() AgendaConfig {
	var c AgendaConfig
	c.Off = strings.EqualFold(os.Getenv("FENNEC_AGENDA"), "off")
	for name, into := range map[string]*time.Duration{
		"FENNEC_AGENDA_SETTLE":   &c.Settle,
		"FENNEC_AGENDA_MAX_WAIT": &c.MaxWait,
		"FENNEC_AGENDA_MIN_GAP":  &c.MinGap,
	} {
		if v := os.Getenv(name); v != "" {
			if d, err := time.ParseDuration(v); err == nil && d > 0 {
				*into = d
			} else {
				log.Printf("work sessions: ignoring %s=%q", name, v)
			}
		}
	}
	return c
}

// agendaMem is a project's work-session state in memory: when it is next
// looked at, the stats seen last, and the changes waiting for a session.
type agendaMem struct {
	next        time.Time
	stamp       string
	first, last time.Time
}

// tickAgenda runs the work sessions and project onboarding that are due;
// it reads nothing for a project before its next look.
func (r Runner) tickAgenda(now time.Time, projects []string) {
	if r.Agenda.Off || r.agenda == nil {
		return
	}
	for _, p := range projects {
		m := r.agenda.agendaOf(p)
		if !now.Before(m.next) {
			next, err := r.agendaIfDue(p, m, now)
			if err != nil {
				log.Printf("work session %s: %v", p, err)
				next = now.Add(time.Minute)
			}
			m.next = next
		}
		if r.agenda.onboardDue(p, now) {
			if book, err := r.Store.WatcherBook(p); err == nil {
				var agenda board.AgendaBook
				if book.Agenda != nil {
					agenda = *book.Agenda
				}
				if _, next, err := r.onboardIfDue(p, agenda, now); err != nil {
					log.Printf("project onboarding %s: %v", p, err)
					r.agenda.setOnboardNext(p, now.Add(time.Minute))
				} else if !next.IsZero() {
					r.agenda.setOnboardNext(p, next)
				} else {
					r.agenda.setOnboardNext(p, now.Add(4*time.Hour))
				}
			}
		}
	}
}

// agendaStamp changes whenever the project's threads, channel or triggers
// are written: a few stats.
func (r Runner) agendaStamp(project string) string {
	var b strings.Builder
	b.WriteString(r.Store.ProjectStamp(project))
	dir := r.Store.MainDir(project)
	for _, f := range []string{"channel.json", "ingestions.json", "watchers.json"} {
		if info, err := os.Stat(filepath.Join(dir, f)); err == nil {
			fmt.Fprintf(&b, "%d.%d;", info.ModTime().UnixNano(), info.Size())
		} else {
			b.WriteString("-;")
		}
	}
	return b.String()
}

// agendaIfDue starts a project's work session when one is due and returns
// when to look again.
func (r Runner) agendaIfDue(project string, m *agendaMem, now time.Time) (time.Time, error) {
	if _, err := r.Store.Project(project); err != nil {
		if errors.Is(err, board.ErrNotFound) {
			return now.Add(agendaCheck), nil
		}
		return now.Add(agendaCheck), err
	}
	loc := r.zone(project)
	b, err := r.Store.WatcherBook(project)
	if err != nil {
		return now.Add(time.Minute), err
	}
	var a board.AgendaBook
	if b.Agenda != nil {
		a = *b.Agenda
	}
	since := a.Woke
	if since.IsZero() {
		since = a.Last
	}
	if since.IsZero() {
		since = now.Add(-24 * time.Hour)
	}
	text := r.agendaText(project)
	quota := r.dispatchQuota(project, now)
	level := quota.Level(now)
	dispatch, err := r.dispatchProgress(project, text, level, a.Dispatch, now)
	if err != nil {
		return now.Add(agendaCheck), err
	}
	var why []string
	var lastDigest time.Time
	if b.Demand != nil {
		lastDigest = b.Demand.LastDigest
	}
	activity := r.triggerActivity(project, lastDigest, now)
	digest := len(activity) > 0 && now.Sub(lastDigest) >= digestEvery
	if digest && now.Sub(a.Woke) >= r.Agenda.minGap() && !r.dispatchPending(project) {
		why = append(why, "daily summary")
	}
	capacityGap := dispatchCapacityGap(r.Agenda.minGap(), a.Sessions)
	// FEN-1383: spare capacity wakes a session only when the project is not
	// as the last session found it; idle time alone never does.
	seen := r.patrolState(project)
	if (a.Patrol == nil || *a.Patrol != seen) && !dispatch.IdleSince.IsZero() && now.Sub(dispatch.IdleSince) >= dispatchGap && now.Sub(a.Woke) >= capacityGap && !r.dispatchPending(project) {
		why = append(why, "unused dispatch capacity")
	}
	// FEN-484 / FEN-919 / FEN-926: an agenda not yet in the three-section
	// format gets a session to migrate it, at most once a day (until the owner
	// agent has).
	oldFormat := ""
	if text != "" {
		oldFormat = board.AgendaOldFormat(text)
		if a.Reviewed != board.AgendaReviewRevision(text) {
			if oldFormat != "" {
				oldFormat += "; "
			}
			oldFormat += "review three-section Roadmap format for this content revision"
		}
	}
	reviewRevision := board.AgendaReviewRevision(text)
	firstReview := text != "" && a.Reviewed != reviewRevision && !strings.HasPrefix(a.ReviewRequested, board.AgendaReviewVersion)
	reformat := oldFormat != "" && (firstReview || now.Sub(a.Reformat) >= reformatGap)
	if reformat {
		why = append(why, "agenda format")
	}
	if st := r.agendaStamp(project); st != m.stamp {
		m.stamp = st
		if changed, _ := r.agendaChanges(project, since, now); len(changed) > 0 {
			if m.first.IsZero() {
				m.first = now
			}
			m.last = now
		}
	}
	due := len(why) > 0
	if !due && !m.first.IsZero() {
		at := m.last.Add(r.Agenda.settle())
		if cap := m.first.Add(r.Agenda.maxWait()); cap.Before(at) {
			at = cap
		}
		if gap := a.Woke.Add(r.Agenda.minGap()); gap.After(at) {
			at = gap
		}
		if now.Before(at) {
			if next := now.Add(agendaCheck); next.Before(at) {
				at = next
			}
			return at, nil
		}
		due = true
	}
	if !due {
		return now.Add(agendaCheck), nil
	}
	if r.dispatchPending(project) {
		return now.Add(agendaCheck), nil
	}
	changed, lines := r.agendaChanges(project, since, now)
	why = append(why, changed...)
	if _, err := r.Store.ChangeAgenda(project, func(b *board.AgendaBook) error {
		b.Last, b.Woke = now, now
		b.Patrol = &seen
		if reformat {
			b.Reformat = now
			b.ReviewRequested = reviewRevision
		}
		b.Sessions = append(b.Sessions, board.AgendaSession{At: now, Why: why, Outcome: "pending", Quota: level})
		return nil
	}); err != nil {
		return now.Add(time.Minute), err
	}
	m.first, m.last = time.Time{}, time.Time{}
	body := r.agendaBody(project, now, since, changed, lines) + dispatchSection(dispatch) + formatSection(oldFormat, reformat) + "\n" + quota.Line(now, loc) + "\n"
	if digest {
		body += digestSection(activity, loc)
	}
	if _, err := r.Store.WakeOwner(project, board.OwnerWake{Ingestion: board.AgendaName, Kind: "agenda",
		Finding: "work session", Count: len(why)}, body); err != nil {
		return now.Add(time.Minute), err
	}
	if digest {
		if _, err := r.Store.ChangeDemand(project, func(d *board.DemandBook) error {
			d.LastDigest = now
			return nil
		}); err != nil {
			return now.Add(agendaCheck), err
		}
	}
	// The wake itself is a write; what the session does is the agent's.
	m.stamp = r.agendaStamp(project)
	log.Printf("work session %s: started (%s; quota %s; %d bytes)", project, strings.Join(why, ", "), level, len(body))
	r.agendaStatus(project, now, true)
	return now.Add(agendaCheck), nil
}

// reformatGap: an agenda left in the older format is asked to be
// rewritten again after this.
const reformatGap = 24 * time.Hour

// formatSection asks the owner agent to migrate an agenda that is not in
// the three-section format yet (FEN-919 / FEN-926).
func formatSection(why string, ask bool) string {
	if !ask || why == "" {
		return ""
	}
	return "\n## Agenda format\n\nAGENDA.md needs migration to the three-section Roadmap format (Goals / Working / Next) (" + why + "). Read it with knowledge action=read. Collapse legacy objectives/OKRs into concise priority-ordered lines under Goals preserving original intent, strip all [O·KR] labels, merge Backlog/Later into Next, drop any legacy Shipped section, and keep every open item, dependency and thread link intact. Rewrite as Your agenda says. Read the final AGENDA and call agenda action=reviewed with its review_revision only after actually reviewing it. Then continue the work session.\n"
}

// hasActivity: the project has a thread, a message from the person, or an
// answered form (such as the onboarding form, FEN-727).
func (r Runner) hasActivity(project string) bool {
	if list, err := r.Store.Requests(project); err == nil && len(list) > 0 {
		return true
	}
	if c, err := r.Store.Main(project); err == nil {
		for _, m := range c.Messages {
			if !m.Agent && !m.System && !m.Quiet {
				return true
			}
			if m.Form != nil && m.Form.State == "submitted" {
				return true
			}
		}
	}
	return false
}

// agendaChanges is what changed since the last session that woke the
// agent, other than by the agent itself: a short reason per kind (why) and
// the detail lines for the wake.
func (r Runner) agendaChanges(project string, since, now time.Time) (why, lines []string) {
	loc := r.zone(project)
	key := project
	if p, err := r.Store.Project(project); err == nil {
		key = p.Key
	}
	if list, err := r.Store.Requests(project); err == nil {
		var moved []board.Summary
		for _, s := range list {
			if s.OutcomeTime().After(since) && !s.OutcomeTime().After(now) {
				switch s.Status {
				case board.Resolved, board.Failed, board.Review:
					moved = append(moved, s)
				}
			}
		}
		sort.SliceStable(moved, func(i, j int) bool { return moved[i].OutcomeTime().Before(moved[j].OutcomeTime()) })
		if len(moved) > 0 {
			why = append(why, fmt.Sprintf("%d thread(s) finished", len(moved)))
			for _, s := range moved[max(0, len(moved)-8):] {
				lines = append(lines, fmt.Sprintf("%s-%d %s: %s (%s)", key, s.Number, board.EventStatusWord(s.Status), oneLine(s.Title, 80), stamp(s.OutcomeTime(), loc, "2006-01-02 15:04:05")))
			}
			if len(moved) > 8 {
				lines = append(lines, fmt.Sprintf("and %d more (thread_list)", len(moved)-8))
			}
		}
	}
	if c, err := r.Store.Main(project); err == nil {
		n := 0
		for _, m := range c.Messages {
			if !m.Agent && !m.System && !m.Quiet && m.At.After(since) {
				n++
			}
		}
		if n > 0 {
			why = append(why, fmt.Sprintf("%d message(s) from the person", n))
			lines = append(lines, fmt.Sprintf("The person wrote %d message(s) in the channel (already answered; history_read for them).", n))
		}
	}
	if changes, err := r.Store.KnowledgeChanges(project, agendaDoc()); err == nil {
		n := 0
		for _, c := range changes {
			if c.At.After(since) && c.By != ownerBy {
				n++
				lines = append(lines, fmt.Sprintf("%s edited %s.md %s: %s", c.By, agendaDoc(), stamp(c.At, loc, "01-02 15:04"), oneLine(c.Summary, 160)))
			}
		}
		if n > 0 {
			why = append(why, "the agenda was edited")
		}
	}
	return why, lines
}

// agendaText returns AGENDA.md's body when it has any non-heading entries, or "".
func (r Runner) agendaText(project string) string {
	c, _, err := r.Store.KnowledgeDoc(project, agendaDoc())
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(c.Body, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
			return c.Body
		}
	}
	return ""
}

// agendaDoc is the agenda's note, AGENDA.md (FEN-470).
func agendaDoc() string { return board.AgendaDoc }

// agendaBody is the wake: what changed and the open threads count.
// The instructions are in the (cached) system prompt.
func (r Runner) agendaBody(project string, now, since time.Time, why, lines []string) string {
	var b strings.Builder
	loc := r.zone(project)
	fmt.Fprintf(&b, "## Work session (%s)\n\n", stamp(now, loc, "01-02 15:04"))
	if len(why) > 0 {
		fmt.Fprintf(&b, "Since your last session (%s):\n", stamp(since, loc, "01-02 15:04"))
		for _, l := range lines {
			b.WriteString("- " + l + "\n")
		}
	} else {
		b.WriteString("Nothing changed since your last session.\n")
	}
	if list, err := r.Store.Requests(project); err == nil {
		counts := map[string]int{}
		for _, s := range list {
			if s.Status != board.Resolved {
				counts[s.Status]++
			}
		}
		fmt.Fprintf(&b, "\nOpen threads: %d working, %d in review, %d failed.\n", counts[board.Working], counts[board.Review], counts[board.Failed])
	}
	return b.String()
}

// agendaStatus lists the work sessions among the triggers, like the
// reviews: one the runner runs, always well.
func (r Runner) agendaStatus(project string, now time.Time, woke bool) {
	st := ingestion.Status{Name: board.AgendaName, Project: project, Title: "Work progress",
		Cadence: r.Agenda.minGap(), Health: ingestion.OK, Since: now,
		Last: &ingestion.Heartbeat{Started: now, At: now, OK: true}}
	if f, err := r.Store.Ingestions(project); err == nil {
		for _, old := range f.Ingestions {
			if old.Name == st.Name {
				st.Since, st.LastItems = old.Since, old.LastItems
			}
		}
	}
	if woke {
		st.Last.Items, st.LastItems = 1, now
	}
	if err := r.Store.SetIngestionStatus(project, st); err != nil {
		log.Printf("work session %s: %v", project, err)
	}
}

// agendaTool acknowledges a completed AGENDA.md format migration review.
var agendaTool = map[string]any{
	"name":        "agenda",
	"description": "Acknowledge AGENDA.md 3-section format review after reading it (action=reviewed, revision=review_revision).",
	"inputSchema": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action":   map[string]any{"type": "string", "enum": []string{"reviewed"}},
			"revision": map[string]any{"type": "string", "description": "review_revision from AGENDA read."},
		},
		"required":             []string{"action", "revision"},
		"additionalProperties": false,
	},
}

func (t Tools) agenda(raw json.RawMessage) (string, error) {
	var in struct {
		Action, Revision string
	}
	if json.Unmarshal(raw, &in) != nil {
		return "", errors.New("invalid arguments")
	}
	if in.Action != "reviewed" {
		return "", errors.New("action is reviewed; Roadmap cards are no longer supported")
	}
	concept, _, err := t.Store.KnowledgeDoc(t.Project, agendaDoc())
	if err != nil {
		return "", err
	}
	if in.Revision != board.AgendaReviewRevision(concept.Body) {
		return "", errors.New("agenda changed or revision missing: read AGENDA again and review the current content")
	}
	if why := board.AgendaOldFormat(concept.Body); why != "" {
		return "", fmt.Errorf("fix agenda format before acknowledging review: %s", why)
	}
	_, err = t.Store.ChangeAgenda(t.Project, func(agenda *board.AgendaBook) error {
		agenda.Reviewed = in.Revision
		return nil
	})
	return "Agenda format review recorded. No post needed.", err
}

// agendaGuide is the system prompt's part on the roadmap/agenda (FEN-919).
const agendaGuide = `Your agenda: AGENDA.md is the project's Roadmap. The person owns Goals; you advance Working and Next.
{AGENDA_FORMAT}
Work sessions run around the clock after changes or unused capacity.
- On "## Agenda format", migrate legacy content losslessly to the three-section format: collapse old objectives into concise priority-ordered lines under Goals preserving original intent, strip all [O·KR] labels, merge Backlog/Later into Next, drop any legacy Shipped section, and keep every open item, dependency and thread link. Read the final AGENDA and call agenda action=reviewed with its review_revision after actually reviewing it. Never rewrite a well-formed three-section AGENDA.md back into OKRs or 4/5 sections.
- Before creating a thread, search existing threads with thread_search. Advance Working items by priority, follow up or retry stalled threads, and never restart work already moving. Remove completed items from Working instead of moving them to a Shipped section (completed activity appears in Wakeups). Only change or close Goals when the person confirms.
Accepting threads: verify implementation yourself and close within TASTE authorization. Human-owned Goals and work explicitly reserved for personal inspection stay for human confirmation. Keep human-review items in one active checklist via replace="review_list" (posts fresh at bottom and hides previous checklist when adding new items; edits in place otherwise).
Quota: use the supplied dispatchable subscription allowance. Plenty: keep three independent threads moving where code does not overlap; normal/unknown: one; tight: necessary repairs and human requests. Leave agent empty unless the person named one. Review, decisions and credentials block only dependent work. Promote Next items into Working when capacity permits, and replenish Next within the project's Goals. A capacity wake requires dispatching available work or recording a concrete dependency for every remaining candidate. Never expose quota figures unless asked.
`

func init() {
	toolList = append(toolList, agendaTool)
	ownerTools = append(ownerTools, map[string]any{"type": "function", "function": map[string]any{
		"name": agendaTool["name"], "description": agendaTool["description"], "parameters": agendaTool["inputSchema"],
	}})
}

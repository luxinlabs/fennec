package owner

import (
	"context"
	"errors"
	"fennec/internal/telemetry"
	"fmt"
	"log"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"fennec/internal/board"
)

// Runner answers the projects' channels with owner agents. It runs in the
// cloud computer's thread service, next to the scheduler; each run is a
// goroutine calling the model through Magpie (FEN-314).
type Runner struct {
	AuthorizeTool func(string) error
	ToolNames     []string
	Store         Board
	// Magpie is the model client; nil means NewMagpie().
	Magpie *Magpie
	// boards caches each project's board description (FEN-314).
	boards *boardCache
	// Ingestions is the ingestion supervisor (FEN-334), for the owner
	// agent's ingestion tool; nil leaves the tool to read the stored feed.
	Ingestions IngestionControl
	// sent, in tests, gets each run's wake, prompt-ready and request-sent
	// times.
	sent func(project string, woke, prepared, sent time.Time)
	// Reuse sets when a turn goes on in the last one's conversation
	// (FEN-420, cost.go); the thread service reads it from the environment.
	Reuse ReuseConfig
	// Strategy turns FEN-420's token savings off, for the token benchmark;
	// the zero value has them all.
	Strategy Strategy
	// sessions keeps each project's last conversation and estimates.
	sessions *sessionStore
	// clock, in the token benchmark, is its simulated time; nil is
	// time.Now. It only times the reuse decision.
	clock func() time.Time
	// Agenda paces the work sessions (FEN-471, agenda.go).
	Agenda AgendaConfig
	// Usage reads the subscriptions' quota (usage.go): Start sets it from
	// the board (FEN-472); tests stand in their own; nil is "unknown".
	Usage func() *Usage
	// ModelUsage is the quota the model choice reads (FEN-485,
	// modelQuota): Start sets it to the board's reading at hand, never
	// waiting; nil is Usage.
	ModelUsage func() *Usage
	// DiscordReply sends replies back to Discord channels/DMs (FEN-554).
	DiscordReply DiscordReplyFunc
	// DiscordWebSend sends Discord messages as the logged-in web user (FEN-554).
	DiscordWebSend DiscordWebSendFunc
	// Outbound drafts and sends approved messages to outside people (FEN-715).
	Outbound *Outbound
	// agenda is the work-session and onboarding deadline state in memory.
	agenda *agendaState
	// FinishFlushAfter and FinishReuseLimit tune the pre-timeout flush and
	// reuse guard for parked finish tool calls (FEN-579); zero uses defaults,
	// negative FinishFlushAfter disables the background timer in tests.
	FinishFlushAfter time.Duration
	FinishReuseLimit time.Duration
}

// Strategy turns FEN-420's token savings off one by one, to measure them.
type Strategy struct {
	// NoReuse starts every turn in a fresh conversation.
	NoReuse bool
	// OldPrefix puts the day into the system prompt and the board first in
	// the first message, as before FEN-420.
	OldPrefix bool
	// FullBoard lists the board as before FEN-420: every thread with 160
	// characters of its latest message.
	FullBoard bool
	// LongSession goes on in one conversation whatever it costs (a
	// reference: a long-lived session compacted only when it is huge).
	LongSession bool
}

func (r Runner) now() time.Time {
	if r.clock != nil {
		return r.clock()
	}
	return time.Now()
}

// MaxRun ends an owner agent that is still going after this long.
var MaxRun = 30 * time.Minute

// mainPoll is how often the runner looks again without being woken: the
// watcher wakes it for posts by other processes (the board API), and its
// own writes wake it too.
const mainPoll = time.Second

// eventSettle is how long thread events wait for more before an owner agent
// starts on them alone, so bursts of thread events and monitor fires get one
// answer (FEN-312, FEN-1238). A person's message never waits.
var eventSettle = 10 * time.Second

// eventRescan is how often thread events are looked for without a change.
const eventRescan = 10 * time.Second

// retryFirst and retryMax pace the retries while Magpie is unavailable.
var (
	retryFirst = 30 * time.Second
	retryMax   = 5 * time.Minute
)

// runDone is how a run ended.
type runDone struct {
	traces      []telemetry.Trace
	project     string
	through     int
	unavailable error
}

type mainCheckState struct {
	channelKey      board.MainFileKey
	computersKey    board.MainFileKey
	boardStamp      string
	hasPendingEvent bool
	firstPendingAt  time.Time
	lastPendingAt   time.Time
}

// Run answers every project's channel until ctx ends: each project has its
// own owner agent (FEN-298), and the projects' agents run side by side. It
// refuses to start unless its model client is bound to Magpie.
func (r Runner) Run(ctx context.Context) (runErr error) {
	started := time.Now()
	lastCompletion := int64(0)
	defer func() {
		exitErr := runErr
		if exitErr == nil {
			exitErr = ctx.Err()
		}
		fields := telemetry.Fields{"step": "stopped", "in_flight": 0}
		if lastCompletion != 0 {
			fields["last_completion_ms"] = lastCompletion
		}
		telemetry.Lifecycle("owner_consumer", started, exitErr, fields)
	}()
	if r.Magpie == nil {
		r.Magpie = NewMagpie()
	}
	// FEN-650: the order set in Settings, read on every choice.
	if r.Magpie.order == nil && r.Store != nil {
		r.Magpie.order = r.Store.ModelOrder
	}
	if err := r.Magpie.Check(); err != nil {
		return fmt.Errorf("owner agent: %w", err)
	}
	if r.boards == nil {
		r.boards = &boardCache{}
	}
	if r.sessions == nil {
		r.sessions = newSessionStore()
	}
	defer r.sessions.stopAll()
	if r.agenda == nil {
		r.agenda = newAgendaState()
	}
	if moved, err := r.Store.MigrateMain(); err != nil {
		log.Printf("main channel: migrate: %v", err)
	} else if moved != "" {
		log.Printf("main channel: moved the board-wide channel to project %s", moved)
	}
	// An agent of an earlier service run is gone with it, unless another
	// process still holds this project's owner lock (FEN-1238).
	projects, _ := r.Store.MainProjects()
	for _, p := range projects {
		release, locked, lockErr := lockProjectOwner(r.Store.MainDir(p))
		if lockErr != nil {
			log.Printf("main channel %s: owner lock: %v", p, lockErr)
		} else if !locked {
			log.Printf("main channel %s: skipping startup recovery; another owner holds the lock", p)
			continue
		}
		if c, err := r.Store.Main(p); err == nil && c.InFlight != nil {
			if err := r.Store.ReleaseMain(p, *c.InFlight, c.Handled); err != nil {
				if release != nil {
					release()
				}
				return fmt.Errorf("recover main channel %s: %w", p, err)
			}
		}
		if err := r.Store.SetMainWorking(p, false); err != nil {
			log.Printf("main channel %s: %v", p, err)
		}
		if release != nil {
			release()
		}
		// Stores the messages of channels from before the daily records
		// (FEN-310), and whatever an earlier failure left out.
		if err := r.Store.ImportMainArchive(p); err != nil {
			log.Printf("main channel %s: message records: %v", p, err)
		}
		// FEN-338: replies from before Mark done followed stored reviews.
		if n, err := r.Store.LinkMainReviews(p); err != nil {
			log.Printf("main channel %s: linking review replies: %v", p, err)
		} else if n > 0 {
			log.Printf("main channel %s: linked %d review replies", p, n)
		}
		// FEN-412: list items dropped because their thread was done.
		if n, err := r.Store.AnchorMainItems(p); err != nil {
			log.Printf("main channel %s: anchoring review items: %v", p, err)
		} else if n > 0 {
			log.Printf("main channel %s: anchored items in %d review lists", p, n)
		}
	}
	// Warm what the first run needs: the connection to Magpie (and its
	// check that it is Magpie, with the models it lists), the quota the
	// model choice reads (FEN-485), and each project's board description.
	go func() {
		if err := r.Magpie.verify(ctx); err != nil {
			log.Printf("main channel: %v", err)
		}
		r.modelQuota()
		for _, p := range projects {
			r.boardContext(p)
		}
	}()
	watch := watchChannels(ctx, r.Store.MainProjectsDir())
	running := map[string]bool{}
	retryAt := map[string]time.Time{}
	retries := map[string]int{}
	exhausted := map[string]int{}
	lastMain := map[string]mainCheckState{}
	done := make(chan runDone)
	stamp, scanned := "", time.Time{}
	woke, first := time.Now(), ""
	lastHealth := time.Time{}
	deferred := map[string]string{}
	for ctx.Err() == nil {
		if time.Since(lastHealth) >= time.Minute {
			fields := telemetry.Fields{"step": "ready", "in_flight": len(running)}
			if lastCompletion != 0 {
				fields["last_completion_ms"] = lastCompletion
			}
			telemetry.Lifecycle("owner_consumer", started, nil, fields)
			lastHealth = time.Now()
		}
		signal := board.MainChanged()
		projects, err := r.Store.MainProjects()
		if err != nil {
			telemetry.Lifecycle("owner_consumer", started, err, telemetry.Fields{"step": "read", "in_flight": len(running)})
			log.Printf("main channel: %v", err)
		}
		// The project the watcher named goes first.
		sort.SliceStable(projects, func(i, j int) bool { return projects[i] == first && projects[j] != first })
		// FEN-619: archived projects pause owner wakes, reviews, and agenda work.
		active := make([]string, 0, len(projects))
		for _, p := range projects {
			if proj, err := r.Store.Project(p); err != nil || proj.Archived {
				continue
			}
			active = append(active, p)
		}
		now := time.Now()
		boardStamp := r.Store.ChangeStamp()
		for _, p := range active {
			mainDir := r.Store.MainDir(p)
			channelKey := board.StatMainFile(filepath.Join(mainDir, board.MainChannelFile))
			computersKey := board.StatMainFile(filepath.Join(mainDir, "computers.json"))
			if prev, ok := lastMain[p]; ok &&
				prev.channelKey == channelKey &&
				prev.computersKey == computersKey &&
				prev.boardStamp == boardStamp &&
				!running[p] &&
				(retryAt[p].IsZero() || now.Before(retryAt[p])) &&
				(!prev.hasPendingEvent || (now.Sub(prev.lastPendingAt) < eventSettle && (eventSettle <= 0 || now.Sub(prev.firstPendingAt) < 3*eventSettle))) {
				continue
			}
			c, err := r.Store.Main(p)
			if err != nil {
				telemetry.Lifecycle("owner_consumer", now, err, telemetry.Fields{"step": "read"})
				continue
			}
			pending := c.MainPending()
			state := mainCheckState{
				channelKey:   channelKey,
				computersKey: computersKey,
				boardStamp:   boardStamp,
			}
			reason := ""
			switch {
			case running[p]:
				reason = "busy"
			case now.Before(retryAt[p]):
				reason = "retry_wait"
			case !ready(pending, now):
				reason = "settling"
				if len(pending) > 0 {
					state.hasPendingEvent = true
					state.firstPendingAt = pending[0].At
					state.lastPendingAt = pending[len(pending)-1].At
				}
			}
			if reason != "" {
				for _, message := range pending {
					if message.Trace.MessageID != "" && deferred[message.Trace.MessageID] != reason {
						fields := message.Trace.Fields()
						fields["step"] = reason
						telemetry.Lifecycle("owner_wake_deferred", time.UnixMilli(message.Trace.SentAt), nil, fields)
						deferred[message.Trace.MessageID] = reason
					}
				}
				lastMain[p] = state
				continue
			}
			if through, ok := exhausted[p]; ok {
				if !hasNewPersonMessage(pending, through) {
					lastMain[p] = state
					continue
				}
				delete(exhausted, p)
				delete(retries, p)
			}
			running[p] = true
			delete(lastMain, p)
			for _, message := range pending {
				delete(deferred, message.Trace.MessageID)
			}
			go func(p string, c board.MainChannel, woke time.Time) {
				done <- r.start(ctx, p, c, woke)
			}(p, c, woke)
		}
		// Also every eventRescan: an asking run's event may be waiting for
		// its question without any board change to wake us.
		if boardStamp != stamp || boardStamp == "" || time.Since(scanned) >= eventRescan {
			stamp, scanned = boardStamp, time.Now()
			r.noteEvents()
		}
		// FEN-471: the work sessions and onboarding, on their own deadlines.
		r.tickAgenda(time.Now(), active)
		first = ""
		select {
		case <-ctx.Done():
		case d := <-done:
			lastCompletion = time.Now().UnixMilli()
			delete(running, d.project)
			delete(lastMain, d.project)
			if d.unavailable != nil {
				retries[d.project]++
				if errors.Is(d.unavailable, errNoModel) {
					// FEN-902: no usable model is the person's to fix, not
					// a failure to retry quietly: say so once, keep the
					// messages and look again until a sign-in arrives.
					r.noteNoModel(d.project, d.traces)
				}
				if retries[d.project] > 3 && !errors.Is(d.unavailable, errUnavailable) && !errors.Is(d.unavailable, errNoModel) {
					for _, trace := range d.traces {
						fields := trace.Fields()
						fields["attempts"] = retries[d.project]
						telemetry.Lifecycle("owner_retry_exhausted", time.UnixMilli(trace.SentAt), d.unavailable, fields)
					}
					exhausted[d.project] = d.through
					log.Printf("main channel %s: automatic retries exhausted: %v", d.project, d.unavailable)
					continue
				}
				wait := retryFirst
				for attempt := 1; attempt < retries[d.project] && wait < retryMax; attempt++ {
					wait = min(wait*2, retryMax)
				}
				retryAt[d.project] = time.Now().Add(wait)
				for _, trace := range d.traces {
					fields := trace.Fields()
					fields["attempts"] = retries[d.project]
					fields["retry_delay_ms"] = wait.Milliseconds()
					telemetry.Lifecycle("owner_retry_scheduled", time.UnixMilli(trace.SentAt), d.unavailable, fields)
				}
				log.Printf("main channel %s: %v; retrying in %s", d.project, d.unavailable, wait)
			} else {
				delete(retries, d.project)
				delete(retryAt, d.project)
			}
		case p, ok := <-watch:
			if !ok {
				watch = nil
			}
			first = p
		case <-signal:
		case <-time.After(mainPoll):
		}
		woke = time.Now()
	}
	for len(running) > 0 {
		delete(running, (<-done).project)
	}
	return nil
}

func (r Runner) start(ctx context.Context, project string, c board.MainChannel, woke time.Time) runDone {
	release, locked, lockErr := lockProjectOwner(r.Store.MainDir(project))
	if lockErr != nil {
		log.Printf("main channel %s: owner lock: %v", project, lockErr)
	} else if !locked {
		log.Printf("main channel %s: skipping wake; another owner session holds the project lock", project)
		return runDone{project: project}
	} else {
		defer release()
	}
	traces := &runTraces{runID: telemetry.NewTrace("").StartRun().RunID}
	ctx = context.WithValue(ctx, traceContextKey{}, traces)
	traces.add(c.MainPending())
	traces.record("owner_run_started", woke, nil)
	defer func() {
		if err := r.Store.SetMainWorking(project, false); err != nil {
			log.Printf("main channel %s: %v", project, err)
		}
	}()
	err := r.answer(ctx, project, c, woke)
	traces.record("owner_run_finished", woke, err)
	if err == nil || ctx.Err() != nil {
		if err != nil {
			log.Printf("main channel %s: owner agent: %v", project, err)
		}
		return runDone{project: project}
	}
	var noRelease *noReleaseError
	if errors.As(err, &noRelease) {
		log.Printf("main channel %s: owner agent stopped after acting (not re-queuing batch): %v", project, noRelease.err)
		return runDone{project: project}
	}
	through := c.Handled
	if pending := c.MainPending(); len(pending) > 0 {
		through = pending[len(pending)-1].ID
	}
	if current, readErr := r.Store.Main(project); readErr != nil {
		log.Printf("main channel %s: release pending messages: %v", project, readErr)
	} else if current.InFlight != nil {
		through = current.Handled
		if releaseErr := r.Store.ReleaseMain(project, *current.InFlight, current.Handled); releaseErr != nil {
			log.Printf("main channel %s: release pending messages: %v", project, releaseErr)
		}
	}
	return runDone{project: project, through: through, unavailable: err, traces: traces.snapshot()}
}

func (r Runner) noteNoModel(project string, traces []telemetry.Trace) {
	c, err := r.Store.Main(project)
	if err != nil {
		return
	}
	if !board.HasPersonMessage(c.MainPending()) || noModelNoticed(c) {
		return
	}
	started := time.Now()
	_, err = r.Store.PostMainReply(project, board.MainReply{Text: board.MainSignInText, Notice: board.MainSignInNotice, Notify: true})
	for _, trace := range traces {
		fields := trace.Fields()
		fields["step"] = "no_model"
		telemetry.Lifecycle("owner_notice", started, err, fields)
	}
	if err != nil {
		log.Printf("main channel %s: sign-in notice: %v", project, err)
	}
}

func noModelNoticed(channel board.MainChannel) bool {
	if channel.SignInNoticed != nil {
		return *channel.SignInNoticed
	}
	for i := len(channel.Messages) - 1; i >= 0; i-- {
		m := channel.Messages[i]
		if !m.Agent || m.Author != "owner" || m.System {
			continue
		}
		if m.Notice == board.MainSignInNotice {
			return true
		}
	}
	return false
}

func hasNewPersonMessage(messages []board.MainMessage, through int) bool {
	for _, message := range messages {
		if message.ID > through && board.HasPersonMessage([]board.MainMessage{message}) {
			return true
		}
	}
	return false
}

// noteEvents posts every project's finished threads to its channel.
func (r Runner) noteEvents() {
	projects, err := r.Store.Projects()
	if err != nil {
		return
	}
	for _, p := range projects {
		if p.Archived {
			continue
		}
		if n, err := r.Store.NoteMainEvents(p.ID); err != nil {
			log.Printf("main channel %s: thread events: %v", p.ID, err)
		} else if n > 0 {
			log.Printf("main channel %s: %d thread event(s)", p.ID, n)
		}
	}
}

// ready reports whether pending messages should start an owner agent now:
// at once for a person's message or an immediate wake (onboarding / form
// submission), else once the events have settled.
func ready(pending []board.MainMessage, now time.Time) bool {
	if len(pending) == 0 {
		return false
	}
	if board.HasPersonMessage(pending) || hasImmediateWake(pending) {
		return true
	}
	return now.Sub(pending[len(pending)-1].At) >= eventSettle || (eventSettle > 0 && now.Sub(pending[0].At) >= 3*eventSettle)
}

func hasImmediateWake(pending []board.MainMessage) bool {
	for _, m := range pending {
		if m.Quiet && m.Wake != nil && (m.Wake.Kind == "onboard" || m.Wake.Kind == "form-response") {
			return true
		}
	}
	return false
}

func onlyOnboard(messages []board.MainMessage) bool {
	n := 0
	for _, m := range messages {
		if m.Quiet && m.Wake != nil {
			if m.Wake.Kind != "onboard" {
				return false
			}
			n++
		}
	}
	return n > 0
}

func (r Runner) fail(project string, start int, last string, err error, traces ...telemetry.Trace) {
	if err != nil || strings.TrimSpace(last) == "" {
		return
	}
	c, e := r.Store.Main(project)
	if e != nil {
		return
	}
	for _, m := range c.Messages {
		if m.Agent && m.Notice == "" && m.ID >= start {
			return // it posted
		}
	}
	text := strings.TrimSpace(last)
	if len(text) > board.MainMaxBody {
		text = text[:board.MainMaxBody]
	}
	started := time.Now()
	_, persistErr := r.Store.PostMainReply(project, board.MainReply{Text: text, Traces: traces})
	for _, trace := range traces {
		trace.Record("owner_reply_persisted", started, persistErr)
	}
	if err := persistErr; err != nil {
		log.Printf("main channel %s: reply notice: %v", project, err)
	}
}

// recentMessages is how many earlier channel messages a fresh agent's
// prompt holds; the history files have the rest (FEN-310, FEN-959, FEN-1108).
const recentMessages = 8

// author is who the agent acts for when it files or follows up a thread:
// the person behind the newest message, else the last person who wrote in
// the channel, else the author of the thread an event is about.
func (r Runner) authorIn(project string, c board.MainChannel, taken []board.MainMessage) string {
	for i := len(taken) - 1; i >= 0; i-- {
		if m := taken[i]; !m.System && !m.Agent {
			return m.Author
		}
	}
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if m := c.Messages[i]; !m.System && !m.Agent {
			return m.Author
		}
	}
	for _, m := range taken {
		if m.Event != nil {
			if req, err := r.Store.Request(project, m.Event.Number); err == nil && req.Author != "" {
				return req.Author
			}
		}
	}
	return "you"
}

// firstPrompt hands a fresh agent its project's board, the recent channel
// and the new messages: the person's, and thread events.
func (r Runner) firstPrompt(project string, taken []board.MainMessage) string {
	c, _ := r.Store.Main(project)
	return r.firstPromptIn(project, c, taken)
}

// firstPromptIn is firstPrompt from the channel c as the runner read it.
//
// The parts that change least come first and the board, which changes with
// every thread, after them (FEN-420); r.Strategy.OldPrefix keeps the order
// from before.
func (r Runner) firstPromptIn(project string, c board.MainChannel, taken []board.MainMessage) string {
	var b strings.Builder
	boardText := r.boardContext(project)
	// FEN-449: the person's taste and the project's agenda (FEN-470) come first: they
	// change least.
	b.WriteString("# The person's taste (in all projects, then this project's; fixed knowledge notes; keep them up to date with the knowledge tool)\n\n")
	b.WriteString(r.knowledgeContext(project))
	b.WriteString("\n")
	if r.Strategy.OldPrefix {
		b.WriteString("# The project right now\n\n")
		b.WriteString(boardText)
		b.WriteString("\n")
	}
	b.WriteString("# Earlier in the project's channel (recent only; older messages are in the history files)\n\n")
	var earlier []board.MainMessage
	for _, m := range c.Messages {
		if m.ID < taken[0].ID && !m.Quiet && !m.Hidden {
			earlier = append(earlier, m)
		}
	}
	if len(earlier) > recentMessages {
		earlier = earlier[len(earlier)-recentMessages:]
	}
	if len(earlier) == 0 {
		b.WriteString("(nothing)\n")
	}
	loc := r.zone(project)
	for _, m := range earlier {
		writeMessage(&b, m, loc)
	}
	if !r.Strategy.OldPrefix {
		b.WriteString("\n# The project right now\n\n")
		b.WriteString(boardText)
	}
	r.writeTurn(&b, project, c, taken)
	var posted []board.MainMessage
	for _, message := range c.Messages {
		if message.ID >= taken[0].ID && message.Agent && !message.System && !message.Quiet && !message.Hidden && message.Notice == "" {
			posted = append(posted, message)
		}
	}
	if len(posted) > 0 {
		b.WriteString("\n\n# Replies already saved while handling these messages\n\nDo not repost these replies or repeat completed actions. Check the current board and continue only unfinished work. If nothing remains, end without posting.\n\n")
		for _, message := range posted[max(0, len(posted)-recentMessages):] {
			writeMessage(&b, message, loc)
		}
	}
	return b.String()
}

// writeTurn is the new messages and what to do with them, the end of a
// fresh conversation's first message and of a reused one's next.
func (r Runner) writeTurn(b *strings.Builder, project string, c board.MainChannel, taken []board.MainMessage) {
	r.writeTurnWith(b, project, c, taken, "", true)
}

func (r Runner) writeTurnWith(b *strings.Builder, project string, c board.MainChannel, taken []board.MainMessage, prevNeedsYou string, recordReview bool) {
	loc := r.zone(project)
	for _, message := range c.Messages {
		if message.Computer != nil && message.Computer.State == "active" {
			fmt.Fprintf(b, "\nActive login screen: entry.computer_message=%d, title=%q. Attach the request here only if it is the relevant service; never ask the person to find this message.\n", message.ID, oneLine(message.Body, 160))
		}
	}
	if needs, err := r.Store.NeedsYouContextIn(project, c, r.now()); err == nil && needs != "" {
		if prevNeedsYou == "" || hasNeedsYouWake(taken) || normalizeNeedsYou(needs) != prevNeedsYou {
			b.WriteString(needs)
		}
	}
	writeNew(b, taken, loc)
	writeFindings(b, taken, loc)
	r.writeReview(b, project, taken, recordReview)
	// FEN-471 (#654): a wake that may lead to dispatching work says how
	// much allowance is left, so the agent sets its pace by it. A work
	// session's own wake has it already.
	if !board.HasPersonMessage(taken) && !onlyReview(taken) {
		b.WriteString("\n" + r.dispatchQuota(project, r.now()).Line(r.now(), loc) + "\n")
	}
	switch {
	case board.HasPersonMessage(taken):
		b.WriteString("\nHandle them with post, or one form/thread ask when requesting human input. The form or ask is already your visible reply; do not add a separate acknowledgment.")
	case !hasEvent(taken) && onlyOnboard(taken):
		b.WriteString("\nThis is a new project onboarding. Follow the onboarding instructions above: post one short greeting message (post with notify=false) and one multi-select form (form tool), then call finish.")
	case !hasEvent(taken) && onlyReview(taken):
		b.WriteString("\nNo message from the person: this is a work session. Do what the system prompt says for it; propose only what the evidence supports, and end without posting if you reach no conclusion.")
	case !hasEvent(taken):
		b.WriteString("\nNo message from the person: you were started by your ingestions' findings above. Act on them as the system prompt says. Post only when the person needs to know or decide something now: monitor actions stay in the monitor's activity and the day's one summary.")
	case r.onlyTriggerThreads(project, taken):
		b.WriteString("\nNo message from the person: threads that triggers opened finished. Close them or follow up on them yourself as the system prompt says; post nothing unless the person must give something only they can.")
	default:
		b.WriteString("\nNo message from the person: you were started because these threads finished (and by any findings above). Verify and self-accept threads by default (mark done silently; they go into the daily summary). Only add user-named Priorities or explicitly human-review threads to the single active review checklist via post replace=\"review_list\" (posts fresh at bottom and hides the old one when adding new items; edits in place otherwise), and end without posting if nothing needs the person.")
	}
}

// nextPrompt goes on in a kept conversation (FEN-420): what changed on the
// board since it last saw it, anything posted in between, and the new
// messages. Its newest messages and the board's changes are all it needs:
// the rest is in the conversation already.
func (r Runner) nextPrompt(project string, o *ownerSession, c board.MainChannel, taken []board.MainMessage, boardNow string) string {
	var b strings.Builder
	loc := r.zone(project)
	fmt.Fprintf(&b, "# Next turn (%s)\n\nYou are continuing your conversation: what follows is new since your last turn.\n", stamp(r.now(), loc, "2006-01-02 15:04"))
	var between []board.MainMessage
	for _, m := range c.Messages {
		if m.ID > o.seen && m.ID < taken[0].ID && !m.Quiet && !m.Agent {
			between = append(between, m)
		}
	}
	if len(between) > 0 {
		b.WriteString("\n# Also posted in the channel since\n\n")
		for _, m := range between {
			writeMessage(&b, m, loc)
		}
	}
	if know := r.knowledgeDelta(project, o.knowledge); know != "" {
		b.WriteString("\n# The person's taste changed since your last turn; only changed notes follow, replacing their earlier versions. Other notes still apply.\n\n")
		b.WriteString(know)
	}
	b.WriteString("\n# Board changes since your last turn\n\n")
	b.WriteString(boardDelta(o.board, boardNow))
	r.writeTurnWith(&b, project, c, taken, o.needsYou, false)
	return b.String()
}

func hasNeedsYouWake(messages []board.MainMessage) bool {
	for _, m := range messages {
		if m.Wake != nil && m.Wake.Kind == "needs-you" {
			return true
		}
	}
	return false
}

// normalizeNeedsYou strips the ticking "Waiting: Xm; " duration from
// NeedsYouContextIn so unchanged needs-you items are not resent on every
// reused wake (FEN-604).
func normalizeNeedsYou(s string) string {
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "Waiting: ") {
			if _, rest, ok := strings.Cut(line, "; "); ok {
				lines[i] = rest
			}
		}
	}
	return strings.Join(lines, "\n")
}

// boardDelta is what changed between two board descriptions: thread lines
// new or changed, threads that left it, and the header when it changed.
func boardDelta(old, now string) string {
	if old == now {
		return "(no change)\n"
	}
	split := func(s string) (head []string, threads map[string]string, order []string) {
		threads = map[string]string{}
		for _, line := range strings.Split(s, "\n") {
			if ref, ok := boardRef(line); ok {
				threads[ref] = line
				order = append(order, ref)
			} else if strings.TrimSpace(line) != "" {
				head = append(head, line)
			}
		}
		return
	}
	oh, ot, _ := split(old)
	nh, nt, order := split(now)
	var b strings.Builder
	if strings.Join(oh, "\n") != strings.Join(nh, "\n") {
		b.WriteString(strings.Join(nh, "\n") + "\n")
	}
	for _, ref := range order {
		if ot[ref] != nt[ref] {
			b.WriteString(nt[ref] + "\n")
		}
	}
	var gone []string
	for ref := range ot {
		if _, ok := nt[ref]; !ok {
			gone = append(gone, ref)
		}
	}
	sort.Strings(gone)
	if len(gone) > 0 {
		fmt.Fprintf(&b, "No longer listed (done a while ago; thread_read has them): %s\n", strings.Join(gone, ", "))
	}
	if b.Len() == 0 {
		return "(no change)\n"
	}
	return b.String()
}

// boardRef is the KEY-N a board line lists.
func boardRef(line string) (string, bool) {
	rest, ok := strings.CutPrefix(line, "- ")
	if !ok {
		return "", false
	}
	ref, _, ok := strings.Cut(rest, " ")
	return ref, ok && strings.Contains(ref, "-")
}

// writeNew lists new messages: the person's first, then thread events with
// what their agents said.
func writeNew(b *strings.Builder, messages []board.MainMessage, loc *time.Location) {
	var person, events []board.MainMessage
	for _, m := range messages {
		if m.Quiet && m.Event == nil {
			continue // writeFindings
		}
		if m.System {
			events = append(events, m)
		} else {
			person = append(person, m)
		}
	}
	if len(person) > 0 {
		b.WriteString("\n# New messages from the person\n\n")
		for _, m := range person {
			writeMessage(b, m, loc)
		}
	}
	if len(events) > 0 {
		b.WriteString("\n# Threads that just finished a run\n\n")
		for _, m := range events {
			writeEvent(b, m, loc)
		}
	}
}

func writeEvent(b *strings.Builder, m board.MainMessage, loc *time.Location) {
	e := m.Event
	if e == nil {
		writeMessage(b, m, loc)
		return
	}
	// FEN-340: plain fields, not a "KEY-N → status" heading the agent
	// would copy to the top of its post.
	fmt.Fprintf(b, "## Thread %s\n", e.Ref)
	fmt.Fprintf(b, "Title: %s\n", e.Title)
	fmt.Fprintf(b, "Now: %s (noticed %s)\n", board.EventStatusWord(e.Status), stamp(m.At, loc, "2006-01-02 15:04"))
	if e.Status == board.Resolved {
		at := time.Time{}
		if e.DoneAt != nil {
			at = *e.DoneAt
		}
		fmt.Fprintln(b, completionText(at, loc))
	}
	if e.Agent != "" {
		fmt.Fprintf(b, "Agent: %s\n", e.Agent)
	}
	if e.Failure != "" {
		fmt.Fprintf(b, "Failure: %s\n", e.Failure)
	}
	if e.Reason != "" {
		fmt.Fprintf(b, "Closed by its agent, reason: %s\n", e.Reason)
	}
	switch e.State {
	case "asking":
		b.WriteString("The agent is waiting in its session on a question for the person.\n")
		writeQuestion(b, e.Question)
	case "stalled":
		b.WriteString("The agent stopped without reporting back (stalled); its session is kept.\n")
	}
	b.WriteString(board.RecoveryLines(e.Recovery, loc))
	if e.Summary != "" {
		fmt.Fprintf(b, "The agent's last message:\n%s\n", e.Summary)
		if refs := board.PreviewsJSON(e.Previews); refs != "" {
			fmt.Fprintf(b, "Its previews (pass as is to post or thread ask): %s\n", refs)
		}
	} else {
		b.WriteString("The agent left no message.\n")
	}
	b.WriteString("\n")
}

// writeQuestion spells out an AskUserQuestion or permission prompt, so the
// owner agent can put it to the person and answer it with thread answer.
func writeQuestion(b *strings.Builder, q *board.Question) {
	if q == nil {
		b.WriteString("Its exact question could not be read; use its last message and the thread title.\n")
		return
	}
	if q.Kind == "permission" {
		fmt.Fprintf(b, "It asks permission to run: %s\n(answer: allow true or false; when denying, text says what to do instead)\n", board.PermissionCommand(*q))
		return
	}
	if len(q.Items) == 0 {
		fmt.Fprintf(b, "Its question: %s\n", q.Text)
	}
	for i, item := range q.Items {
		fmt.Fprintf(b, "Question %d", i+1)
		if item.Header != "" {
			fmt.Fprintf(b, " [%s]", item.Header)
		}
		if item.MultiSelect {
			b.WriteString(" (several may be picked)")
		}
		fmt.Fprintf(b, ": %s\n", item.Question)
		for _, o := range item.Options {
			fmt.Fprintf(b, "  - %s", o.Label)
			if o.Description != "" {
				fmt.Fprintf(b, ": %s", o.Description)
			}
			b.WriteString("\n")
		}
	}
	if q.Answerable() {
		b.WriteString("(answerable with thread action=answer: one entry of answers per question, an option label or the person's own words)\n")
	}
}

// hasEvent reports whether messages hold a thread event (not only quiet
// ingestion findings).
func hasEvent(messages []board.MainMessage) bool {
	for _, m := range messages {
		if m.System && (!m.Quiet || m.Event != nil) {
			return true
		}
	}
	return false
}

func (r Runner) followPrompt(project string, more []board.MainMessage, interrupted bool) string {
	loc := r.zone(project)
	text := followPrompt(more, interrupted, loc)
	if board.HasPersonMessage(more) || hasNeedsYouWake(more) {
		if needs, err := r.Store.NeedsYouContext(project, r.now()); err == nil {
			text += needs
		}
	}
	var b strings.Builder
	writeFindings(&b, more, loc)
	r.writeReview(&b, project, more, true)
	return text + b.String()
}

func followPrompt(more []board.MainMessage, interrupted bool, loc *time.Location) string {
	var b strings.Builder
	switch {
	case board.HasPersonMessage(more) && interrupted:
		b.WriteString("# The person posted more while you were working\n\nYou were interrupted. First, call post to tell the person you saw this and what you will do now. Then carry on, taking it into account. Any thread events below still need their own mention, as the system prompt says.\n")
	case board.HasPersonMessage(more):
		b.WriteString("# The person posted more\n\nAnswer with post, or one form/thread ask when requesting human input; do not separately acknowledge that request.\n")
	case hasEvent(more):
		b.WriteString("# More threads finished while you were working\n\nTell the person about them with one post, or end without one if there is nothing worth telling.\n")
	default:
		b.WriteString("# More ingestion findings came in while you were working\n\nAct on them as the system prompt says.\n")
	}
	writeNew(&b, more, loc)
	return b.String()
}

func writeMessage(b *strings.Builder, m board.MainMessage, loc *time.Location) {
	// The person's messages carry their id, so a thread can name the ones
	// it comes from (request_messages, FEN-330).
	who := fmt.Sprintf("%s #%d", m.Author, m.ID)
	if m.System {
		who = "system (thread event)"
	} else if m.Agent {
		// FEN-366: with its id too, so a quote of it ("message #N") can be placed.
		who = fmt.Sprintf("you (owner agent) #%d", m.ID)
	}
	board.FormatMainMessage(b, m, who, loc)
}

// boardContext lists the project and its threads that are not done (and
// the last few done ones), so the agent can refer to them. Other projects
// belong to their own owner agents (FEN-298), so they are only named.
func (r Runner) boardContext(project string) string {
	describe := r.describeBoard
	stamp := r.Store.ProjectStamp(project)
	if r.Strategy.FullBoard {
		describe, stamp = r.describeFullBoard, stamp+"\x00full"
	}
	if r.boards == nil {
		return describe(project)
	}
	return r.boards.get(stamp, project, describe)
}

// boardCache keeps each project's board description until its stamp moves.
type boardCache struct {
	mu   sync.Mutex
	byID map[string][2]string // project: stamp, description
}

func (c *boardCache) get(stamp, project string, describe func(string) string) string {
	c.mu.Lock()
	if e, ok := c.byID[project]; ok && e[0] == stamp {
		c.mu.Unlock()
		return e[1]
	}
	c.mu.Unlock()
	text := describe(project)
	c.mu.Lock()
	if c.byID == nil {
		c.byID = map[string][2]string{}
	}
	c.byID[project] = [2]string{stamp, text}
	c.mu.Unlock()
	return text
}

// The board's thread lines (FEN-420): a done thread is its ref, status and
// title; an open one adds the start of its latest message, Markdown taken
// out. The full text is one thread_read away.
const (
	boardTitle  = 80
	boardLatest = 90
)

// describeBoard is boardContext read from the board.
func (r Runner) describeBoard(project string) string {
	return r.describeBoardWith(project, false)
}

// describeFullBoard is the board as it was described before FEN-420.
func (r Runner) describeFullBoard(project string) string {
	return r.describeBoardWith(project, true)
}

func (r Runner) describeBoardWith(project string, full bool) string {
	projects, err := r.Store.Projects()
	if err != nil {
		return "(the board could not be read)\n"
	}
	var b strings.Builder
	var others []string
	for _, p := range projects {
		if p.ID != project {
			if !p.Archived {
				others = append(others, fmt.Sprintf("%s (%s)", p.Name, p.Key))
			}
			continue
		}
		fmt.Fprintf(&b, "## Project %s (id %s, key %s)", p.Name, p.ID, p.Key)
		if p.Repository != "" {
			fmt.Fprintf(&b, ", repository %s", p.Repository)
		}
		b.WriteString("\n")
		if p.Description != "" {
			fmt.Fprintf(&b, "%s\n", oneLine(p.Description, 200))
		}
		list, err := r.Store.Requests(p.ID)
		if err != nil {
			continue
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Updated.After(list[j].Updated) })
		open, done := 0, 0
		for _, s := range list {
			if s.Status == board.Resolved {
				if done >= 5 {
					continue
				}
				done++
			} else {
				if open >= 40 {
					continue
				}
				open++
			}
			if full {
				fmt.Fprintf(&b, "- %s-%d [%s] %s", p.Key, s.Number, s.Status, oneLine(s.Title, 100))
				if s.Status == board.Resolved {
					fmt.Fprintf(&b, " · %s", completionText(s.CompletionTime(), p.Location()))
				}
				if s.Trigger != "" {
					fmt.Fprintf(&b, " (opened by the trigger %s)", s.Trigger)
				}
				if s.Latest != nil && s.Latest.Body != "" {
					fmt.Fprintf(&b, " — latest: %s", oneLine(s.Latest.Body, 160))
				}
				b.WriteString("\n")
				continue
			}
			fmt.Fprintf(&b, "- %s-%d [%s] %s", p.Key, s.Number, s.Status, oneLine(s.Title, boardTitle))
			if s.Status == board.Resolved {
				fmt.Fprintf(&b, " · %s", completionText(s.CompletionTime(), p.Location()))
			}
			if s.Status != board.Resolved && s.Latest != nil {
				if latest := oneLine(plainText(s.Latest.Body), boardLatest); latest != "" && latest != oneLine(s.Title, boardTitle) {
					fmt.Fprintf(&b, " · %s", latest)
				}
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if len(others) > 0 {
		fmt.Fprintf(&b, "Other projects, each with its own owner agent and channel: %s.\n", strings.Join(others, ", "))
	}
	return b.String()
}

// markdownNoise is Markdown that says nothing in a one-line summary.
var markdownNoise = strings.NewReplacer("**", "", "__", "", "`", "", "> ", "", "### ", "", "## ", "", "# ", "", "- [ ] ", "", "- [x] ", "")

// plainText is s without its Markdown marks, link targets and headings.
func plainText(s string) string {
	s = markdownLink.ReplaceAllString(s, "$1")
	s = markdownNoise.Replace(s)
	return strings.TrimLeft(strings.TrimSpace(s), "-*# ")
}

var markdownLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (r Runner) systemPrompt(project string) string {
	name, key := project, ""
	if p, err := r.Store.Project(project); err == nil {
		name, key = p.Name, p.Key
	}
	dir := r.Store.MainWorkDir(project)
	if r.Strategy.OldPrefix {
		// Before FEN-420 the example named today, so the prompt changed
		// every day.
		example := board.MainHistoryFile(r.now().UTC().Format("2006-01-02"))
		return withReviewGuide(strings.Replace(fmt.Sprintf(systemPrompt, name, key, recentMessages, dir), "(e.g. 2026-11-30)", "(e.g. "+example+")", 1))
	}
	return withReviewGuide(fmt.Sprintf(systemPrompt, name, key, recentMessages, dir) + zoneGuide(r.zone(project), r.now()))
}

// systemPromptOn is the system prompt of a conversation on model: it says
// which model the agent is (FEN-485), so it can tell the person.
func (r Runner) systemPromptOn(project, model string) string {
	return r.systemPrompt(project) + modelLine(r.Magpie.nameOf(model), model)
}

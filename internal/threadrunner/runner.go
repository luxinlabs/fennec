// Package threadrunner is shared by the cloud computer's thread service and
// the Mac. It watches the sessions requests run in (herdr-core terminals).
// It does not hand out work: a request's run is given out in the write that
// files it and started by the process that made that write (board.Launcher,
// StartRun; FEN-332).
package threadrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/board"
	"fennec/internal/chatlog"
	"fennec/internal/setup"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"time"
)

// Session is a herdr-core terminal: its fennec.session label, state, OSC
// title, and the agent's own status word with when that word last changed.
type Session struct {
	ID, State, Title, Status string
	Project                  string
	Request                  int
	App                      string // herdr-core's status app, e.g. "claude-code"
	Address                  string // herdr-core terminal address, for ending it
	// Kind and Msg detail a blocked agent's status: "question" or
	// "permission", and herdr-core's one-line summary of it (THI-176).
	Kind, Msg string
	// Cwd is the terminal's working directory (finds Claude Code's transcript).
	Cwd      string
	StatusAt time.Time
	// Background: the agent finished its turn and only reports working because
	// background shells it started are still open (see BackgroundOnly).
	Background bool
}

// Busy reports whether the agent is in the middle of a turn. An agent whose
// turn ended but whose background shells are still open is not busy: those
// shells can outlive the turn forever (a wait loop whose pgrep matches its own
// command line never exits), and treating that as work kept done requests'
// sessions alive (THI-107).
func (s Session) Busy() bool {
	return s.Status == "working" && !s.Background
}

// backgroundOnly is Claude Code's status line once its turn is over while
// background shells are still open: "1 shell still running".
var backgroundOnly = regexp.MustCompile(`^\d+ shells? still running$`)

// BackgroundOnly reports whether a herdr-core status record says the agent is
// idle apart from background shells.
func BackgroundOnly(raw json.RawMessage) bool {
	var status struct {
		State string `json:"state"`
		Msg   string `json:"msg"`
	}
	_ = json.Unmarshal(raw, &status)
	return status.State == "working" && backgroundOnly.MatchString(strings.TrimSpace(status.Msg))
}

// BackgroundRecords reports whether any of a terminal's other OSC 7501 records
// (herdr-core's "records", one per thing the program reports on) is working.
// Claude Code reports each background shell or monitor as its own record, and
// it can leave the root status at done while one is still running (THI-173:
// THI-145 and THI-160 were stalled two minutes into a real background wait).
func BackgroundRecords(raw json.RawMessage) bool {
	var records map[string]struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(raw, &records)
	for _, r := range records {
		if r.State == "working" {
			return true
		}
	}
	return false
}

// NewSession builds a Session from one herdr-core terminal listing entry. An
// agent whose turn ended but whose background record is still working counts
// as working in the background, exactly like Claude Code's "1 shell still
// running" root status: it does not stall, and a stalled run goes back to
// running, but reclaim does not wait for it (Busy is false).
func NewSession(id, address, state, title string, status, records json.RawMessage, statusMS int64) Session {
	s := Session{ID: id, Address: address, State: state, Title: title, Status: AgentStatus(status), App: AgentApp(status), StatusAt: StatusTime(statusMS), Background: BackgroundOnly(status)}
	s.Kind, s.Msg = statusDetail(status)
	if stopped(s.Status) && BackgroundRecords(records) {
		s.Status, s.Background = "working", true
	}
	return s
}

// AgentApp extracts which agent reported a herdr-core status record.
func AgentApp(raw json.RawMessage) string {
	var status struct {
		App string `json:"app"`
	}
	_ = json.Unmarshal(raw, &status)
	return status.App
}

// AgentStatus extracts the agent's status word from a herdr-core status record.
func AgentStatus(raw json.RawMessage) string {
	var status struct {
		State string `json:"state"`
	}
	_ = json.Unmarshal(raw, &status)
	return status.State
}

// StatusTime converts herdr-core's status_ms; zero when the agent never said.
func StatusTime(ms int64) time.Time {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// StallAfter is how long a running request's agent may sit idle without
// replying before the request stops showing as running. Agents end a turn
// while waiting on a background job and resume when it reports back, so this
// leaves room for that; a resumed agent puts the request back to running.
var StallAfter = 15 * time.Minute

// QuietStallAfter replaces StallAfter for agents whose "done" means nothing
// (a done root with a working background record is not done: see NewSession)
// can wake them. Claude Code reports working ("1 shell still running", "1
// monitor still running") while anything it started in the background is
// open, so a Claude Code agent that is done for this long ended its turn
// without `thread reply` and is not coming back on its own (THI-141: THI-125's
// agent said it was waiting on an SSH check it never started).
var QuietStallAfter = 2 * time.Minute

// quietWhenDone lists agents whose done status rules out background work.
var quietWhenDone = map[string]bool{"claude-code": true}

func stallAfter(app string) time.Duration {
	if quietWhenDone[app] {
		return QuietStallAfter
	}
	return StallAfter
}

// stopped reports an agent that is not working and not asking for anything:
// its turn ended.
func stopped(status string) bool { return status == "done" || status == "idle" }

// asking reports an agent waiting for an answer in its session: Claude Code's
// AskUserQuestion or a permission prompt (herdr-core status "blocked").
func asking(status string) bool { return status == "blocked" }

// screenIdle reports whether a statusless Cursor session's screen shows it is
// idle with nothing pending.
func (s Runner) screenIdle(ctx context.Context, r board.Request, session Session) bool {
	runAgent := r.Agent
	if len(r.Runs) > 0 && r.Runs[len(r.Runs)-1].Agent != "" {
		runAgent = r.Runs[len(r.Runs)-1].Agent
	}
	if runAgent != "cursor" || session.Address == "" {
		return false
	}
	querier, ok := s.Executor.(Querier)
	if !ok {
		return false
	}
	screen := readScreen(ctx, querier.Query, session.Address)
	return screen.readable && !screen.busy && !screen.pending()
}

const (
	watchdogWindow    = 5 * time.Minute
	watchdogHold      = 3 * time.Second
	watchdogMaxEnters = 3
	watchdogReason    = "prompt pasted but not submitted"
)

type placeholderWatch struct {
	Seen    time.Time `json:"seen"`
	Presses int       `json:"presses"`
}

func hasDeliveryMarker(store board.Store, session string) bool {
	if session == "" {
		return false
	}
	data, err := os.ReadFile(deliveryMarker(store, session))
	return err == nil && string(data) == "done"
}

func (s Runner) watchPlaceholder(ctx context.Context, project string, r board.Request, session Session, now time.Time) bool {
	if session.Address == "" || len(r.Runs) == 0 || now.Sub(r.Runs[len(r.Runs)-1].Started) > watchdogWindow || !hasDeliveryMarker(s.Store, r.Session) {
		return false
	}
	querier, ok := s.Executor.(Querier)
	if !ok {
		return false
	}
	path := strings.TrimSuffix(deliveryMarker(s.Store, r.Session), ".json") + "-watchdog.json"
	screen := readScreen(ctx, querier.Query, session.Address)
	if !screen.readable {
		return false
	}
	if screen.busy || !screen.placeholder {
		_ = os.Remove(path)
		return false
	}
	var st placeholderWatch
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	if st.Seen.IsZero() {
		st.Seen = now
		if raw, err := json.Marshal(st); err == nil {
			_ = os.WriteFile(path, raw, 0600)
		}
		return false
	}
	if now.Sub(st.Seen) < watchdogHold {
		return false
	}
	if st.Presses < watchdogMaxEnters {
		st.Presses++
		st.Seen = now
		log.Printf("thread execution: %s/%d session=%s watchdog enter %d/%d", project, r.Number, r.Session, st.Presses, watchdogMaxEnters)
		if _, err := querier.Query(ctx, "terminal.keys", map[string]any{"terminal": session.Address, "keys": []string{"enter"}}); err != nil {
			s.report(err)
			return false
		}
		if raw, err := json.Marshal(st); err == nil {
			_ = os.WriteFile(path, raw, 0600)
		}
		return false
	}
	_, err := s.Store.StallWithReason(project, r.Number, r.Session, watchdogReason)
	s.report(err)
	if err == nil || errors.Is(err, board.ErrConflict) {
		_ = os.Remove(path)
		return true
	}
	return false
}

type Executor interface {
	List(context.Context) ([]Session, error)
	Start(context.Context, board.Project, board.Request, board.Prompt) error
}
type Runner struct {
	Store    board.Store
	Executor Executor
	Command  string
	OnError  func(error)
	Now      func() time.Time // nil means time.Now; tests move the clock
	// Typed, when set, copies what the person types straight into a
	// request's session into its thread (FEN-279).
	Typed *TypedMirror
	// Waits reads what an agent that ended its turn still has under way
	// (chatlog.Reader.Pending): the same reading the board patrol uses, for
	// every agent (FEN-937).
	Waits interface {
		Pending(address, session string, started time.Time) (chatlog.Pending, error)
	}
}

func (s Runner) report(err error) {
	if err != nil && !errors.Is(err, board.ErrConflict) && s.OnError != nil {
		s.OnError(err)
	}
}

func (s Runner) Run(ctx context.Context) {
	// Tags are gone (FEN-326): drop the keys older builds left on the board,
	// in the background, since each file is a journal write of its own.
	go func() {
		if n, err := s.Store.DropTags(); err != nil {
			s.report(fmt.Errorf("dropping old tags: %w", err))
		} else if n > 0 {
			log.Printf("thread execution: dropped old tags from %d board files", n)
		}
	}()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var stamp string
	var stepped time.Time
	quiet := false
	for {
		if ctx.Err() != nil {
			return
		}
		// FEN-468: on a Mac with nothing running here, a step reads the
		// running requests and lists this Mac's terminals every 2 s to find nothing
		// changed. Skip it until the board changes (WaitChange below wakes
		// at once) or QuietStep has passed.
		current := s.Store.ChangeStamp()
		// Most board changes are the cloud's own work (replies, titles, run
		// states): while quiet, a change only needs a step if it routed a
		// request here. The running list is cached, so that check costs no listing.
		if quiet && current != "" && current != stamp && time.Since(stepped) < QuietStep && !s.routedHere() {
			stamp = current
			s.Store.WaitChange(ctx, stamp, max(time.Second, QuietStep-time.Since(stepped)))
			continue
		}
		if !quiet || current == "" || current != stamp || time.Since(stepped) >= QuietStep {
			var err error
			quiet, err = s.step(ctx)
			quiet = quiet && err == nil && s.Store.Role == "local"
			s.report(err)
			stamp, stepped = current, time.Now()
		}
		if quiet {
			s.Store.WaitChange(ctx, stamp, max(time.Second, QuietStep-time.Since(stepped)))
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// routedHere reports whether the board has a request running, starting or
// stalled on this computer (or can't tell).
func (s Runner) routedHere() bool {
	running, err := s.Store.Running()
	if err != nil {
		return true
	}
	for _, q := range running {
		for _, r := range q.Active {
			if r.RunLocation == s.Store.Role {
				return true
			}
		}
		for _, r := range q.Stalled {
			if r.RunLocation == s.Store.Role {
				return true
			}
		}
	}
	return false
}

// QuietStep is how often a quiet Mac's scheduler steps without a board
// change, as a safety net.
var QuietStep = time.Minute

func (s Runner) Step(ctx context.Context) error {
	_, err := s.step(ctx)
	return err
}

// step is Step reporting whether it found nothing for this computer to look
// after: no request running or stalled here and no live session terminal
// here. Until the board changes, another step would then do nothing.
func (s Runner) step(ctx context.Context) (quiet bool, err error) {
	if err := s.Store.Recover(); err != nil {
		return false, err
	}
	running, err := s.Store.Running()
	if err != nil {
		return false, err
	}
	var states map[string]string
	// A failed listing is never treated as an empty authoritative snapshot.
	listed, err := s.Executor.List(ctx)
	if err != nil {
		return false, err
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	// Messages typed straight into a session join its thread (and may put
	// the request back to running) before this pass looks at the running requests.
	if s.mirrorTyped(listed, now) {
		if running, err = s.Store.Running(); err != nil {
			return false, err
		}
	}
	states, titles, agents := map[string]string{}, map[string]string{}, map[string]string{}
	since := map[string]time.Time{}
	apps := map[string]string{}
	sessions := map[string]Session{}
	for _, v := range listed {
		// The listing includes finished terminals. A reused thread session can
		// have an earlier finished terminal beside its live one; live wins.
		if states[v.ID] == "live" && v.State != "live" {
			continue
		}
		states[v.ID] = v.State
		titles[v.ID] = v.Title
		agents[v.ID] = v.Status
		since[v.ID] = v.StatusAt
		apps[v.ID] = v.App
		sessions[v.ID] = v
	}
	// A live session terminal here keeps this computer busy only if the
	// scheduler could act on it: typed into (mirrorTyped, when this
	// scheduler mirrors typing) or ended (reclaim: runs on this computer).
	// The Mac's views of cloud sessions are neither.
	local := false
	if s.Typed != nil {
		for _, v := range listed {
			if v.State == "live" && v.ID != "" {
				local = true
			}
		}
	}
	if s.reclaim(ctx, listed) {
		local = true
	}
	control := s.Store.LocalControl()
	for _, q := range running {
		// A stalled run's agent that starts working again (its background job
		// reported back) is running again.
		// An asking run whose agent is no longer asking either got its answer
		// (working again) or the question was dismissed (stopped).
		for _, r := range q.Stalled {
			if r.RunLocation != s.Store.Role {
				continue
			}
			local = true
			// An asking run whose terminal ended (or is gone from a listing
			// that includes finished terminals) has no question left (THI-176).
			if state := states[r.ExecutionSession()]; state != "live" {
				if r.Asking() {
					_, err := s.Store.Reconcile(q.Project, r.Number, r.Session, "finished")
					s.report(err)
				}
				continue
			}
			switch agent := agents[r.ExecutionSession()]; {
			case agent == "working":
				_, err := s.Store.ConfirmStarted(q.Project, r.Number, r.Session)
				s.report(err)
			case r.Asking() && stopped(agent):
				_, err := s.Store.Stall(q.Project, r.Number, r.Session)
				s.report(err)
			case r.Asking() && asking(agent):
				s.askingStep(ctx, q.Project, r, sessions[r.ExecutionSession()])
			case !r.Asking() && stopped(agent) && s.Waits != nil:
				pending, err := s.Waits.Pending(sessions[r.ExecutionSession()].Address, r.ExecutionSession(), r.Runs[len(r.Runs)-1].Started)
				s.report(err)
				if until, _ := pending.Until(); err == nil && now.Before(until) {
					_, err = s.Store.ConfirmStarted(q.Project, r.Number, r.Session)
					s.report(err)
				}
			}
		}
		for _, r := range q.Active {
			if r.RunLocation != s.Store.Role {
				// A run routed to the Mac that the Mac never started (it
				// is offline) fails instead of waiting for it.
				if s.Store.Role == "cloud" && r.Starting() && now.Sub(r.Runs[len(r.Runs)-1].Started) >= StartWithin {
					_, err := s.Store.Reconcile(q.Project, r.Number, r.Session, "not_started")
					s.report(err)
				}
				continue
			}
			local = true
			state := states[r.ExecutionSession()]
			if state == "live" {
				// The thread takes the name the agent gives its session.
				if title := board.SessionTitle(titles[r.ExecutionSession()], r.ExecutionSession(), fmt.Sprintf("%s-%d", q.Key, r.Number)); title != "" && title != r.Title {
					s.report(s.Store.Retitle(q.Project, r.Number, r.ExecutionSession(), title))
				}
			}
			// An unconfirmed delivery that the agent is now working on (its
			// Enter went through late, or someone submitted it by hand) is running.
			if r.Status == board.Unknown && state == "live" && agents[r.ExecutionSession()] == "working" && len(r.Runs) > 0 && r.Runs[len(r.Runs)-1].State == "input_unknown" {
				_, err := s.Store.ConfirmStarted(q.Project, r.Number, r.Session)
				s.report(err)
				continue
			}
			// A running request whose agent is asking a question in its
			// session needs the person now, not when the run ends (THI-163).
			if r.Status == board.Working && state == "live" && len(r.Runs) > 0 && r.Runs[len(r.Runs)-1].State == "running" && asking(agents[r.ExecutionSession()]) {
				asked, err := s.Store.Ask(q.Project, r.Number, r.Session)
				s.report(err)
				if err == nil {
					s.askingStep(ctx, q.Project, asked, sessions[r.ExecutionSession()])
				}
				continue
			}
			// The person replied while the agent works: type it into the
			// session now instead of holding it until the run ends (FEN-169).
			if r.Status == board.Working && state == "live" && len(r.Runs) > 0 && r.Runs[len(r.Runs)-1].State == "running" && r.HasPendingFollowUp() {
				p, e := s.Store.Project(q.Project)
				if e != nil {
					return false, e
				}
				s.report(s.steer(ctx, p, r, sessions[r.ExecutionSession()].Address))
				continue
			}
			// A running request whose agent ended its turn without `thread
			// reply` is not running: nothing will move it on by itself. The
			// idle time counts from the later of delivery and the agent's last
			// status change, so a prompt that never started a turn stalls too.
			agent := agents[r.ExecutionSession()]
			idleSince := since[r.ExecutionSession()]
			if r.Status == board.Working && state == "live" && len(r.Runs) > 0 && r.Runs[len(r.Runs)-1].State == "running" && agent == "" {
				if s.watchPlaceholder(ctx, q.Project, r, sessions[r.ExecutionSession()], now) {
					continue
				}
				if s.screenIdle(ctx, r, sessions[r.ExecutionSession()]) {
					agent = "idle"
					if r.Updated.After(idleSince) {
						idleSince = r.Updated
					}
				}
			}
			if r.Status == board.Working && state == "live" && len(r.Runs) > 0 && r.Runs[len(r.Runs)-1].State == "running" && stopped(agent) {
				idle := r.Runs[len(r.Runs)-1].Started
				if idleSince.After(idle) {
					idle = idleSince
				}
				if now.Sub(idle) >= stallAfter(apps[r.ExecutionSession()]) {
					reason := board.StalledFailure
					report := ""
					// One reading for every agent (FEN-937): what its log shows
					// still under way, and until when that keeps it waiting.
					if s.Waits != nil {
						pending, err := s.Waits.Pending(sessions[r.ExecutionSession()].Address, r.ExecutionSession(), r.Runs[len(r.Runs)-1].Started)
						until, why := pending.Until()
						if err != nil {
							s.report(fmt.Errorf("inspect pending work for %s: %w", r.Session, err))
							if now.Sub(idle) < 2*stallAfter(apps[r.ExecutionSession()]) {
								continue
							}
							reason = "The agent ended its turn without reporting; its pending work could not be verified from the session log"
						}
						if now.Before(until) {
							continue
						}
						if err == nil {
							report = pending.Wait.Report
						}
						if why != "" {
							reason = why
						} else if err == nil && pending.Checked {
							reason = "The agent ended its turn without reporting; no pending background task or scheduled wakeup was found"
						}
					}
					_, err := s.Store.StallWithReport(q.Project, r.Number, r.Session, reason, report)
					s.report(err)
				}
				continue
			}
			// A running request whose agent is at work in its live session
			// is active, though nothing reaches its thread until the agent
			// writes. Cursor never reports a status, which Herdr counts as
			// working until it exits. Updated follows, throttled.
			if r.Status == board.Working && state == "live" && len(r.Runs) > 0 && r.Runs[len(r.Runs)-1].State == "running" &&
				(sessions[r.ExecutionSession()].Busy() || agent == "") && now.Sub(r.Updated) >= board.ActivityEvery {
				_, err := s.Store.Touch(q.Project, r.Number, r.Session)
				s.report(err)
			}
			if r.Starting() {
				s.report(s.pickUp(ctx, q.Project, r, state, control))
				continue
			}
			// A running request whose session ended, or that no longer exists at
			// all, is not running: its agent can never reply. An absent session
			// only counts once the run is old enough that a launch cannot still
			// be on its way into the listing.
			if state == "" && r.Status == board.Working && len(r.Runs) > 0 && r.Runs[len(r.Runs)-1].State == "running" && now.Sub(r.Runs[len(r.Runs)-1].Started) >= StallAfter {
				state = "finished"
			}
			// An unconfirmed run whose session never appeared (its launch
			// failed) can never be confirmed: nobody can be working in it.
			// Show it as failed so it can be retried, instead of awaiting
			// confirmation forever (FEN-11). The listing includes finished
			// terminals, so absent means it never existed or was removed.
			if state == "" && r.Status == board.Unknown && len(r.Runs) > 0 && now.Sub(r.Runs[len(r.Runs)-1].Started) >= StallAfter {
				state = "finished"
			}
			if state == "finished" || (state == "live" && (r.Status == board.Unknown || len(r.Runs) > 0 && r.Runs[len(r.Runs)-1].State == "starting")) {
				if state == "finished" && r.Agent == "zcode" {
					if query, ok := s.Executor.(interface {
						Query(context.Context, string, any) (json.RawMessage, error)
					}); ok {
						raw, err := query.Query(ctx, "terminal.read", map[string]any{"terminal": sessions[r.ExecutionSession()].Address, "lines": 200})
						var output struct {
							Text string `json:"text"`
						}
						if err == nil && json.Unmarshal(raw, &output) == nil {
							if message := setup.ZCodeQuotaMessage(output.Text); message != "" {
								_, err := s.Store.Complete(q.Project, r.Number, r.Session, "zcode", message, board.Failed)
								s.report(err)
								continue
							}
						}
					}
				}
				_, err := s.Store.Reconcile(q.Project, r.Number, r.Session, state)
				s.report(err)
			}
		}
	}
	return !local, nil
}

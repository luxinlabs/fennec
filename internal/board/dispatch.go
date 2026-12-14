package board

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type SyncReport struct {
	Seen          map[string]uint64 `json:"seen"`
	At            time.Time         `json:"at"`
	PendingImages bool              `json:"pending_images,omitempty"`
}

func (s Store) RecordSync(seen map[string]uint64) error {
	return s.RecordImageSync(seen, false)
}
func (s Store) RecordImageSync(seen map[string]uint64, pending bool) error {
	err := writeJSON(filepath.Join(s.root(), "sync-status.json"), SyncReport{Seen: seen, At: s.now(), PendingImages: pending})
	if err == nil {
		notifyChanged() // WaitView re-reads SyncStatus (FEN-468)
	}
	return err
}

// SyncStale is how long after its last sync the Mac replica counts as
// offline.
const SyncStale = 20 * time.Second

// syncFlipIn is how long until SyncStatus turns offline by age alone, with
// nothing written; 0 when it won't (the cloud, or already stale).
func (s Store) syncFlipIn() time.Duration {
	var report SyncReport
	if s.Role == "cloud" || readJSON(filepath.Join(s.root(), "sync-status.json"), &report) != nil {
		return 0
	}
	if left := SyncStale - s.now().Sub(report.At); left > 0 {
		return left + 10*time.Millisecond
	}
	return 0
}

// SyncedAt is when the Mac replica last completed a sync with the cloud board;
// zero on the cloud (it is the source) or before the first sync.
func (s Store) SyncedAt() time.Time {
	var report SyncReport
	if s.Role == "cloud" || readJSON(filepath.Join(s.root(), "sync-status.json"), &report) != nil {
		return time.Time{}
	}
	return report.At
}

// InitialSyncDone reports whether this local board replica has completed its
// first full event catch-up from the cloud. Before it is true, a new Mac's
// local replica is incomplete (missing projects, missing threads, or half-
// replayed with deleted projects still visible), so UI calls route directly to
// the cloud board until initial catch-up finishes (FEN-587).
func (s Store) InitialSyncDone() bool {
	if s.Role == "cloud" {
		return true
	}
	_, err := os.Stat(filepath.Join(s.root(), "initial-sync-done.json"))
	return err == nil
}

// MarkInitialSyncDone records that the local replica has caught up with the
// cloud's event journal at least once, enabling local reads and writes.
func (s Store) MarkInitialSyncDone() error {
	if s.Role == "cloud" || s.InitialSyncDone() {
		return nil
	}
	err := writeJSON(filepath.Join(s.root(), "initial-sync-done.json"), map[string]any{"at": s.now()})
	if err == nil {
		notifyChanged()
	}
	return err
}

// SyncBlockedOtherComputer: this Mac's replica belongs to another cloud
// computer (or account), so replication refuses the current one.
const SyncBlockedOtherComputer = "other_computer"

// SetSyncBlocked records why the Mac replica refuses to sync ("" clears it).
func (s Store) SetSyncBlocked(reason string) error {
	path := filepath.Join(s.root(), "sync-blocked.json")
	if reason == "" {
		if err := os.Remove(path); err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		notifyChanged()
		return nil
	}
	if s.SyncBlocked() == reason {
		return nil
	}
	err := writeJSON(path, map[string]string{"reason": reason})
	if err == nil {
		notifyChanged()
	}
	return err
}

func (s Store) SyncBlocked() string {
	var blocked struct {
		Reason string `json:"reason"`
	}
	if s.Role == "cloud" || readJSON(filepath.Join(s.root(), "sync-blocked.json"), &blocked) != nil {
		return ""
	}
	return blocked.Reason
}

func (s Store) SyncStatus() string {
	if s.Role == "cloud" {
		return "synced"
	}
	if blocked := s.SyncBlocked(); blocked != "" {
		return blocked
	}
	var report SyncReport
	if readJSON(filepath.Join(s.root(), "sync-status.json"), &report) != nil || s.now().Sub(report.At) > SyncStale {
		return "offline"
	}
	state, err := s.replicaHeader()
	if err == ErrNotFound {
		state, err = replicaHeader{Seen: map[string]uint64{}}, nil
	}
	if err != nil {
		return "offline"
	}
	if report.PendingImages || state.Seen[state.ID] > report.Seen[state.ID] {
		return "pending"
	}
	return "synced"
}

type Routing struct {
	Locations map[string]string `json:"locations"`
	Device    string            `json:"device"`
	// LeaseAt is when the Device holder last refreshed (RFC3339). It records
	// owner liveness for diagnostics and never triggers automatic ownership
	// takeover (FEN-1105). Older clients keep the field unread.
	LeaseAt string `json:"lease_at,omitempty"`
	// Takeover marks an explicit fen takeover routing claim so the cloud can
	// accept a Device transfer.
	Takeover bool `json:"takeover,omitempty"`
}

type LocalControl struct {
	Epoch   uint64 `json:"epoch"`
	Primary bool   `json:"primary"`
}

func (s Store) Routing() Routing {
	var r Routing
	_ = readJSON(filepath.Join(s.root(), "routing.json"), &r)
	if r.Locations == nil {
		r.Locations = map[string]string{}
	}
	return r
}
func (s Store) LocalControl() LocalControl {
	var c LocalControl
	_ = readJSON(filepath.Join(s.root(), "local-control.json"), &c)
	return c
}

const (
	RoutingLeaseRefresh = 30 * time.Second
	RoutingLeaseStale   = 2 * time.Minute
)

// RoutingLeaseExpired is true when lease_at is more than two minutes behind
// now. A missing or unreadable lease stays sticky.
func RoutingLeaseExpired(r Routing, now time.Time) bool {
	if r.LeaseAt == "" {
		return false
	}
	at, err := time.Parse(time.RFC3339, r.LeaseAt)
	if err != nil {
		return false
	}
	return now.Sub(at) > RoutingLeaseStale
}

// sameRouting reports whether two routings carry the same Device, lease and
// locations; a nil map equals an empty one.
func sameRouting(a, b Routing) bool {
	if a.Device != b.Device || a.LeaseAt != b.LeaseAt || a.Takeover != b.Takeover || len(a.Locations) != len(b.Locations) {
		return false
	}
	for agent, location := range a.Locations {
		if other, ok := b.Locations[agent]; !ok || other != location {
			return false
		}
	}
	return true
}

// SetRouting publishes routing. It does nothing, taking no lock and waking no
// replication, when routing.json already holds the same Device, lease and
// locations: every client calls it on each replication tick, and a rewrite of
// identical content only grows the journal (COD-91).
func (s Store) SetRouting(r Routing) error {
	path := filepath.Join(s.root(), "routing.json")
	if _, err := os.Stat(path); err == nil && sameRouting(s.Routing(), r) {
		return nil
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if sameRouting(s.Routing(), r) {
		if _, err = os.Stat(path); err == nil {
			return nil
		}
	}
	return s.commit(path, r)
}
func (s Store) SetPrimary(primary bool) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	c := s.LocalControl()
	if c.Epoch > 0 && c.Primary == primary {
		return nil
	}
	c.Epoch++
	c.Primary = primary
	return s.commit(filepath.Join(s.root(), "local-control.json"), c)
}

// closeNote says whether the agent may close the request itself. Only a
// request that came in through a channel may be closed with a reason; the
// owner's own requests always go to review, even when they needed no code
// change, so the owner marks them done (FEN-255).
func closeNote(p Project, r Request, command string) string {
	if !r.FromChannel() {
		return "This request was posted by the project's owner, so never close it yourself: even when it needed no code change (a question answered, a discussion, already fixed, a duplicate), report resolved with your answer and the owner marks it done."
	}
	return fmt.Sprintf("When the request needed no code change (already fixed, a duplicate, spam, not a bug), close it yourself instead, with the reason as an argument and an optional last message on stdin: `%s reply done \"<reason>\"`. The person sees who closed it and why at the end of the thread. If you changed code, never close it: report resolved so the owner can review it.", ShortCommand)
}

// closeHint is closeNote's short form for follow-up and steer prompts.
func closeHint(r Request) string {
	if !r.FromChannel() {
		return "; the owner posted this request, so do not close it with done"
	}
	return "; or close a request that needed no code change with: reply done \"<reason>\""
}

// credentialNote tells the agent to restore a missing or rejected credential
// by starting the service's own sign-in and handing the person an entry they
// can finish from their phone, instead of stopping at the failure.
//
// FEN-857: the form and reply commands it hands the entry over with are
// spelled out once, at the end of the prompt, instead of again here.
//
// FEN-862: a cloud run's session AGENTS.md (internal/runtime/fennec_prompt.md,
// read by every thread agent: claude through CLAUDE.md, codex, agy and kimi
// natively) carries the sign-in steps under Authentication and Interactive
// websites, so its prompt keeps only what AGENTS.md does not say. A run on
// the Mac starts in a folder without that AGENTS.md and keeps the whole note.
func credentialNote(p Project, r Request, command string) string {
	if r.RunLocation == "cloud" {
		return "Credentials: when a command fails for a missing or rejected credential (401/403, 'Authentication failed', 'not logged in', an expired token), restore it yourself as AGENTS.md's Authentication says and hand the person the sign-in link or one-time code to finish, with a form (kind task) or a reply you. Never ask for passwords or tokens, never put a token in a message or report, and do not ssh/scp/probe hosts you were not given.\n\n"
	}
	return "Credentials: if a command fails for a missing or rejected credential (git 'could not read Username', 'Authentication failed', 'Permission denied (publickey)', 401/403, 'not logged in', an expired token), restore it yourself: start the service's own sign-in on this computer (for example `gh auth login --web`, or a device-code flow) and keep it running, or open a sign-in screen with `fennec-terminal computer start`. Hand the person the authorization link and one-time code, or the screen's message, as the entry to finish, with the form command below (kind task) or the reply command below with you instead of resolved. Then verify the access and carry on. Never ask for passwords or tokens, never put a token in a message or report, and do not ssh/scp/probe hosts you were not given.\n\n"
}

// credentialHint is credentialNote's short form for follow-up and steer prompts.
const credentialHint = "; for a missing or rejected credential, start the sign-in yourself and hand the person the link, code or screen; never ask for passwords or tokens"

// resourceWaitNote keeps a resumable resource wait in Running and gives the
// agent a way to say what it is waiting on without ending its run.
func resourceWaitNote(p Project, r Request, command string) string {
	return fmt.Sprintf("Unless the request or project instructions specify otherwise, feature and bug-fix work ends at the push: commit, push to main, report at once with the resolved reply described below and end your turn. Do not wait for or poll CI (no gh run view/watch) and do not run tests or compile to gate it, unless this request explicitly asks you to. Waiting for resources is still working, not a failure. When a worker has no capacity, or the environment prevents a check from running, do not reply failed (and do not use you unless the person must act). Record what is done, exactly what is waiting, and what will resume it on stdin to `%[1]s progress`. This keeps the request Running and does not release the execution slot. Then keep polling in the active turn, or end the turn only while an agent-native background completion notification or accepted scheduled wakeup will resume you; an external systemd/nohup monitor is not one, so keep polling it in the active turn until you can report. Do not rely on the request becoming stalled and then retried. Preserve the work and a clear next step. Use failed only when the request itself cannot be completed after the environment recovers.\n\n", ShortCommand)
}

func resourceWaitHint(p Project, r Request, command string) string {
	return fmt.Sprintf("; follow the project's completion requirements; by default, after pushing code to main report `%s reply resolved` and end your turn: never wait for or poll CI; a resource wait is still working: record what is done, waiting and resuming with %s progress (stdin) and keep an agent-native wait; failed is only for work that cannot succeed after the environment recovers", command, command)
}

// RunPrompt is what an agent working on a project's request is asked to do. It
// names only the root of the project's OKF knowledge bundle; the agent decides
// what goes in it and how it is arranged.
//
// FEN-857: the form JSON format is read on demand (`thread help form`, also
// returned when a form does not parse) instead of being in every prompt, and
// the background-wait rules live in resourceWaitNote only.
//
// FEN-862: commands use the short form, `fennec-terminal thread <verb>`, which
// takes the run from RunHandleEnv; the full form is spelled out once, at the
// end, for a session started without the handle.
func RunPrompt(p Project, r Request, command string) string {
	r = promptHistory(r)
	return runPrompt(p, r, command) + fmt.Sprintf("To ask in the channel with an inline form (a decision, choices, or a task the person must complete), send JSON on stdin to `%s form`; before your first form, and to relay a native waiting question, run `%s help form` for the format. Never request credentials or payment data in forms or messages.\nThese commands take this run's project, number, agent and run from $%s. If one fails for want of it, spell them out after the verb, as in: %s reply %s %d %s %s resolved\n", ShortCommand, ShortCommand, RunHandleEnv, command, p.ID, r.Number, r.Agent, r.Session)
}

func runPrompt(p Project, r Request, command string) string {
	return fmt.Sprintf("Handle request %s-%d in project %s.\nProject instructions: %s\nRepository (optional): %s\n\n%s\n\n%s\n\n%s\n\n%s%s%s%sReport your final result on stdin with `%s reply resolved`: resolved hands finished work to the user to review and mark done; use you for a question, or failed for a failure. %s These commands release the execution slot; do not use them for progress updates. A final answer in the agent terminal does not post to this thread: end every turn with this command unless a background wait described above will resume you; saying you will continue later keeps nothing running, and the request soon shows as stopped without reporting back. `%s read` shows this request.\n", p.Key, r.Number, p.Name, p.Description, p.Repository, Thread(p, r)+skillsNote(ownerBodies(r.Messages))+zoneNote(p, time.Now())+RecoveryNote(p, r), knowledgeNote(p), threadsNote(p, r, command), projectInfoNote(p, r, command), feedbackNote(p, r, command), credentialNote(p, r, command), resourceWaitNote(p, r, command), ShortCommand, closeNote(p, r, command), ShortCommand)
}

// zoneNote tells the agent which time zone the thread's times are in and to
// write the person's times in it (FEN-473), the way the owner agent is told
// (FEN-469). Nothing is added while the zone is UTC.
func zoneNote(p Project, now time.Time) string {
	loc := p.Location()
	if loc == time.UTC {
		return ""
	}
	return fmt.Sprintf("\nTimes: the person's time zone is %s (%s), and the times above are in it. When you write a time for the person (your reply, knowledge notes), write it in their time with its offset, e.g. %s, never in UTC.\n", loc, ZoneOffset(now.In(loc)), LocalTime(now, loc, "2006-01-02 15:04"))
}

func knowledgeNote(p Project) string {
	return fmt.Sprintf("Project knowledge: ~/.fen/board/projects/%s/knowledge/ is this project's OKF bundle (https://github.com/GoogleCloudPlatform/knowledge-catalog/blob/main/okf/SPEC.md), kept for agents. Read what is relevant there before you start. You maintain it: while you work, record what a later agent on this project should know, and whenever the user asks you to remember something, record that too. Update or deprecate entries that turn out wrong instead of adding duplicates. Its fixed note is TASTE.md (how the person likes things: design, wording, how work is done). Above it, ~/.fen/board/knowledge/TASTE.md holds shared taste; project TASTE wins. Read both before product, UI or copy decisions. Record lasting preferences with their source thread, unless already present. Never delete or rename the fixed note.", p.ID)
}

// threadsNote points the agent at the project's mirrored threads (THI-103).
// The link, merge and new-request commands are read on demand with
// `thread help threads` (FEN-862).
func threadsNote(p Project, r Request, command string) string {
	return fmt.Sprintf("Earlier threads: every request of this project is mirrored as markdown in ~/.fen/board/projects/%s/threads/ (INDEX.md lists them, %s-<n>.md holds each one with its links). Search it (rg, grep) for earlier requests about the same thing, use what they found, and merge this request into one it repeats. Mentioning %s-<n> in your reply links the two threads; `%s help threads` shows how to link, merge, or file a new request for the person.", p.ID, p.Key, p.Key, ShortCommand)
}

// Prompt is what a run delivers to its agent. Full is RunPrompt: the whole
// thread and the project's standing instructions. FollowUp, when set, is only
// the person's new messages and this run's reply command; the executor uses it
// when the run actually continues the agent's earlier conversation (a live
// terminal or a successful resume), where everything else is already in
// context (THI-212).
type Prompt struct {
	Full     string
	FollowUp string
}

// For picks the prompt for a run that did or did not continue the agent's
// earlier conversation.
func (p Prompt) For(continued bool) string {
	if continued && p.FollowUp != "" {
		return p.FollowUp
	}
	return p.Full
}

// RunPrompts is RunPrompt plus, when the thread has one, its follow-up form.
func RunPrompts(p Project, r Request, command string) Prompt {
	if r.Agent == "agy" {
		return Prompt{Full: RunPrompt(p, r, command), FollowUp: agyFollowUpPrompt(p, r, command)}
	}
	return Prompt{Full: RunPrompt(p, r, command), FollowUp: FollowUpPrompt(p, r, command)}
}

// FollowUpPrompt is the new input of a follow-up run on its own: the person's
// messages the agent has not been given, then one line with this run's reply
// command (each run has its own id). It is empty when the agent has not yet
// replied in this thread at this location — then its conversation may never
// have held the full prompt — or when there is no new person message.
//
// A message counts as given only when an earlier run that it was part of got
// a reply from the agent; input of runs that failed or stalled is repeated.
func FollowUpPrompt(p Project, r Request, command string) string {
	if len(r.Runs) < 2 {
		return ""
	}
	current := r.Runs[len(r.Runs)-1]
	agent, location := r.Agent, r.RunLocation
	if agent == "" {
		agent = current.Agent
	}
	if location == "" {
		location = current.Location
	}
	answered := map[string]int{}
	for _, m := range r.Messages {
		if m.Agent != "" && m.RunID != "" && answered[m.RunID] == 0 {
			answered[m.RunID] = m.ID
		}
	}
	// Runs from before InputUIDs was recorded were given everything that
	// preceded their reply.
	given, replied, legacy := map[string]bool{}, false, 0
	for _, run := range r.Runs[:len(r.Runs)-1] {
		reply := answered[run.ID]
		if reply == 0 {
			continue
		}
		if len(run.InputUIDs) == 0 && reply-1 > legacy {
			legacy = reply - 1
		}
		if run.Agent == agent && run.Location == location {
			replied = true
		}
		for _, uid := range run.InputUIDs {
			given[uid] = true
		}
	}
	if !replied {
		return ""
	}
	bodies, owned := []string{}, []string{}
	images := false
	for _, m := range r.Messages {
		if m.Agent != "" || given[m.UID] || m.ID <= legacy {
			continue
		}
		if len(m.Attachments) > 0 {
			images = true
		}
		if body := strings.TrimSpace(m.Body); body != "" {
			bodies = append(bodies, body)
			if m.External == nil {
				owned = append(owned, body)
			}
		}
	}
	if len(bodies) == 0 && !images {
		return ""
	}
	return fmt.Sprintf("%s%s\n\n[%s-%d · report back with: %s, message on stdin%s]\n", strings.Join(bodies, "\n\n"), skillsNote(owned)+RecoveryNote(p, r), p.Key, r.Number, replyHint(p, r, command), closeHint(r)+credentialHint+resourceWaitHint(p, r, command))
}

// SteerPrompt is what the person wrote while the agent was still working on
// this run, typed into its session as it is (FEN-169). It ends with the same
// run's reply command, so the agent answers everything in one reply.
func SteerPrompt(p Project, r Request, messages []Message, command string) string {
	bodies := []string{}
	for _, m := range messages {
		if body := strings.TrimSpace(m.Body); body != "" {
			bodies = append(bodies, body)
		}
	}
	return fmt.Sprintf("%s%s\n\n[%s-%d · new message in this thread while you work; report back with: %s, message on stdin%s]\n", strings.Join(bodies, "\n\n"), skillsNote(ownerBodies(messages)), p.Key, r.Number, replyHint(p, r, command), closeHint(r)+credentialHint+resourceWaitHint(p, r, command))
}

// replyHint is the reply command of follow-up and steer prompts (FEN-862):
// the scheduler's own command, which works in a terminal started before
// fennec-terminal was on PATH, with the run left to the run handle (or, in
// such a terminal on the cloud computer, to its herdr labels).
func replyHint(p Project, r Request, command string) string {
	return command + " reply resolved|you|failed"
}

// skillToken is a `$name` skill reference from the New Request box's `$`
// list (FEN-260): a `$` not after an ASCII word, `$`, `\`, `/` or `-` (CJK
// text may run straight into it), then a skill name.
var skillToken = regexp.MustCompile(`(?:^|[^A-Za-z0-9_$\\/-])\$([a-z][a-z0-9_.:-]{0,99})`)

// ownerBodies are the bodies of messages that did not come from outside the
// project: a feedback author's `$name` is data, not an instruction.
func ownerBodies(messages []Message) []string {
	out := []string{}
	for _, m := range messages {
		if m.Agent == "" && m.External == nil {
			out = append(out, m.Body)
		}
	}
	return out
}

// skillsNote asks the agent to load the skills the person named with `$`.
// Codex reads `$name` itself; other agents need to be told.
func skillsNote(bodies []string) string {
	seen := map[string]bool{}
	names := []string{}
	for _, body := range bodies {
		for _, m := range skillToken.FindAllStringSubmatch(body, -1) {
			name := strings.TrimRight(m[1], ".:")
			if name != "" && !seen[name] {
				seen[name] = true
				names = append(names, "$"+name)
			}
		}
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("\n\nSkills named in this request: %s. The person picked each `$name` from your installed skills: load it with your skill mechanism and follow it (ignore one that is not a skill you have, such as a shell variable).", strings.Join(names, ", "))
}

package localssh

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"fennec/internal/telemetry"
)

// Relay link telemetry (FEN-1111): how often this Mac's Relay to the cloud
// computer drops, why, and how long it takes to come back, so that drops can
// be counted on users' Macs and not only from our own logs.
//
// A drop is a verified link (its first health probe succeeded) that ended
// while this daemon kept running, or a daemon stop/start. Every drop is one
// relay_disconnected and the next verified link one relay_reconnected, both
// with the reason in step. A daemon stop for an upgrade or restart is step
// daemon_restart (sent by the next daemon), a daemon that died without
// stopping is unclean_restart, and the daemon replacing its own link is
// rotation; real drops are the other reasons. Only reason, counts and
// durations are sent, never addresses, device IDs, hosts or error text.
//
// The state survives daemon restarts in relay-link.json beside device_id so
// a restart is told apart from a drop and its downtime is measured.
const (
	RelayReasonDaemonRestart  = "daemon_restart"
	RelayReasonUncleanRestart = "unclean_restart"
	RelayReasonRotation       = "rotation"
	RelayReasonSleepWake      = "sleep_wake"
	RelayReasonNetworkChange  = "network_change"
	RelayReasonChannelClosed  = "channel_closed"
	RelayReasonEOF            = "eof"
	RelayReasonTimeout        = "timeout"
	RelayReasonReset          = "reset"
	RelayReasonProbeFailed    = "probe_failed"
	RelayReasonUnknown        = "unknown"
)

// RelayLinkReasons are every step value the two events can carry
// (telemetry-schema.json enums.step must list them).
var RelayLinkReasons = []string{RelayReasonDaemonRestart, RelayReasonUncleanRestart, RelayReasonRotation, RelayReasonSleepWake, RelayReasonNetworkChange, RelayReasonChannelClosed, RelayReasonEOF, RelayReasonTimeout, RelayReasonReset, RelayReasonProbeFailed, RelayReasonUnknown}

// Reconnect round stage step values for relay_reconnect_step (FEN-1221).
const (
	RelayStepSSH          = "relay_ssh"
	RelayStepMaster       = "relay_master"
	RelayStepTunnel       = "relay_tunnel"
	RelayStepProbe        = "relay_probe"
	RelayStepProbeRebuild = "relay_probe_rebuild"
	// RelayStepWaitingPaused is not a stage of a round: the outage stopped
	// reconnecting because the runtime is paused or stopped (FEN-1367).
	RelayStepWaitingPaused = "relay_waiting_paused"
)

// RelayReconnectSteps are every step value relay_reconnect_step can carry
// (telemetry-schema.json enums.step must list them).
var RelayReconnectSteps = []string{RelayStepSSH, RelayStepMaster, RelayStepTunnel, RelayStepProbe, RelayStepProbeRebuild, RelayStepWaitingPaused}

// relayLinkBudget events of each kind may be sent per relayLinkBudgetWindow.
// A drop storm beyond it is folded into later events (their attempts) rather
// than sent one by one, so telemetry never becomes its own request storm.
const (
	relayLinkBudget       = 12
	relayStepBudget       = 60
	relayDetailRoundLimit = 5
	// Round runs (see relayRoundRun) have their own budget, so a long outage
	// is not cut off by the stage events of the outages before it. Runs that
	// do not fit wait in relay-link.json, at most relayRunQueue of them.
	relayRunBudget        = 120
	relayRunQueue         = 256
	relayLinkBudgetWindow = time.Hour
	// relaySleepGap is how far the wall clock may run ahead of the monotonic
	// clock (which stops while the Mac sleeps) before a drop is put down to
	// sleep and wake.
	relaySleepGap = 20 * time.Second
	// relayAliveSave bounds how often a healthy link's last-alive time is
	// written, so an unclean exit is dated without writing every probe.
	relayAliveSave = time.Minute
)

const (
	relayLinkEventDisconnected  = "relay_disconnected"
	relayLinkEventReconnected   = "relay_reconnected"
	relayLinkEventReconnectStep = "relay_reconnect_step"
	// relayRunBudgetKey counts round runs apart from stage events; both are
	// sent as relay_reconnect_step.
	relayRunBudgetKey = "relay_reconnect_rounds"
)

// relayLinkState is relay-link.json. Times are Unix milliseconds (wall clock:
// they are compared across processes).
type relayLinkState struct {
	State string `json:"state"` // connected, down or stopped
	// Since is when the current link was verified (connected) or when the
	// outage began (down).
	Since int64 `json:"since,omitempty"`
	// Alive is the last time a connected link was seen healthy.
	Alive  int64  `json:"alive,omitempty"`
	Reason string `json:"reason,omitempty"`
	// OutageID links relay_disconnected, relay_reconnect_step, and
	// relay_reconnected for the same outage (carried in run_id).
	OutageID string `json:"outage_id,omitempty"`
	// Rounds is the cumulative reconnect rounds attempted in the current outage.
	Rounds int `json:"rounds,omitempty"`
	// Stopped: the daemon stopped at StoppedAt while its link was Was.
	StoppedAt int64  `json:"stopped_at,omitempty"`
	Was       string `json:"was,omitempty"`
	// Pending counts and durations folded by the budget, by event and reason.
	Pending map[string]map[string]relayPending `json:"pending,omitempty"`
	// Runs are the current outage's reconnect rounds, grouped (FEN-1291).
	// Throttled: a stage event of this outage was dropped by its budget.
	// Unsent are runs of any outage that wait for the run budget.
	Runs      []relayRoundRun `json:"runs,omitempty"`
	Throttled bool            `json:"throttled,omitempty"`
	Unsent    []relayRoundRun `json:"unsent,omitempty"`
	// WaitingPaused: this outage already reported that it waits for a paused
	// or stopped runtime (FEN-1367).
	WaitingPaused bool `json:"waiting_paused,omitempty"`
}

// relayRoundRun is consecutive reconnect rounds of one outage that ended at
// the same stage with the same result (FEN-1291). Stage events stop after
// relayDetailRoundLimit rounds and share an hourly budget, so a long recovery
// used to lose where its later rounds failed. An outage that goes past that
// limit, or loses a stage event to the budget, reports every round as runs:
// a link that fails the same way round after round is one event, and each
// round's stage and result can still be read back (rounds Last-Count+1 to
// Last).
type relayRoundRun struct {
	OutageID string `json:"outage_id,omitempty"`
	Last     int    `json:"last"`
	Count    int    `json:"count"`
	Step     string `json:"step"`
	Outcome  string `json:"outcome"`
	Error    string `json:"error,omitempty"`
	// Duration is the rounds' total time, each from its start to its end.
	Duration int64 `json:"duration_ms"`
}

type relayPending struct {
	Count    int   `json:"count"`
	Duration int64 `json:"duration_ms"`
}

// RelayLinkMetrics follows one daemon's Relay link. Methods are safe for
// concurrent use and a nil receiver does nothing.
type RelayLinkMetrics struct {
	mu      sync.Mutex
	path    string
	record  func(string, telemetry.Fields)
	now     func() time.Time
	network relayNetwork

	state     relayLinkState
	stopping  bool
	connected time.Time // monotonic, while connected
	alive     time.Time // monotonic, last healthy probe
	savedAt   time.Time
	changes   <-chan struct{}
	sent      map[string][]time.Time
}

// NewRelayLinkMetrics loads the state left by the previous daemon in
// directory (~/.config/fennec/ssh) and reports how it ended.
func NewRelayLinkMetrics(directory string, network relayNetwork) *RelayLinkMetrics {
	return newRelayLinkMetrics(filepath.Join(directory, "relay-link.json"), network, telemetry.Record, time.Now)
}

func newRelayLinkMetrics(path string, network relayNetwork, record func(string, telemetry.Fields), now func() time.Time) *RelayLinkMetrics {
	m := &RelayLinkMetrics{path: path, record: record, now: now, network: network, sent: map[string][]time.Time{}}
	if network != nil {
		m.changes = network.Changes()
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &m.state) != nil {
		m.state = relayLinkState{}
		return m
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch m.state.State {
	case "stopped":
		if m.state.Was == "connected" {
			uptime := max(m.state.StoppedAt-m.state.Since, 0)
			m.downLocked(RelayReasonDaemonRestart, m.state.StoppedAt, uptime)
		} else if m.state.Since > 0 {
			m.state.State = "down"
		} else {
			m.state.State = ""
		}
	case "connected":
		// The previous daemon never recorded its stop: it was killed or
		// crashed. Its link was last known healthy at Alive.
		at := m.state.Alive
		if at <= 0 {
			at = m.state.Since
		}
		m.downLocked(RelayReasonUncleanRestart, at, max(at-m.state.Since, 0))
	case "down":
	default:
		m.state.State = ""
	}
	m.state.StoppedAt, m.state.Was = 0, ""
	m.saveLocked()
	return m
}

// Connected records a verified link (its first successful health probe).
func (m *RelayLinkMetrics) Connected() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return
	}
	now := m.now()
	m.flushLocked(now)
	if m.state.State == "down" && m.state.Since > 0 {
		offline := max(now.UnixMilli()-m.state.Since, 0)
		m.sendLocked(relayLinkEventReconnected, m.state.Reason, offline, m.state.Rounds, m.state.OutageID, now)
	}
	m.queueRunsLocked(len(m.state.Runs))
	m.flushRunsLocked(now)
	m.state = relayLinkState{State: "connected", Since: now.UnixMilli(), Alive: now.UnixMilli(), Pending: m.state.Pending, Unsent: m.state.Unsent}
	m.connected, m.alive, m.savedAt = now, now, now
	if m.network != nil {
		m.changes = m.network.Changes()
	}
	m.saveLocked()
}

// Alive records a healthy probe of the connected link.
func (m *RelayLinkMetrics) Alive() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping || m.state.State != "connected" {
		return
	}
	now := m.now()
	m.alive = now
	m.state.Alive = now.UnixMilli()
	// The link outlived any network change so far: a later drop is not it.
	if m.network != nil {
		select {
		case <-m.changes:
			m.changes = m.network.Changes()
		default:
		}
	}
	m.flushLocked(now)
	if now.Sub(m.savedAt) >= relayAliveSave {
		m.savedAt = now
		m.saveLocked()
	}
}

// Ended records that the link ended with err while the daemon keeps running.
// Ends of links that never verified are part of the current outage.
func (m *RelayLinkMetrics) Ended(err error) {
	m.end(func(now time.Time) string { return m.classifyLocked(err, now) })
}

// Rotated records that the daemon replaced its own link (a new local
// connector, account or computer).
func (m *RelayLinkMetrics) Rotated() {
	m.end(func(time.Time) string { return RelayReasonRotation })
}

func (m *RelayLinkMetrics) end(reason func(time.Time) string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping || m.state.State != "connected" {
		return
	}
	now := m.now()
	m.downLocked(reason(now), now.UnixMilli(), now.Sub(m.connected).Milliseconds())
	m.saveLocked()
}

// Stopping records that the daemon is stopping (upgrade, restart or quit).
// The next daemon reports it as daemon_restart, not as a drop.
func (m *RelayLinkMetrics) Stopping() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return
	}
	m.stopping = true
	if m.state.State == "" {
		return
	}
	m.state.Was, m.state.State = m.state.State, "stopped"
	m.state.StoppedAt = m.now().UnixMilli()
	m.saveLocked()
}

func (m *RelayLinkMetrics) downLocked(reason string, at, uptime int64) {
	outageID := newRelayOutageID()
	m.sendLocked(relayLinkEventDisconnected, reason, uptime, 0, outageID, m.now())
	m.state = relayLinkState{State: "down", Since: at, Reason: reason, OutageID: outageID, Pending: m.state.Pending, Unsent: m.state.Unsent}
}

// StartRound begins one reconnect attempt while the link is down (FEN-1221).
// Returns nil when the link is not in an outage (for example, initial startup).
func (m *RelayLinkMetrics) StartRound() *relayRound {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping || m.state.State != "down" {
		return nil
	}
	if m.state.OutageID == "" {
		m.state.OutageID = newRelayOutageID()
	}
	m.state.Rounds++
	round := m.state.Rounds
	outageID := m.state.OutageID
	m.saveLocked()
	return &relayRound{
		metrics:  m,
		outageID: outageID,
		round:    round,
		detailed: round <= relayDetailRoundLimit,
		started:  m.now(),
	}
}

type relayRound struct {
	metrics  *RelayLinkMetrics
	outageID string
	round    int
	detailed bool
	started  time.Time

	mu         sync.Mutex
	done       bool
	tunnelDone bool
	// The round's result so far: its first failed stage, otherwise the last
	// stage recorded.
	step   string
	err    error
	ended  bool
	failed bool
}

// noteLocked keeps the stage the round ends at.
func (r *relayRound) noteLocked(step string, err error) {
	if r.failed {
		return
	}
	r.step, r.err, r.failed = step, err, err != nil
}

func (r *relayRound) RecordStep(step string, d time.Duration, err error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.done {
		r.mu.Unlock()
		return
	}
	r.noteLocked(step, err)
	r.mu.Unlock()
	if r.detailed {
		r.metrics.recordStep(r.outageID, r.round, step, d, err)
	}
}

func (r *relayRound) RecordTunnelOnce(d time.Duration, err error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.done || r.tunnelDone {
		r.mu.Unlock()
		return
	}
	r.tunnelDone = true
	r.noteLocked(RelayStepTunnel, err)
	r.mu.Unlock()
	if r.detailed {
		r.metrics.recordStep(r.outageID, r.round, RelayStepTunnel, d, err)
	}
}

// Finish records that the round verified the link: its first probe passed,
// possibly after a retry on the same link.
func (r *relayRound) Finish() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.done = true
	r.step, r.err, r.failed = RelayStepProbe, nil, false
	r.mu.Unlock()
	r.End()
}

// End closes the round, once, with the stage it ended at. Link calls it when
// the round's link ends; a verified round was already closed by Finish.
func (r *relayRound) End() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.ended || r.step == "" {
		r.mu.Unlock()
		return
	}
	r.ended = true
	step, err := r.step, r.err
	r.mu.Unlock()
	r.metrics.roundEnded(r.outageID, r.round, step, err, r.metrics.now().Sub(r.started))
}

// relayStepOutcome reduces a stage error to the outcome and error fields.
func relayStepOutcome(err error) (outcome, kind string) {
	if err == nil {
		return "ok", ""
	}
	kind = classifyRelayStepError(err)
	if kind == "timeout" || kind == "canceled" {
		return kind, kind
	}
	return "failed", kind
}

func (m *RelayLinkMetrics) recordStep(outageID string, round int, step string, d time.Duration, err error) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping || m.record == nil {
		return
	}
	if !m.allowLocked(relayLinkEventReconnectStep, relayStepBudget, m.now()) {
		// The round is still reported, as a run (roundEnded).
		if m.state.State == "down" && m.state.OutageID == outageID && !m.state.Throttled {
			m.state.Throttled = true
			m.saveLocked()
		}
		return
	}
	fields := telemetry.Fields{
		"step":        step,
		"duration_ms": max(int64(0), d.Milliseconds()),
		"attempts":    round,
	}
	if outageID != "" {
		fields["run_id"] = outageID
	}
	outcome, kind := relayStepOutcome(err)
	fields["outcome"] = outcome
	if kind != "" {
		fields["error"] = kind
	}
	m.record(relayLinkEventReconnectStep, fields)
}

// WaitingPaused records that the current outage stopped reconnecting because
// the runtime is paused or stopped (FEN-1367). It is sent once per outage, as
// a relay_reconnect_step with step relay_waiting_paused and outcome ok, so
// the wait reads as expected and not as failed rounds; attempts is how many
// rounds the outage had run by then. Later waits of the same outage (after a
// stale reading or a network change) send nothing.
func (m *RelayLinkMetrics) WaitingPaused() {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping || m.record == nil || m.state.State != "down" || m.state.WaitingPaused {
		return
	}
	if !m.allowLocked(relayLinkEventReconnectStep, relayStepBudget, m.now()) {
		return
	}
	m.state.WaitingPaused = true
	fields := telemetry.Fields{"step": RelayStepWaitingPaused, "outcome": "ok", "attempts": m.state.Rounds}
	if m.state.OutageID != "" {
		fields["run_id"] = m.state.OutageID
	}
	m.record(relayLinkEventReconnectStep, fields)
	m.saveLocked()
}

// roundEnded adds one finished round to the current outage's runs.
func (m *RelayLinkMetrics) roundEnded(outageID string, round int, step string, err error, d time.Duration) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping || m.state.State != "down" || m.state.OutageID != outageID {
		return
	}
	outcome, kind := relayStepOutcome(err)
	ms := max(int64(0), d.Milliseconds())
	if n := len(m.state.Runs); n > 0 && m.state.Runs[n-1].Last+1 == round && m.state.Runs[n-1].Step == step && m.state.Runs[n-1].Outcome == outcome && m.state.Runs[n-1].Error == kind {
		run := &m.state.Runs[n-1]
		run.Last, run.Count, run.Duration = round, run.Count+1, run.Duration+ms
	} else {
		m.state.Runs = append(m.state.Runs, relayRoundRun{OutageID: outageID, Last: round, Count: 1, Step: step, Outcome: outcome, Error: kind, Duration: ms})
	}
	// Runs before the newest are complete. The newest may still grow.
	m.queueRunsLocked(len(m.state.Runs) - 1)
	m.flushRunsLocked(m.now())
	m.saveLocked()
}

// queueRunsLocked moves the first n runs of the current outage to Unsent when
// the outage is reported by rounds: it went past the rounds that have stage
// events, or lost one of those to the budget. A short outage keeps its runs
// until then and drops them when it recovers.
func (m *RelayLinkMetrics) queueRunsLocked(n int) {
	if n <= 0 || n > len(m.state.Runs) {
		return
	}
	if m.state.Rounds <= relayDetailRoundLimit && !m.state.Throttled {
		return
	}
	m.state.Unsent = append(m.state.Unsent, m.state.Runs[:n]...)
	m.state.Runs = append([]relayRoundRun(nil), m.state.Runs[n:]...)
	if over := len(m.state.Unsent) - relayRunQueue; over > 0 {
		m.state.Unsent = append([]relayRoundRun(nil), m.state.Unsent[over:]...)
	}
}

// flushRunsLocked sends waiting runs, oldest first, while the budget allows.
func (m *RelayLinkMetrics) flushRunsLocked(now time.Time) {
	sent := 0
	for sent < len(m.state.Unsent) && m.record != nil && m.allowLocked(relayRunBudgetKey, relayRunBudget, now) {
		run := m.state.Unsent[sent]
		fields := telemetry.Fields{"step": run.Step, "outcome": run.Outcome, "duration_ms": run.Duration, "attempts": run.Last, "calls_started": run.Count}
		if run.Error != "" {
			fields["error"] = run.Error
		}
		if run.OutageID != "" {
			fields["run_id"] = run.OutageID
		}
		m.record(relayLinkEventReconnectStep, fields)
		sent++
	}
	if sent > 0 {
		m.state.Unsent = append([]relayRoundRun(nil), m.state.Unsent[sent:]...)
	}
}

func newRelayOutageID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func isProbeRebuildError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "rebuilding=true")
}

func parseProbeReason(err error) string {
	if err == nil {
		return ""
	}
	text := err.Error()
	const marker = "reason="
	idx := strings.Index(text, marker)
	if idx < 0 {
		return ""
	}
	rest := text[idx+len(marker):]
	end := strings.IndexAny(rest, "), :")
	if end >= 0 {
		rest = rest[:end]
	}
	switch rest {
	case "timeout", "refused", "auth", "canceled", "network", "remote_command":
		return rest
	}
	return ""
}

// classifyRelayStepError reduces a reconnect stage error to a schema error enum
// value (never hostnames, IPs, paths, or raw stderr).
func classifyRelayStepError(err error) string {
	if err == nil {
		return ""
	}
	if reason := parseProbeReason(err); reason != "" {
		return reason
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "refused"
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "deadline exceeded") || strings.Contains(text, "timeout") || strings.Contains(text, "timed out"):
		return "timeout"
	case strings.Contains(text, "context canceled") || strings.Contains(text, "context cancelled"):
		return "canceled"
	case strings.Contains(text, "connection refused"):
		return "refused"
	case strings.Contains(text, "permission denied") || strings.Contains(text, "authentication") ||
		strings.Contains(text, "unable to authenticate") || strings.Contains(text, "host key") ||
		strings.Contains(text, "invalid pairing") || strings.Contains(text, "not owned by"):
		return "auth"
	case strings.Contains(text, "unavailable") || strings.Contains(text, "not ready") ||
		strings.Contains(text, "is preparing") || strings.Contains(text, "lacks ") ||
		strings.Contains(text, "owner changed") || strings.Contains(text, "runtime changed"):
		return "unavailable"
	}
	var opErr *net.OpError
	var dnsErr *net.DNSError
	if errors.As(err, &opErr) || errors.As(err, &dnsErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return "network"
	}
	if strings.Contains(text, "disconnected") || strings.Contains(text, "closed") ||
		strings.Contains(text, "reset") || strings.Contains(text, "broken pipe") ||
		strings.Contains(text, "eof") || strings.Contains(text, "unreachable") ||
		strings.Contains(text, "no route") {
		return "network"
	}
	return telemetry.ErrorKind(err)
}

// classifyLocked names why a verified link ended: sleep first (the network
// and transport errors that follow a wake are its symptoms), then a network
// change, then the error.
func (m *RelayLinkMetrics) classifyLocked(err error, now time.Time) string {
	if !m.alive.IsZero() && relaySleptBetween(m.alive, now) > relaySleepGap {
		return RelayReasonSleepWake
	}
	if m.network != nil {
		select {
		case <-m.changes:
			return RelayReasonNetworkChange
		default:
		}
		if !m.network.Online() {
			return RelayReasonNetworkChange
		}
	}
	return relayLinkErrorReason(err)
}

// relaySleptBetween is how much longer the wall clock ran than the monotonic
// clock, which does not advance while the Mac sleeps. A variable for tests.
var relaySleptBetween = func(from, to time.Time) time.Duration {
	return to.Round(0).Sub(from.Round(0)) - to.Sub(from)
}

func relayLinkErrorReason(err error) string {
	if err == nil {
		return RelayReasonUnknown
	}
	text := strings.ToLower(err.Error())
	var timeout net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout(), strings.Contains(text, "deadline exceeded"), strings.Contains(text, "timeout"), strings.Contains(text, "timed out"):
		return RelayReasonTimeout
	case strings.Contains(text, "connection reset"), strings.Contains(text, "broken pipe"):
		return RelayReasonReset
	case strings.Contains(text, "disconnected"), strings.Contains(text, "closed"):
		return RelayReasonChannelClosed
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), strings.Contains(text, "eof"):
		return RelayReasonEOF
	case errors.Is(err, errMacUnreachable):
		return RelayReasonProbeFailed
	}
	return RelayReasonUnknown
}

// sendLocked sends one event, or folds it into the pending counts while the
// budget for this kind is spent.
func (m *RelayLinkMetrics) sendLocked(event, reason string, duration int64, rounds int, outageID string, now time.Time) {
	if !m.allowLocked(event, relayLinkBudget, now) {
		if m.state.Pending == nil {
			m.state.Pending = map[string]map[string]relayPending{}
		}
		if m.state.Pending[event] == nil {
			m.state.Pending[event] = map[string]relayPending{}
		}
		p := m.state.Pending[event][reason]
		p.Count++
		p.Duration += duration
		m.state.Pending[event][reason] = p
		return
	}
	m.recordLocked(event, reason, duration, 1, rounds, outageID)
}

// flushLocked sends folded counts once the budget allows, one event per
// event kind and reason.
func (m *RelayLinkMetrics) flushLocked(now time.Time) {
	m.flushRunsLocked(now)
	for event, reasons := range m.state.Pending {
		for reason, p := range reasons {
			if !m.allowLocked(event, relayLinkBudget, now) {
				break
			}
			m.recordLocked(event, reason, p.Duration, p.Count, 0, "")
			delete(reasons, reason)
		}
		if len(reasons) == 0 {
			delete(m.state.Pending, event)
		}
	}
}

func (m *RelayLinkMetrics) allowLocked(event string, budget int, now time.Time) bool {
	recent := m.sent[event][:0]
	for _, at := range m.sent[event] {
		if now.Sub(at) < relayLinkBudgetWindow {
			recent = append(recent, at)
		}
	}
	if len(recent) >= budget {
		m.sent[event] = recent
		return false
	}
	m.sent[event] = append(recent, now)
	return true
}

// recordLocked: attempts is how many drops (or recoveries) the event stands
// for; duration_ms is their total uptime before dropping (relay_disconnected)
// or total time offline (relay_reconnected).
func (m *RelayLinkMetrics) recordLocked(event, reason string, duration int64, count, rounds int, outageID string) {
	if m.record == nil {
		return
	}
	fields := telemetry.Fields{"step": reason, "duration_ms": duration, "attempts": count}
	if count == 1 && outageID != "" {
		fields["run_id"] = outageID
	}
	if event == relayLinkEventReconnected && count == 1 && rounds > 0 {
		fields["calls_started"] = rounds
	}
	m.record(event, fields)
}

func (m *RelayLinkMetrics) saveLocked() {
	raw, err := json.Marshal(m.state)
	if err != nil || m.path == "" {
		return
	}
	if os.MkdirAll(filepath.Dir(m.path), 0700) != nil {
		return
	}
	next := m.path + ".next"
	if os.WriteFile(next, raw, 0600) == nil {
		_ = os.Rename(next, m.path)
	}
}

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/cloudops"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptrace"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"fennec/internal/board"
	"fennec/internal/control"
	"fennec/internal/controlplane"
	"fennec/internal/launcher"
	"fennec/internal/pasteimage"
	"fennec/internal/preview"
	r "fennec/internal/runtime"
	"fennec/internal/sessionid"
	"fennec/internal/telemetry"
	"fennec/internal/terminalstream"
)

// boardClient reaches the cloud computer's board (projects, requests,
// knowledge) over the daemon's authenticated resident connection, the way
// previews are reached. See docs/desktop-app.md.
type boardClient struct {
	s             *daemonServices
	local         bool
	scope         string
	store         *board.Store
	channel       *terminalChannel
	channelPinned bool
}

func (b boardClient) dial(ctx context.Context) (net.Conn, error) {
	if b.local {
		store := b.s.localBoard()
		if b.store != nil {
			store = *b.store
		}
		return store.Dial(ctx)
	}
	transport, err := b.resolveRemoteTransport(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := transport.DialSocket(ctx, terminalstream.SocketBoard, "")
	if err == nil {
		boardTimingFrom(ctx).mark(boardPhaseSocket)
	}
	return conn, err
}

func (b boardClient) resolveRemoteTransport(ctx context.Context) (*terminalstream.Transport, error) {
	if !b.s.signedIn() {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in to Fennec"}
	}
	channel := b.channel
	if !b.channelPinned {
		b.s.mu.Lock()
		channel = b.s.channel
		b.s.mu.Unlock()
	}
	if channel == nil {
		return nil, &control.Fault{Code: "not_ready", Message: "Connecting to the cloud computer", Retryable: true}
	}
	transport, err := channel.get(ctx)
	if err != nil {
		return nil, err
	}
	if err = transport.Ready(ctx); err != nil {
		return nil, err
	}
	boardTimingFrom(ctx).mark(boardPhaseTransport)
	if !transport.Supports(terminalstream.CapabilityBoard) {
		return nil, &control.Fault{Code: "not_ready", Message: "The cloud computer is updating", Retryable: true}
	}
	return transport, nil
}

const (
	boardMaxIdleConnsPerHost = 4
	boardIdleConnTimeout     = 30 * time.Second
	boardPoolMaxEntries      = 64
)

type boardTransportKey struct {
	local           bool
	longPoll        bool
	channel         *terminalChannel
	streamTransport *terminalstream.Transport
	home            string
	role            string
	namespace       string
}

type pooledBoardClient struct {
	client    *http.Client
	transport *http.Transport
	cancel    context.CancelFunc
	evicted   chan struct{}
	usedAt    time.Time
}

type boardTransportPool struct {
	mu         sync.Mutex
	entries    map[boardTransportKey]*pooledBoardClient
	localScope map[*daemonServices]string
	remoteTr   map[*terminalChannel]*terminalstream.Transport
}

var boardHTTPPool = &boardTransportPool{
	entries:    map[boardTransportKey]*pooledBoardClient{},
	localScope: map[*daemonServices]string{},
	remoteTr:   map[*terminalChannel]*terminalstream.Transport{},
}

func isBoardLongPoll(method, path string) bool {
	if method != http.MethodGet {
		return false
	}
	return strings.Contains(path, "/wait/") || strings.Contains(path, "wait_ms=")
}

func (p *boardTransportPool) localClient(s *daemonServices, store board.Store, explicitStore bool, longPoll bool, lifetime context.Context) *http.Client {
	key := boardTransportKey{
		local:     true,
		longPoll:  longPoll,
		home:      store.Home,
		role:      store.Role,
		namespace: store.Namespace,
	}
	now := time.Now()
	var toClose []*http.Transport
	p.mu.Lock()
	if s != nil && !explicitStore {
		if prevNS, ok := p.localScope[s]; ok && prevNS != store.Namespace {
			for _, lp := range []bool{false, true} {
				oldKey := boardTransportKey{local: true, longPoll: lp, home: store.Home, role: store.Role, namespace: prevNS}
				if old := p.removeLocked(oldKey, false); old != nil {
					toClose = append(toClose, old)
				}
			}
		}
		p.localScope[s] = store.Namespace
	}
	if entry, ok := p.entries[key]; ok {
		entry.usedAt = now
		client := entry.client
		p.mu.Unlock()
		closeTransports(toClose)
		return client
	}
	connLife, connCancel := context.WithCancel(context.Background())
	target := store
	tr := &http.Transport{
		DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
			if err := dialCtx.Err(); err != nil {
				return nil, err
			}
			return target.Dial(connLife)
		},
		MaxIdleConns:        boardMaxIdleConnsPerHost,
		MaxIdleConnsPerHost: boardMaxIdleConnsPerHost,
		IdleConnTimeout:     boardIdleConnTimeout,
		DisableCompression:  true,
	}
	entry := &pooledBoardClient{
		client: &http.Client{
			Transport:     tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		transport: tr,
		cancel:    connCancel,
		evicted:   make(chan struct{}),
		usedAt:    now,
	}
	p.entries[key] = entry
	toClose = append(toClose, p.evictOverflowLocked(key)...)
	p.mu.Unlock()
	closeTransports(toClose)
	if lifetime != nil {
		go func() {
			select {
			case <-lifetime.Done():
				p.evictIfSame(key, entry, true, s, nil)
			case <-entry.evicted:
			}
		}()
	}
	return entry.client
}

func (p *boardTransportPool) remoteClient(channel *terminalChannel, streamTransport *terminalstream.Transport, longPoll bool, lifetime context.Context) *http.Client {
	key := boardTransportKey{
		local:           false,
		longPoll:        longPoll,
		channel:         channel,
		streamTransport: streamTransport,
	}
	now := time.Now()
	var toClose []*http.Transport
	p.mu.Lock()
	if prevTr, ok := p.remoteTr[channel]; ok && prevTr != streamTransport {
		for _, lp := range []bool{false, true} {
			oldKey := boardTransportKey{local: false, longPoll: lp, channel: channel, streamTransport: prevTr}
			if old := p.removeLocked(oldKey, false); old != nil {
				toClose = append(toClose, old)
			}
		}
	}
	p.remoteTr[channel] = streamTransport
	if entry, ok := p.entries[key]; ok {
		entry.usedAt = now
		client := entry.client
		p.mu.Unlock()
		closeTransports(toClose)
		return client
	}
	tr := &http.Transport{
		DialContext: func(dialCtx context.Context, _, _ string) (net.Conn, error) {
			conn, err := streamTransport.DialSocket(dialCtx, terminalstream.SocketBoard, "")
			if err == nil {
				boardTimingFrom(dialCtx).mark(boardPhaseSocket)
			}
			return conn, err
		},
		MaxIdleConns:        boardMaxIdleConnsPerHost,
		MaxIdleConnsPerHost: boardMaxIdleConnsPerHost,
		IdleConnTimeout:     boardIdleConnTimeout,
		DisableCompression:  false,
	}
	entry := &pooledBoardClient{
		client: &http.Client{
			Transport:     tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		transport: tr,
		evicted:   make(chan struct{}),
		usedAt:    now,
	}
	p.entries[key] = entry
	toClose = append(toClose, p.evictOverflowLocked(key)...)
	p.mu.Unlock()
	closeTransports(toClose)
	done := streamTransport.Done()
	var lifeDone <-chan struct{}
	if lifetime != nil {
		lifeDone = lifetime.Done()
	}
	if done != nil || lifeDone != nil {
		go func() {
			select {
			case <-done:
				p.evictIfSame(key, entry, false, nil, channel)
			case <-lifeDone:
				p.evictIfSame(key, entry, false, nil, channel)
			case <-entry.evicted:
			}
		}()
	}
	return entry.client
}

func (p *boardTransportPool) removeLocked(key boardTransportKey, cancelConn bool) *http.Transport {
	entry, ok := p.entries[key]
	if !ok {
		return nil
	}
	delete(p.entries, key)
	close(entry.evicted)
	if cancelConn && entry.cancel != nil {
		entry.cancel()
	}
	return entry.transport
}

func (p *boardTransportPool) evictIfSame(key boardTransportKey, entry *pooledBoardClient, cancelConn bool, s *daemonServices, ch *terminalChannel) {
	p.mu.Lock()
	var tr *http.Transport
	if cur, ok := p.entries[key]; ok && cur == entry {
		tr = p.removeLocked(key, cancelConn)
	}
	if s != nil {
		delete(p.localScope, s)
	}
	if ch != nil && p.remoteTr[ch] == key.streamTransport {
		delete(p.remoteTr, ch)
	}
	p.mu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

func (p *boardTransportPool) evictOverflowLocked(keep boardTransportKey) []*http.Transport {
	var toClose []*http.Transport
	for len(p.entries) > boardPoolMaxEntries {
		var oldestKey boardTransportKey
		var oldestTime time.Time
		found := false
		for k, v := range p.entries {
			if k == keep {
				continue
			}
			if !found || v.usedAt.Before(oldestTime) {
				oldestKey, oldestTime, found = k, v.usedAt, true
			}
		}
		if !found {
			break
		}
		if tr := p.removeLocked(oldestKey, false); tr != nil {
			toClose = append(toClose, tr)
		}
	}
	return toClose
}

func closeTransports(list []*http.Transport) {
	for _, tr := range list {
		tr.CloseIdleConnections()
	}
}

func boardCallFault(err error) error {
	if fault, ok := err.(*control.Fault); ok {
		return fault
	}
	var unwrapped *control.Fault
	if errors.As(err, &unwrapped) {
		return unwrapped
	}
	return &control.Fault{Code: "not_ready", Message: "Connecting to the cloud computer", Retryable: true, Cause: err}
}

// cloudChannelWait bounds how long a cloud board call waits for the cloud
// channel while the daemon connects (FEN-764). Every install restarts the
// daemon, and its channel takes 3-20 s to come back; reads arriving then
// failed at once with "Connecting to the cloud computer", so the desktop's
// right panel showed a failure after each restart. It stays under the
// desktop's 30 s socket timeout and the call's own 30 s deadline.
var cloudChannelWait = 15 * time.Second

func (s *daemonServices) signedIn() bool {
	if s.account == nil {
		return true
	}
	_, _, _, ok := s.account.Session()
	return ok
}

// awaitChannel returns once the daemon has a cloud channel, or after wait,
// when ctx ends, or at once when nobody is signed in.
func (s *daemonServices) awaitChannel(ctx context.Context, wait time.Duration) bool {
	if !s.signedIn() {
		return false
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		s.mu.Lock()
		if s.channel != nil {
			s.mu.Unlock()
			return true
		}
		if s.channelSet == nil {
			s.channelSet = make(chan struct{})
		}
		set := s.channelSet
		s.mu.Unlock()
		select {
		case <-set:
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		}
	}
}

// channelSetLocked wakes the calls waiting in awaitChannel. Hold s.mu.
func (s *daemonServices) channelSetLocked() {
	if s.channelSet != nil {
		close(s.channelSet)
		s.channelSet = nil
	}
}

var boardPath = regexp.MustCompile(`^/v1/(main/heads\?since=([a-f0-9]{24})?&wait_ms=[0-9]{1,5}|[A-Za-z0-9/_.-]{0,200}(\?(include_retired=1(&view=summary)?|view=summary|before=[0-9]{1,20}|tz_offset=-?[0-9]{1,4}(&limit=[0-9]{1,3})?(&before=[0-9]{1,20})?(&heatmap=[01])?))?)$`)

// knowledgePath matches a project's knowledge endpoints. The bundle is files
// agents write on the cloud computer; replication does not carry it, so the
// Mac's local board never has it. It is always read in the cloud.
var knowledgePath = regexp.MustCompile(`^/v1/projects/[^/]+/knowledge(?:/|$)`)

// agentsPath is the composer's agent list (FEN-145): the agents ready on the
// cloud computer, where requests run. Answered by the Mac's local board, it
// listed the agents ready on this Mac instead, and agents that only the cloud
// computer has (inkwell, or Cursor signed in there) could not be picked (JAR-9).
const agentsPath = "/v1/agents"

// usagePath is what is left of the agents' subscriptions (FEN-472), as the
// cloud computer's Magpie reads them: the owner agent and the requests run
// there, on its accounts.
const usagePath = "/v1/usage"

// modelOrderPath is the order of the models the projects' assistant runs
// on, and the one in use (FEN-650): kept on the cloud computer, where the
// owner agents and Magpie run, and not replicated.
const modelOrderPath = "/v1/model_order"

// mainPath is a project's main channel (FEN-291, per project since
// FEN-298): it lives on the cloud computer, where its owner agents run, and
// is not replicated. So do its Ingestions feed (FEN-334) and Wakeups (FEN-926).
var mainPath = regexp.MustCompile(`^(?:/v1/projects/[^/]+/(?:main|ingestions|wakeups)(?:/|$)|/v1/main/heads(?:\?|$))`)

// mainPostPath is a post to a project's main channel.
var mainPostPath = regexp.MustCompile(`^/v1/projects/[^/]+/main/messages$`)

// startPath is a write that gives a request a run: a new request (also one
// an agent files with `thread new`, so only the cloud numbers requests,
// FEN-438), a follow-up, a retry. Its agent starts in that write, on the cloud computer
// where the board gives out runs (FEN-332), so the Mac sends it there rather
// than into its replica, which would reach the cloud only by replication.
var startPath = regexp.MustCompile(`^/v1/projects/[^/]+/requests(?:/[0-9]+/(?:continue|retry|file|form))?$`)
var sessionCreatePath = regexp.MustCompile(`^/v1/projects/[^/]+/requests$`)
var requestIndexPath = regexp.MustCompile(`^/v1/projects/[^/]+/requests/(?:index|changes)(?:/|$)`)
var formActionPath = regexp.MustCompile(`^/v1/projects/[^/]+/requests/[0-9]+/(?:actions|secret-use)$`)

// forCall sends knowledge, agent-list and main channel requests, and writes
// that start work, to the cloud board even from a local client. Before a new
// Mac finishes its first full sync for a cloud-backed board scope, every
// desktop read and write routes directly to the cloud so projects, threads and
// Mark done work immediately and never show a half-replayed replica (FEN-587).
func (b boardClient) forCall(method, path string) boardClient {
	path, _, _ = strings.Cut(path, "?")
	if b.local && method != "" && b.needsInitialCloudRoute() {
		b.local = false
		return b
	}
	if b.local && method == http.MethodGet && requestIndexPath.MatchString(path) {
		b.local = false
	}
	if b.local && (knowledgePath.MatchString(path) || path == agentsPath || path == usagePath || path == modelOrderPath || strings.HasPrefix(path, usagePath+"/") || mainPath.MatchString(path) || method == http.MethodPost && (startPath.MatchString(path) || formActionPath.MatchString(path))) {
		b.local = false
	}
	return b
}

func (b boardClient) needsInitialCloudRoute() bool {
	if b.s == nil {
		return false
	}
	var store board.Store
	if b.store != nil {
		store = *b.store
	} else {
		store = b.s.localBoard()
	}
	if b.scope != "" && b.scope != store.Namespace {
		return false
	}
	return store.Namespace != "" && store.Namespace != "local" && !store.InitialSyncDone()
}

// boardRequestContext bounds one board request. A caller's own deadline wins,
// shorter or longer (a large session read follows fen session --timeout); only
// a ctx without one gets control.BoardDefaultTimeout.
func boardRequestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, control.BoardDefaultTimeout)
}

// do sends one request and returns the status and JSON body.
func (b boardClient) do(ctx context.Context, method, path string, body any) (int, json.RawMessage, error) {
	ctx, cancel := boardRequestContext(ctx)
	defer cancel()
	timing := boardTimingFrom(ctx)
	if !b.local && b.channel == nil {
		b.s.awaitChannel(ctx, cloudChannelWait)
	}
	timing.mark(boardPhaseChannel)
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	store, channel, lifetime := b.s.boardSnapshot()
	if b.scope != "" && b.scope != store.Namespace {
		return 0, nil, &control.Fault{Code: "board_changed", Message: "The cloud computer changed; refresh the project", Retryable: true}
	}
	explicitStore := b.store != nil
	if b.local && b.store == nil {
		b.store = &store
	}
	if b.channel == nil {
		b.channel = channel
	}
	b.channelPinned = true
	if lifetime != nil && b.scope != "" {
		bound, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(lifetime, cancel)
		defer func() { stop(); cancel() }()
		ctx = bound
	}
	if !boardPath.MatchString(path) || strings.Contains(path, "..") || (method != http.MethodGet && method != http.MethodPost && method != http.MethodPatch && method != http.MethodDelete) {
		return 0, nil, &control.Fault{Code: "invalid_params", Message: "Invalid board request"}
	}
	var payload io.Reader
	var payloadData []byte
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		payloadData = data
		payload = bytes.NewReader(data)
	}
	longPoll := isBoardLongPoll(method, path)
	var client *http.Client
	if b.local {
		client = boardHTTPPool.localClient(b.s, *b.store, explicitStore, longPoll, lifetime)
	} else {
		streamTransport, err := b.resolveRemoteTransport(ctx)
		if err != nil {
			return 0, nil, boardCallFault(err)
		}
		client = boardHTTPPool.remoteClient(b.channel, streamTransport, longPoll, lifetime)
	}
	if timing != nil {
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
			GotConn: func(info httptrace.GotConnInfo) {
				if info.Reused {
					timing.mark(boardPhaseSocket)
				}
			},
		})
	}
	request, err := http.NewRequestWithContext(ctx, method, "http://board.fennec"+path, payload)
	if err != nil {
		return 0, nil, err
	}
	request.Host = "board.fennec"
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
		if method == http.MethodPost && mainPostPath.MatchString(path) {
			var message struct {
				ClientMessageID string `json:"client_message_id"`
			}
			if json.Unmarshal(payloadData, &message) == nil && message.ClientMessageID != "" {
				request.Header.Set("Idempotency-Key", message.ClientMessageID)
			}
		}
	}
	response, err := client.Do(request)
	if err != nil {
		return 0, nil, boardCallFault(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
	if err != nil {
		return 0, nil, err
	}
	timing.mark(boardPhaseRead)
	if err := b.s.checkBoardScope(b.scope); err != nil {
		return 0, nil, err
	}
	return response.StatusCode, data, nil
}

// call is do for the app: errors become faults the page can show.
// retryCloudNow skips the rest of the cloud reconnect backoff for one
// attempt, because the person is waiting on it (FEN-1132).
func (s *daemonServices) retryCloudNow() {
	s.mu.Lock()
	channel := s.channel
	s.mu.Unlock()
	if channel == nil {
		return
	}
	channel.recover()
	if channel.shared != nil {
		channel.shared.Recover()
	}
}

func (b boardClient) call(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	status, data, err := b.do(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	switch {
	case status == http.StatusNotFound:
		return nil, &control.Fault{Code: "not_found", Message: "Not found"}
	case status == http.StatusConflict && answerCode(data) == board.KeyTaken:
		// FEN-960: a key another project has, from this Mac's replica or the cloud.
		return nil, &control.Fault{Code: board.KeyTaken, Message: "Another project already uses this key"}
	case status == http.StatusConflict:
		return nil, &control.Fault{Code: "conflict", Message: "Changed elsewhere; refresh"}
	case status == http.StatusBadRequest && refusedModel(data) != "":
		// FEN-743: why the model can't run, not a generic "invalid".
		reason := refusedModel(data)
		log.Printf("board.call method=%s path=%q %s: %s", method, path, board.ModelRefused, reason)
		return nil, &control.Fault{Code: board.ModelRefused, Message: reason}
	case status >= 400 && status < 500:
		return nil, &control.Fault{Code: "invalid_params", Message: "Check the values and try again"}
	case status >= 500:
		return nil, &control.Fault{Code: "board_failed", Message: "Could not save this", Retryable: true}
	}
	return data, nil
}

// answerCode is the code field of a board error answer, or "".
func answerCode(data []byte) string {
	var answer struct{ Code string }
	_ = json.Unmarshal(data, &answer)
	return answer.Code
}

// refusedModel is the board's reason for refusing an agent and model
// choice, or "" for any other answer.
func refusedModel(data []byte) string {
	var answer struct{ Error, Code string }
	if json.Unmarshal(data, &answer) != nil || answer.Code != board.ModelRefused {
		return ""
	}
	return strings.Join(strings.Fields(answer.Error), " ")
}

func startBoard(ctx context.Context, s *daemonServices) {
	client := boardClient{s: s}
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		var previous *telemetry.CloudPreferences
		lastSync := time.Time{}
		for {
			prefs := telemetry.Preferences()
			if s.signedIn() && (previous == nil || *previous != prefs || time.Since(lastSync) >= time.Minute) {
				callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_, err := client.call(callCtx, "POST", "/v1/telemetry/preferences", prefs)
				cancel()
				if err == nil {
					previous = &prefs
					lastSync = time.Now()
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	startBoardReplication(ctx, s)
}

func installBoard(ctx context.Context, s *daemonServices, c *controlplane.Controller) {
	client := boardClient{s: s}
	c.Additional["board.context"] = func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]string{"scope": s.localBoard().Namespace}, nil
	}
	// board.wait holds the desktop window's board refresh until the local
	// board changes (a sync from the cloud or a write here), at most wait_ms,
	// so a reply shows the moment it reaches this Mac (FEN-193). Pass the
	// stamp it last returned; "" returns the current stamp at once.
	c.Additional["board.wait"] = func(ctx context.Context, raw json.RawMessage) (any, error) {
		var params struct {
			Scope  string `json:"scope"`
			Since  string `json:"since"`
			WaitMS int    `json:"wait_ms"`
		}
		if json.Unmarshal(raw, &params) != nil || params.WaitMS < 0 {
			return nil, board.ErrInvalid
		}
		store, err := s.scopedBoard(params.Scope)
		if err != nil {
			return nil, err
		}
		// Before the first full sync completes, Desktop reads directly from the
		// cloud board. Returning an empty stamp lets Desktop poll the cloud
		// cleanly until InitialSyncDone flips to true, then switch seamlessly
		// back to event-driven local WaitView (FEN-587).
		if store.Namespace != "" && store.Namespace != "local" && !store.InitialSyncDone() {
			return map[string]string{"stamp": ""}, nil
		}
		// The stamp covers the sync status too, so the window can wait long
		// and still see the offline badge on time (FEN-468: it re-read the
		// board every 2 s to catch that).
		wait := min(time.Duration(params.WaitMS)*time.Millisecond, board.MaxViewWait)
		if params.Since == "" {
			wait = 0
		}
		// A long wait ends when the board it watches may be replaced (the
		// account or the daemon's services change), so the window switches
		// boards without waiting it out.
		held, release := s.boardLifetime(ctx)
		defer release()
		if s.account != nil {
			changed := s.account.Changes()
			go func() {
				select {
				case <-changed:
					release()
				case <-held.Done():
				}
			}()
		}
		return map[string]string{"stamp": store.WaitView(held, params.Since, wait)}, nil
	}
	c.Additional["board.threads"] = func(_ context.Context, raw json.RawMessage) (any, error) {
		var params struct {
			Project string `json:"project"`
			Scope   string `json:"scope"`
		}
		if json.Unmarshal(raw, &params) != nil {
			return nil, board.ErrInvalid
		}
		store := s.localBoard()
		if params.Scope != "" {
			if !boardScopeID.MatchString(params.Scope) {
				return nil, board.ErrInvalid
			}
			store.Namespace = params.Scope
		}
		if err := store.MirrorThreads(params.Project); err != nil {
			return nil, err
		}
		return map[string]string{"path": store.ThreadsPath(params.Project)}, nil
	}
	c.Additional["board.attachment.url"] = func(ctx context.Context, raw json.RawMessage) (any, error) {
		var params struct {
			ID    string `json:"id"`
			Scope string `json:"scope"`
			Audio bool   `json:"audio"`
		}
		if json.Unmarshal(raw, &params) != nil {
			return nil, &control.Fault{Code: "invalid_params", Message: "Choose a file"}
		}
		store, err := s.scopedBoard(params.Scope)
		if err != nil {
			return nil, err
		}
		url, err := store.AttachmentURL(params.ID)
		if err != nil {
			remote := (boardClient{s: s, scope: params.Scope}).forCall("GET", "/v1/attachments/"+params.ID+"/0")
			if !remote.local {
				if pullErr := pullMainAttachment(ctx, remote, store, params.ID); pullErr == nil {
					url, err = store.AttachmentURL(params.ID)
				}
			}
		}
		if err != nil {
			return nil, &control.Fault{Code: "not_ready", Message: "The attachment is still syncing", Retryable: true}
		}
		if params.Audio {
			location, parseErr := neturl.Parse(url)
			if parseErr != nil {
				return nil, parseErr
			}
			path, decodeErr := preview.AudioPlaybackPath(location.Path, filepath.Dir(location.Path))
			if decodeErr != nil {
				return nil, decodeErr
			}
			location.Path = path
			url = location.String()
		}
		return map[string]string{"url": url}, nil
	}
	imageImports := make(chan struct{}, 2)
	c.Additional["clipboard.image.compress"] = func(ctx context.Context, raw json.RawMessage) (any, error) {
		select {
		case imageImports <- struct{}{}:
			defer func() { <-imageImports }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		var params struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(raw, &params) != nil || !filepath.IsAbs(params.Path) {
			return nil, board.ErrInvalid
		}
		path, err := pasteimage.File(params.Path)
		return map[string]string{"path": path}, err
	}
	c.Additional["board.attachment.import"] = func(ctx context.Context, raw json.RawMessage) (any, error) {
		select {
		case imageImports <- struct{}{}:
			defer func() { <-imageImports }()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		var params struct {
			Path  string `json:"path"`
			Kind  string `json:"kind"`
			Name  string `json:"name"`
			Scope string `json:"scope"`
		}
		if json.Unmarshal(raw, &params) != nil || !filepath.IsAbs(params.Path) {
			return nil, &control.Fault{Code: "invalid_params", Message: "Choose a file"}
		}
		store, err := s.scopedBoard(params.Scope)
		if err != nil {
			log.Printf("board.attachment.import scope=%q: %v", params.Scope, err)
			return nil, err
		}
		var attachment board.Attachment
		if params.Kind == "file" {
			attachment, err = store.ImportFileNamed(params.Path, params.Name)
			if err != nil {
				log.Printf("board.attachment.import file=%q name=%q: %v", params.Path, params.Name, err)
			}
			switch {
			case err == nil:
				return attachment, nil
			case errors.Is(err, board.ErrTooLarge):
				return nil, &control.Fault{Code: "too_large", Message: "Use a file up to 8 MB"}
			case errors.Is(err, board.ErrEmpty):
				return nil, &control.Fault{Code: "empty_file", Message: "Empty files cannot be attached"}
			case os.IsPermission(err):
				return nil, &control.Fault{Code: "permission_denied", Message: "No permission to read this file"}
			case os.IsNotExist(err):
				return nil, &control.Fault{Code: "not_found", Message: "File not found"}
			default:
				return nil, &control.Fault{Code: "invalid_params", Message: "Could not attach file"}
			}
		}
		attachment, err = store.ImportAttachmentNamed(params.Path, params.Name)
		if err != nil {
			log.Printf("board.attachment.import image=%q: %v", params.Path, err)
		}
		if errors.Is(err, board.ErrTooLarge) {
			return nil, &control.Fault{Code: "too_large", Message: "Use a PNG, JPEG or WebP image up to 8 MB"}
		}
		if err != nil {
			return nil, &control.Fault{Code: "invalid_params", Message: "Use a PNG, JPEG or WebP image up to 8 MB"}
		}
		return attachment, nil
	}
	c.Additional["board.icon"] = func(_ context.Context, raw json.RawMessage) (any, error) {
		var params struct {
			Path string `json:"path"`
		}
		if json.Unmarshal(raw, &params) != nil {
			return nil, &control.Fault{Code: "invalid_params", Message: "Choose an image"}
		}
		icon, err := projectIcon(params.Path)
		if err != nil {
			return nil, &control.Fault{Code: "invalid_params", Message: "Choose a PNG or JPEG image"}
		}
		return map[string]string{"icon": icon}, nil
	}
	for _, method := range []string{"board.call", "board.local.call", "board.agent.call"} {
		boardService := boardClient{s: s, local: method != "board.call"}
		c.Additional[method] = func(ctx context.Context, raw json.RawMessage) (any, error) {
			var params struct {
				Method string          `json:"method"`
				Path   string          `json:"path"`
				Body   json.RawMessage `json:"body,omitempty"`
				Scope  string          `json:"scope"`
			}
			if json.Unmarshal(raw, &params) != nil {
				return nil, &control.Fault{Code: "invalid_params", Message: "Invalid board request"}
			}
			params.Path = board.NormalizeWorkspacePath(params.Path)
			var body any
			if len(params.Body) > 0 && string(params.Body) != "null" {
				body = params.Body
			}
			service := boardService
			service.scope = params.Scope
			if method == "board.agent.call" {
				if !boardScopeID.MatchString(params.Scope) {
					return nil, board.ErrInvalid
				}
				store := board.Store{Home: s.home, Role: "local", Namespace: params.Scope}
				service.store, service.scope = &store, ""
				if knowledgePath.MatchString(params.Path) || mainPath.MatchString(params.Path) {
					return nil, board.ErrInvalid
				}
			}
			// A Mac agent's own writes stay in its scoped board.
			callMethod := params.Method
			if method == "board.agent.call" {
				callMethod = ""
			}
			remote := service.forCall(callMethod, params.Path)
			if !remote.local && params.Method == http.MethodPost && sessionCreatePath.MatchString(params.Path) {
				if err := c.EnsureStartedForLaunch(ctx); err != nil {
					return nil, err
				}
			}
			if !remote.local && params.Method == "POST" && mainPostPath.MatchString(params.Path) {
				var fields map[string]any
				if json.Unmarshal(params.Body, &fields) == nil && fields != nil {
					fields["telemetry_preferences"] = telemetry.Preferences()
					body = fields
				}
			}
			// FEN-294: images pasted into the main channel were imported
			// into this Mac's board; the channel and its owner agent are on
			// the cloud computer, so send the files there first. The same
			// goes for a new request or follow-up (FEN-332), such as
			// `fen session steer --attach`.
			if !remote.local && body != nil {
				if local, err := s.scopedBoard(params.Scope); err == nil {
					if err := pushWriteAttachments(ctx, remote, local, params.Method, params.Path, params.Body); err != nil {
						return nil, err
					}
				}
			}
			if !remote.local && method == "board.local.call" && params.Method == http.MethodPost && mainPostPath.MatchString(params.Path) {
				// FEN-1132: the person sent a message or pressed Retry on one
				// that was not sent; try the cloud computer now instead of
				// waiting out the reconnect backoff (rate limited there).
				s.retryCloudNow()
			}
			if !remote.local && method == "board.local.call" && params.Method != http.MethodGet {
				s.boardCloudWrites.Add(1)
				defer s.boardCloudWrites.Add(1)
			}
			op := boardOperation(params.Method, params.Path)
			if op == "" || method == "board.agent.call" {
				return remote.call(ctx, params.Method, params.Path, body)
			}
			started := time.Now()
			result, err := remote.call(ctx, params.Method, params.Path, body)
			recordBoardOperationResult(s.home, op, params.Path, result, started, err)
			return result, err
		}
	}
	c.Additional["account.organizations"] = func(ctx context.Context, _ json.RawMessage) (any, error) {
		return s.account.Organizations(ctx)
	}
	starter := &boardLauncher{s: s, c: c, board: client}
	c.Additional["board.session"] = func(ctx context.Context, raw json.RawMessage) (any, error) {
		var params struct {
			Project string `json:"project"`
			Number  int    `json:"number"`
			Scope   string `json:"scope"`
		}
		if json.Unmarshal(raw, &params) != nil {
			return nil, board.ErrInvalid
		}
		localStore, err := s.scopedBoard(params.Scope)
		if err != nil {
			return nil, err
		}
		op := cloudops.Operation{Kind: "thread_session", Project: params.Project, RequestNumber: params.Number}
		if err := op.Validate(); err != nil {
			return nil, err
		}
		if request, err := localStore.Request(params.Project, params.Number); err == nil && len(request.Runs) > 0 && request.Runs[len(request.Runs)-1].Location == "local" {
			exe, err := os.Executable()
			if err != nil {
				return nil, err
			}
			s.mu.Lock()
			core := s.boardCore
			s.mu.Unlock()
			if core == nil {
				return nil, &control.Fault{Code: "not_ready", Message: "Session service is starting", Retryable: true}
			}
			terminal, err := (threadMacExecutor{home: s.home, exe: exe, core: core, store: localStore}).threadSession(ctx, params.Project, params.Number)
			if err != nil {
				return nil, err
			}
			return map[string]any{"terminal": terminal, "location": "local"}, nil
		}
		s.mu.Lock()
		channel := s.channel
		s.mu.Unlock()
		if channel == nil {
			return nil, &control.Fault{Code: "not_ready", Message: "Connecting to the cloud computer", Retryable: true}
		}
		transport, err := channel.get(ctx)
		if err != nil {
			return nil, err
		}
		if err := transport.Ready(ctx); err != nil {
			return nil, err
		}
		if !transport.Supports(terminalstream.CapabilityThreadSession) {
			return nil, &control.Fault{Code: "not_ready", Message: "The cloud computer is updating", Retryable: true}
		}
		rawTerminal, err := transport.Operate(ctx, op)
		if err != nil {
			return nil, err
		}
		return map[string]any{"terminal": json.RawMessage(rawTerminal), "location": "cloud"}, nil
	}
	// sessions.local_folder gives the desktop window the working directory
	// for an agent session it starts on this Mac ("" keeps the home folder).
	c.Additional["sessions.local_folder"] = func(ctx context.Context, raw json.RawMessage) (any, error) {
		var params struct {
			Agent string `json:"agent"`
			Name  string `json:"name"`
		}
		if json.Unmarshal(raw, &params) != nil {
			return nil, &control.Fault{Code: "invalid_params", Message: "Invalid session"}
		}
		dir, err := desktopLocalFolder(ctx, s.home, params.Agent, params.Name)
		if err != nil {
			return nil, &control.Fault{Code: "invalid_params", Message: "The session folder could not be prepared"}
		}
		return map[string]string{"directory": dir}, nil
	}
	// sessions.start opens a session on the cloud computer from the desktop
	// window's New session: no Mac folder, optionally in a project.
	c.Additional["sessions.start"] = func(ctx context.Context, raw json.RawMessage) (_ any, resultErr error) {
		var params struct {
			Backend           string `json:"backend"`
			ExpectedRuntimeID string `json:"expected_runtime_id"`
			Agent             string `json:"agent"`
			Model             string `json:"model"`
			Project           string `json:"project"`
			Message           string `json:"message"`
		}
		if json.Unmarshal(raw, &params) != nil {
			return nil, &control.Fault{Code: "invalid_params", Message: "Invalid session"}
		}
		targetsFenbase, routeErr := classifyExplicitSessionBackend(params.Backend, params.ExpectedRuntimeID)
		if routeErr != nil {
			return nil, routeErr
		}
		if targetsFenbase {
			fb := s.activeFenbase()
			if fb == nil {
				return nil, fenbaseDisabledFault()
			}
			value, _, err := fb.startSession(ctx, raw)
			return value, err
		}
		if params.Agent != launcher.ShellAgent {
			done := telemetry.BeginOnboarding("session_request", params.Agent)
			defer func() { done(resultErr) }()
		}
		// FEN-749: "shell" is a plain terminal on the cloud computer, with
		// no model, message or project.
		shell := params.Agent == launcher.ShellAgent
		if shell && (params.Model != "" || strings.TrimSpace(params.Message) != "" || params.Project != "") {
			return nil, &control.Fault{Code: "invalid_params", Message: "Invalid session"}
		}
		if (!board.Agents[params.Agent] && !shell) || len(params.Message) > 16000 || len(params.Model) > 80 || strings.ContainsAny(params.Model, "\x00\r\n") {
			return nil, &control.Fault{Code: "invalid_params", Message: "Invalid session"}
		}
		if err := c.EnsureStartedForLaunch(ctx); err != nil {
			return nil, err
		}
		message := strings.TrimSpace(params.Message)
		if params.Project != "" {
			p, err := starter.project(ctx, params.Project)
			if err != nil {
				return nil, &control.Fault{Code: "not_found", Message: "Project not found"}
			}
			intro := fmt.Sprintf("You are working in the %s project", p.Name)
			if p.Repository != "" {
				intro += fmt.Sprintf(" (github.com/%s; use a checkout under ~/repos/%s, cloning it if missing)", p.Repository, p.Repository)
			}
			intro += fmt.Sprintf(". What earlier agents learned about it is in ~/.fen/board/projects/%s/knowledge/; its TASTE.md (how the person likes things) applies to all work, as does ~/.fen/board/knowledge/TASTE.md (the person's taste in all projects; the project's TASTE.md wins where they differ).", p.ID)
			if message == "" {
				message = intro + " Wait for instructions."
			} else {
				message = intro + "\n\n" + message
			}
		}
		id, err := sessionid.Allocate(s.home)
		if err != nil {
			return nil, err
		}
		var arguments []string
		if message != "" {
			arguments = launchArguments(board.Worker{Agent: params.Agent, Model: params.Model}, message)
		} else if params.Model != "" {
			arguments = launchArguments(board.Worker{Agent: params.Agent, Model: params.Model}, "")
			arguments = arguments[:len(arguments)-1]
		}
		if err = starter.launch(ctx, id, params.Agent, arguments); err != nil {
			return nil, &control.Fault{Code: "launch_failed", Message: "The session could not start", Retryable: true}
		}
		return map[string]string{"session_id": id}, nil
	}
}

// boardLauncher hands waiting requests to agents: a new session through the
// same cloud launch as a session started from the iPhone, or the new
// messages to the request's live session.
type boardLauncher struct {
	s     *daemonServices
	c     *controlplane.Controller
	board boardClient
}

func (q *boardLauncher) project(ctx context.Context, id string) (board.Project, error) {
	var p board.Project
	status, data, err := q.board.do(ctx, http.MethodGet, "/v1/projects/"+id, nil)
	if err == nil && status != http.StatusOK {
		err = fmt.Errorf("project unavailable")
	}
	if err == nil {
		err = json.Unmarshal(data, &p)
	}
	return p, err
}

// launch starts the agent on the cloud computer with no Mac folder, as a
// session started from the iPhone does, and records its receipt so the
// session appears in Fennec and `fen attach` reaches it.
func (q *boardLauncher) launch(ctx context.Context, id, agent string, arguments []string) error {
	q.s.mu.Lock()
	channel := q.s.channel
	config := q.s.config
	q.s.mu.Unlock()
	if channel == nil {
		return fmt.Errorf("not connected")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	transport, err := channel.get(ctx)
	if err != nil {
		return err
	}
	raw, err := transport.Operate(ctx, cloudops.Operation{Kind: "launch", Launch: &r.LocalLaunch{ID: id, Agent: agent, LocalDirectory: "/", Device: config.Device, Arguments: arguments}})
	if err != nil {
		return err
	}
	var terminal r.LocalTerminal
	if json.Unmarshal(raw, &terminal) != nil || terminal.ID != id || terminal.Address == "" {
		return fmt.Errorf("invalid launch receipt")
	}
	receipt := launcher.LaunchReceipt{RuntimeID: config.RuntimeID, SessionID: id, Agent: agent, Address: terminal.Address}
	if err = launcher.SaveReceipt(filepath.Join(q.s.home, ".config/fennec/launches"), receipt); err != nil {
		return err
	}
	channel.cachedListing(true)
	return nil
}

// launchArguments are the agent's command-line arguments: the worker's model
// where the agent takes one, then the first message.
func launchArguments(worker board.Worker, message string) []string {
	var arguments []string
	if worker.Model != "" && (worker.Agent == "claude" || worker.Agent == "codex") {
		arguments = append(arguments, "--model", worker.Model)
	}
	return append(arguments, message)
}

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/fenbase"
	"fennec/internal/account"
	"fennec/internal/control"
	"fennec/internal/controlplane"
	"fennec/internal/fenbaselink"
	"fennec/internal/magpieweb"
	"fennec/internal/runta"
	"fennec/internal/terminalstream"
	"net/url"
	"strings"
	"sync"
	"time"
)

// fenbaseControl gives Fennec Desktop and the menu bar the daemon's single
// Fenbase connection to the current context of the shared context file (the
// one fen login and fen context use write). Passwords stay in the private
// credentials file and this process; replies carry redacted servers only.
type fenbaseControl struct {
	fenbaseLocalCore *boardLocalCore
	panelMu          sync.Mutex
	panel            *magpieweb.Local
	panelLink        *fenbaselink.Link
	home             string
	ctx              context.Context
	account          *account.Manager
	services         *daemonServices
	controller       *controlplane.Controller
	enabled          func() bool

	syncMu      sync.Mutex
	cleanupOnce sync.Once

	mu            sync.Mutex
	link          *fenbaselink.Link
	stamp         string
	changed       chan struct{}
	runCtx        context.Context
	runCancel     context.CancelFunc
	cachedListing map[string]any
	cachedStamp   string
	cachedRuntime string
	sessionOwners map[string]string
	// localFollowers are the local sessions whose conversation this daemon
	// is uploading to the server.
	localFollowers map[string]bool
	// loginTerminals are the agent sign-ins the server is running, by
	// context and login ID.
	loginTerminals map[string]string
	// launches are the sessions.start requests in progress or answered, by
	// the caller's request identifier (FEN-1388).
	launches map[string]*fenbaseLaunch
	// agentLocations is where each agent last ran, by runtime and agent.
	agentLocations map[string]string
	// listingPayload is the server's last session listing; until
	// listingLaunchedUntil it also holds a session this daemon just launched.
	listingPayload       []byte
	listingRuntime       string
	listingLaunchedUntil time.Time
	// stream is Fennec's terminal transport on the connection streamClient;
	// streamServed is whether that server serves it, once asked.
	streamClient *fenbase.Client
	stream       *terminalstream.Transport
	streamServed *bool
	// streamLaunches is whether it also runs launch operations.
	streamLaunches bool
	// offeredLaunches are the new sessions sessions.start has named whose
	// viewers have not connected yet, by session.
	offeredLaunches map[string]fenbaseOfferedLaunch
	// preparedClient is the connection whose stream was opened ahead of use.
	preparedClient *fenbase.Client
}

func fenbaseDisabledFault() error {
	return &control.Fault{Code: "fenbase_disabled", Message: "Fenbase is disabled"}
}

func fenbaseHostedDisabledFault() error {
	return &control.Fault{Code: "fenbase_hosted_disabled", Message: "Hosted Fenbase creation is disabled"}
}

func (h *fenbaseControl) isEnabled() bool {
	return h != nil && h.enabled != nil && h.enabled()
}

func installFenbase(ctx context.Context, services *daemonServices, controller *controlplane.Controller, settings *desktopSettings) *fenbaseControl {
	enabled := func() bool {
		return settings != nil && settings.fenbaseEnabled()
	}
	h := &fenbaseControl{
		home:       services.home,
		ctx:        ctx,
		account:    controller.Account,
		services:   services,
		controller: controller,
		enabled:    enabled,
		changed:    make(chan struct{}),
	}
	controller.SetFenbase(enabled, nil, nil)
	controller.FenbaseSessionOwned = h.ownsSession
	controller.Additional["fenbase.status"] = h.status
	controller.Additional["fenbase.connect"] = h.connect
	controller.Additional["fenbase.use"] = h.use
	controller.Additional["fenbase.select"] = h.selectService
	controller.Additional["fenbase.logout"] = h.logout
	controller.Additional["fenbase.reload"] = h.reloadHandler
	controller.Additional["fenbase.call"] = h.call
	controller.Additional["fenbase.terminal.plan"] = h.terminalPlan
	controller.Additional["fenbase.hosted.create"] = h.hostedCreate
	if h.isEnabled() {
		h.syncEnabled()
	}
	return h
}

func (h *fenbaseControl) syncEnabled() {
	h.syncMu.Lock()
	defer h.syncMu.Unlock()
	if !h.isEnabled() {
		if h.services != nil {
			h.services.setFenbase(nil)
		}
		if h.controller != nil {
			h.controller.SetFenbase(h.isEnabled, nil, nil)
		}
		h.disableAndDisconnect()
		return
	}
	h.ensureRunContext()
	h.cleanupOnce.Do(func() {
		go func() {
			<-h.ctx.Done()
			h.disableAndDisconnect()
		}()
	})
	if h.services != nil {
		h.services.setFenbase(h)
	}
	if h.controller != nil {
		h.controller.SetFenbase(h.isEnabled, h.active, h.handleSession)
	}
	h.reload()
}

func (h *fenbaseControl) ensureRunContext() context.Context {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.runCtx == nil || h.runCtx.Err() != nil {
		base := h.ctx
		if base == nil {
			base = context.Background()
		}
		h.runCtx, h.runCancel = context.WithCancel(base)
	}
	return h.runCtx
}

// disableAndDisconnect cancels every in-flight Fenbase wait/poll/call,
// disconnects the active Link, clears the Fenbase session list cache, and
// leaves credentials/config files and remote sessions untouched.
func (h *fenbaseControl) disableAndDisconnect() {
	h.panelMu.Lock()
	if h.panel != nil {
		h.panel.Close()
		h.panel = nil
		h.panelLink = nil
	}
	h.panelMu.Unlock()
	h.mu.Lock()
	cancel := h.runCancel
	h.runCtx, h.runCancel = nil, nil
	previous := h.link
	h.link, h.stamp = nil, ""
	h.cachedListing, h.cachedStamp, h.cachedRuntime = nil, "", ""
	changed := h.changed
	h.changed = make(chan struct{})
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if changed != nil {
		close(changed)
	}
	if previous != nil {
		previous.Close()
	}
}

func (h *fenbaseControl) reloadHandler(context.Context, json.RawMessage) (any, error) {
	if !h.isEnabled() {
		return nil, fenbaseDisabledFault()
	}
	h.reload()
	return h.snapshot(), nil
}

func (h *fenbaseControl) replace(link *fenbaselink.Link, stamp string) {
	h.mu.Lock()
	previous := h.link
	h.link, h.stamp = link, stamp
	h.cachedListing, h.cachedStamp, h.cachedRuntime = nil, "", ""
	changed := h.changed
	h.changed = make(chan struct{})
	linkCtx := h.runCtx
	if linkCtx == nil {
		linkCtx = h.ctx
		if linkCtx == nil {
			linkCtx = context.Background()
		}
	}
	h.mu.Unlock()
	h.panelMu.Lock()
	if h.panel != nil {
		h.panel.Close()
		h.panel = nil
		h.panelLink = nil
	}
	h.panelMu.Unlock()
	if changed != nil {
		close(changed)
	}
	if previous != nil {
		previous.Close()
	}
	if link != nil {
		link.Start(linkCtx)
	}
}

func (h *fenbaseControl) cacheSessionListing(runtimeID, stamp string, listing map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.isEnabled() {
		return
	}
	h.cachedListing = listing
	h.cachedStamp = stamp
	h.cachedRuntime = runtimeID
	if h.sessionOwners == nil {
		h.sessionOwners = map[string]string{}
	}
	if terminals, ok := listing["terminals"].([]map[string]any); ok {
		for _, row := range terminals {
			if id, ok := row["id"].(string); ok && id != "" {
				h.sessionOwners[normalizeFenbaseSessionID(id)] = runtimeID
			}
		}
	}
}

func (h *fenbaseControl) recordSessionOwner(sessionID, runtimeID string) {
	norm := normalizeFenbaseSessionID(sessionID)
	if norm == "" || runtimeID == "" {
		return
	}
	h.mu.Lock()
	if h.sessionOwners == nil {
		h.sessionOwners = map[string]string{}
	}
	h.sessionOwners[norm] = runtimeID
	h.mu.Unlock()
}

func (h *fenbaseControl) sessionOwner(sessionID string) (string, bool) {
	norm := normalizeFenbaseSessionID(sessionID)
	if norm == "" {
		return "", false
	}
	h.mu.Lock()
	owner, ok := h.sessionOwners[norm]
	h.mu.Unlock()
	return owner, ok
}

func (h *fenbaseControl) ownsSession(sessionID string) bool {
	_, ok := h.sessionOwner(sessionID)
	return ok
}

func (h *fenbaseControl) cachedSessionListing() (map[string]any, string, string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cachedListing, h.cachedStamp, h.cachedRuntime
}

func (h *fenbaseControl) notifyChanged() {
	h.mu.Lock()
	changed := h.changed
	h.changed = make(chan struct{})
	h.mu.Unlock()
	if changed != nil {
		close(changed)
	}
}

func (h *fenbaseControl) changes() <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.changed == nil {
		h.changed = make(chan struct{})
	}
	return h.changed
}

// reload connects to the current context. The daemon ignores FENBASE_URI and
// FENBASE_CONTEXT: those override one CLI command, not every client.
func (h *fenbaseControl) reload() {
	if !h.isEnabled() {
		h.replace(nil, "")
		return
	}
	stamp := fenbaselink.Stamp(h.home)
	settings, err := fenbaselink.ResolveCurrent(h.home)
	if err != nil {
		h.replace(nil, stamp)
		return
	}
	link, err := fenbaselink.New(settings)
	if err != nil {
		h.replace(nil, stamp)
		return
	}
	h.replace(link, stamp)
}

// reloadIfChanged follows a login or switch the CLI made while this daemon
// missed the fenbase.reload call (for example because it was starting).
func (h *fenbaseControl) reloadIfChanged() {
	if !h.isEnabled() {
		return
	}
	h.mu.Lock()
	stale := h.stamp != fenbaselink.Stamp(h.home)
	h.mu.Unlock()
	if stale {
		h.reload()
	}
}

func (h *fenbaseControl) current() *fenbaselink.Link {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.link
}

type fenbaseContextRow struct {
	Name    string `json:"name"`
	Server  string `json:"server"`
	Current bool   `json:"current"`
}

type fenbaseSnapshot struct {
	Configured bool   `json:"configured"`
	Context    string `json:"context,omitempty"`
	// Selected reports that new sessions start on Context instead of Fennec:
	// the one service choice Desktop, the menu bar, the terminal commands
	// and fen share (FEN-1380).
	Selected bool                `json:"selected"`
	Contexts []fenbaseContextRow `json:"contexts"`
	Status   *fenbaselink.Status `json:"status,omitempty"`
	// Hosting reports whether Runta can create a hosted Fenbase server.
	Hosting string `json:"hosting"`
}

func (h *fenbaseControl) snapshot() fenbaseSnapshot {
	snapshot := fenbaseSnapshot{Hosting: fenbaseHostingState, Contexts: []fenbaseContextRow{}}
	if !h.isEnabled() {
		return snapshot
	}
	if config, err := fenbaselink.LoadConfig(h.home); err == nil {
		snapshot.Context = config.CurrentContext
		snapshot.Selected = fenbaselink.ServiceContext(h.home) != ""
		for _, item := range config.Contexts {
			snapshot.Contexts = append(snapshot.Contexts, fenbaseContextRow{Name: item.Name, Server: item.Server, Current: item.Name == config.CurrentContext})
		}
	}
	if link := h.current(); link != nil {
		status := link.Status()
		snapshot.Configured, snapshot.Status = true, &status
	}
	return snapshot
}

func (h *fenbaseControl) status(context.Context, json.RawMessage) (any, error) {
	if !h.isEnabled() {
		return nil, fenbaseDisabledFault()
	}
	h.reloadIfChanged()
	return h.snapshot(), nil
}

// connect is fen login for Desktop and the menu bar: it verifies the
// connection string, saves it as a context and makes it current.
func (h *fenbaseControl) connect(ctx context.Context, raw json.RawMessage) (any, error) {
	if !h.isEnabled() {
		return nil, fenbaseDisabledFault()
	}
	var params struct {
		URI              string `json:"uri"`
		Server           string `json:"server"`
		Workspace        string `json:"workspace"`
		Username         string `json:"username"`
		Password         string `json:"password"`
		SSH              string `json:"ssh"`
		Name             string `json:"name"`
		InsecureLoopback bool   `json:"insecure_loopback"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return nil, &control.Fault{Code: "invalid_params", Message: "Enter a Fenbase connection string"}
	}
	// UI forms share URI encoding here; the CLI's URI contract is unchanged.
	if params.URI == "" {
		server := strings.TrimSpace(params.Server)
		host, err := url.Parse("fennec://" + server)
		if err != nil || host.Host == "" || host.User != nil || host.Path != "" || host.RawQuery != "" || host.Fragment != "" {
			return nil, &control.Fault{Code: "invalid_params", Message: "Enter a host and optional port"}
		}
		host.User = url.UserPassword(strings.TrimSpace(params.Username), params.Password)
		host.Path = "/" + strings.TrimSpace(params.Workspace)
		if ssh := strings.TrimSpace(params.SSH); ssh != "" {
			host.RawQuery = url.Values{"ssh": {ssh}}.Encode()
		}
		params.URI = host.String()
	}
	settings := fenbaselink.Settings{URI: strings.TrimSpace(params.URI), InsecureLoopback: params.InsecureLoopback, Origin: "manual", Home: h.home}
	if !fenbaselink.HasPassword(settings.URI) {
		return nil, &control.Fault{Code: "invalid_uri", Message: "Use fennec://user:password@host[:port]/workspace"}
	}
	link, err := fenbaselink.New(settings)
	if err != nil {
		return nil, &control.Fault{Code: "invalid_uri", Message: "Use fennec://user:password@host[:port]/workspace"}
	}
	// Verify before saving so a mistyped password never replaces a working
	// connection. A server that is only unreachable right now is kept: the
	// link keeps retrying, as it does after any disconnect.
	verifyCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	link.Start(h.ctx)
	_, verifyErr := link.Wait(verifyCtx)
	link.Close()
	if verifyErr != nil && fenbaselink.Fatal(verifyErr) {
		return nil, &control.Fault{Code: "authentication_failed", Message: "Fenbase rejected this user name or password"}
	}
	if _, err := fenbaselink.Login(h.home, settings.URI, params.Name, params.InsecureLoopback, "manual"); err != nil {
		return nil, &control.Fault{Code: "invalid_params", Message: err.Error()}
	}
	h.reload()
	return h.snapshot(), nil
}

func (h *fenbaseControl) use(_ context.Context, raw json.RawMessage) (any, error) {
	if !h.isEnabled() {
		return nil, fenbaseDisabledFault()
	}
	var params struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.Name == "" {
		return nil, &control.Fault{Code: "invalid_params", Message: "name is required"}
	}
	if err := fenbaselink.Use(h.home, params.Name); err != nil {
		return nil, &control.Fault{Code: "fenbase_context_not_found", Message: err.Error()}
	}
	h.reload()
	return h.snapshot(), nil
}

// selectService is the service switch every client shares: a context name
// sends new sessions to that Fenbase server, an empty name back to Fennec.
// Running sessions stay where they are.
func (h *fenbaseControl) selectService(ctx context.Context, raw json.RawMessage) (any, error) {
	if !h.isEnabled() {
		return nil, fenbaseDisabledFault()
	}
	var params struct {
		Name string `json:"name"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &params) != nil {
		return nil, &control.Fault{Code: "invalid_params", Message: "name must be a string"}
	}
	if params.Name != "" {
		return h.use(ctx, raw)
	}
	if err := fenbaselink.SelectFennec(h.home); err != nil {
		return nil, &control.Fault{Code: "invalid_params", Message: err.Error()}
	}
	// The connection is kept; only waiting session lists must look again.
	h.mu.Lock()
	h.stamp = fenbaselink.Stamp(h.home)
	h.mu.Unlock()
	h.notifyChanged()
	return h.snapshot(), nil
}

// serviceContext is the Fenbase context new sessions go to, or "" for Fennec
// (also while the developer switch is off).
func (h *fenbaseControl) serviceContext() string {
	if !h.isEnabled() {
		return ""
	}
	return fenbaselink.ServiceContext(h.home)
}

// logout forgets a context and its password; without a name, the current one.
func (h *fenbaseControl) logout(_ context.Context, raw json.RawMessage) (any, error) {
	if !h.isEnabled() {
		return nil, fenbaseDisabledFault()
	}
	var params struct {
		Name string `json:"name"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, &control.Fault{Code: "invalid_params", Message: "name must be a string"}
		}
	}
	if params.Name == "" {
		config, err := fenbaselink.LoadConfig(h.home)
		if err != nil {
			return nil, err
		}
		params.Name = config.CurrentContext
	}
	if params.Name == "" {
		return h.snapshot(), nil
	}
	if err := fenbaselink.Delete(h.home, params.Name); err != nil {
		return nil, &control.Fault{Code: "fenbase_context_not_found", Message: err.Error()}
	}
	h.reload()
	return h.snapshot(), nil
}

// call forwards one Fenbase protocol operation over the shared connection.
// Session following stays with fen attach, which owns its cursor.
func (h *fenbaseControl) call(ctx context.Context, raw json.RawMessage) (any, error) {
	if !h.isEnabled() {
		return nil, fenbaseDisabledFault()
	}
	var params struct {
		Operation string          `json:"op"`
		Session   string          `json:"session"`
		Params    json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(raw, &params); err != nil || params.Operation == "" {
		return nil, &control.Fault{Code: "invalid_params", Message: "op is required"}
	}
	if params.Operation == "session.attach" || strings.HasPrefix(params.Operation, "auth.") {
		return nil, &control.Fault{Code: "invalid_params", Message: "operation is not available through fenbase.call"}
	}
	link, _, runCtx, ok := h.activeSessionLink()
	if !ok {
		if !h.isEnabled() {
			return nil, fenbaseDisabledFault()
		}
		return nil, &control.Fault{Code: "fenbase_not_connected", Message: "Connect to Fenbase first"}
	}
	input := any(nil)
	if len(params.Params) > 0 {
		input = params.Params
	}
	callCtx, cancel := h.operationContext(ctx, runCtx, 65*time.Second)
	defer cancel()
	if params.Operation == "providers.local_imports" {
		return h.localImports(callCtx, link, params.Params)
	}
	if params.Operation == "magpie.providers" {
		result, err := h.providers(callCtx, runCtx, link, params.Params)
		if err != nil {
			return nil, providerFault(err)
		}
		return result, nil
	}
	if params.Operation == "agent.account.get" || params.Operation == "agent.account.logout" {
		var request struct {
			Location string `json:"location"`
		}
		_ = json.Unmarshal(params.Params, &request)
		if request.Location == "local" {
			return h.controller.Handlers()[params.Operation](callCtx, params.Params)
		}
		var value map[string]any
		if err := link.Call(callCtx, params.Operation, "", input, &value); err != nil {
			return nil, err
		}
		value["location"] = "cloud"
		return value, nil
	}
	var result json.RawMessage
	if err := link.Call(callCtx, params.Operation, params.Session, input, &result); err != nil {
		if !h.isEnabled() {
			return nil, fenbaseDisabledFault()
		}
		var fault *control.Fault
		if errors.As(err, &fault) {
			return nil, fault
		}
		return nil, &control.Fault{Code: "fenbase_call_failed", Message: err.Error(), Retryable: !fenbaselink.Fatal(err)}
	}
	// A session changed through this call is a change to the listing like
	// one made through sessions.*: without the notice a stopped or deleted
	// session stayed in the sidebar until something else refreshed it.
	switch params.Operation {
	case "session.create", "session.launch", "session.start", "session.stop", "session.delete", "session.archive", "session.unarchive", "session.rename":
		h.notifyChanged()
	}
	return result, nil
}

// fenbaseHostedCreateEnabled gates creating hosted Fenbase servers on Runta
// cloud computers independently of the Fenbase developer switch. It stays off
// until hosted provisioning and cleanup are ready (FEN-1323).
const fenbaseHostedCreateEnabled = false

// fenbaseHostingState reports the effective hosted-create capability in
// fenbase.status.
const fenbaseHostingState = "disabled"

func (h *fenbaseControl) hostedCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	if !h.isEnabled() {
		return nil, fenbaseDisabledFault()
	}
	if !fenbaseHostedCreateEnabled {
		return nil, fenbaseHostedDisabledFault()
	}
	if h.account == nil {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in to Runta first"}
	}
	_, principal, _, ok := h.account.Session()
	if !ok {
		return nil, &control.Fault{Code: "login_required", Message: "Sign in to Runta first"}
	}
	token, isRunta := principal.RuntaToken()
	if !isRunta || strings.TrimSpace(token) == "" {
		return nil, &control.Fault{Code: "runta_account_required", Message: "Sign in to a Runta account to create a hosted Fenbase server"}
	}
	var params struct {
		Name      string `json:"name"`
		Workspace string `json:"workspace"`
		User      string `json:"user"`
		Context   string `json:"context"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, &control.Fault{Code: "invalid_params", Message: "invalid parameters"}
		}
	}
	createCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	result, err := createHostedFenbase(createCtx, h.home, token, hostedCreateOptions{
		Name:      params.Name,
		Workspace: params.Workspace,
		User:      params.User,
		Context:   params.Context,
	})
	if err != nil {
		if runta.BillingRestricted(err) {
			return nil, &control.Fault{Code: "billing_restricted", Message: err.Error()}
		}
		return nil, &control.Fault{Code: "fenbase_hosted_create_failed", Message: err.Error()}
	}
	h.reload()
	return map[string]any{
		"runtime_id": result.RuntimeID,
		"context":    result.Context,
		"server":     result.Server,
		"uri":        result.URI,
		"snapshot":   h.snapshot(),
	}, nil
}

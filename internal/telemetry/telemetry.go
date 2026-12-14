// Package telemetry sends Fennec's usage events (FEN-785). After sign-in
// they carry the Fennec account ID (user_id); never an email or name.
//
// It is public so anyone can check what is collected: the events and fields
// are listed in website/deploy/telemetry-schema.json, explained in
// docs/telemetry.md, and the receiver (website/deploy/telemetry.js) drops
// anything else. Telemetry is on by default. It is off, and nothing is sent or
// queued, while settings.json has "no_telemetry": true, FENNEC_TELEMETRY is
// "off", or DO_NOT_TRACK is set. Turning it off deletes the install ID.
//
// Events never carry free text: every text field is one of the schema's
// values, errors are reduced to a kind with ErrorKind, and nothing about the
// account, files, prompts or messages is ever passed in.
package telemetry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Schema is the telemetry-schema.json version this client is built with.
const Schema = 2

const (
	defaultURL    = "https://runfennec.com/api/telemetry"
	maxBatch      = 20
	maxQueue      = 200
	flushInterval = 15 * time.Second
	enabledTTL    = 5 * time.Second
)

// Fields are an event's own fields (see telemetry-schema.json). Values are
// strings from the schema's lists, numbers or booleans.
type Fields map[string]any

// Options configure the process-wide sender.
type Options struct {
	// Home is the user's home directory, where settings.json and the install
	// ID live (~/.config/fennec).
	Home string
	// Client is menubar, desktop, ios, cli or cloud.
	Client string
	// Version is the Fennec version; Channel is derived from it.
	Version string
	// URL overrides the receiver (tests).
	URL string
	// Env optionally overrides the Runta backend environment ("prod" or "integration").
	// When empty, it is derived from FENNEC_RUNTA_ENV, settings.json, or cloud preferences.
	Env   string
	Cloud bool
}

type sender struct {
	mu              sync.Mutex
	opts            Options
	url             string
	session         string
	user            string
	env             string
	explicitEnv     string
	cloudGeneration string
	queue           []map[string]any
	wake            chan struct{}
	started         bool
	checkedAt       time.Time
	enabled         bool
	client          *http.Client
	// held are sign-in events waiting for the account ID (RecordWhenSignedIn).
	held               []heldEvent
	heldTimer          *time.Timer
	onboardingPrevious time.Time
}

type heldEvent struct {
	client string
	event  string
	fields Fields
}

var global = &sender{wake: make(chan struct{}, 1), client: &http.Client{Timeout: 10 * time.Second}}

// Configure sets up the process-wide sender. Events recorded before it are
// dropped. Calling it again replaces the options.
func Configure(opts Options) {
	global.configure(opts)
}

// Record queues an event for sending, unless telemetry is off.
func Record(event string, fields Fields) {
	global.record("", event, fields)
}

// RecordFrom queues an event on behalf of another part of Fennec on this
// device (the menu bar panel or the Desktop window), which hands its events
// to the local service instead of sending them itself.
func RecordFrom(client, event string, fields Fields) {
	if event == "onboarding_action" || event == "onboarding_step" || event == "agent_cloud_toggle" {
		recordWhenSignedIn(client, event, fields)
		return
	}
	global.record(client, event, fields)
}

// Operation records operation_finished for op, started at started, with err's
// kind when it failed. extra adds fields such as first or route.
func Operation(op string, started time.Time, err error, extra Fields) {
	fields := Fields{"op": op, "duration_ms": time.Since(started).Milliseconds()}
	for k, v := range extra {
		fields[k] = v
	}
	switch kind := ErrorKind(err); {
	case err == nil:
		fields["outcome"] = "ok"
	case kind == "timeout":
		fields["outcome"], fields["error"] = "timeout", kind
	case kind == "canceled":
		fields["outcome"], fields["error"] = "canceled", kind
	default:
		fields["outcome"], fields["error"] = "failed", kind
	}
	AddRPCCode(fields, err)
	Record("operation_finished", fields)
}

// Enabled reports whether telemetry is on for this process.
func Enabled() bool {
	return global.isEnabled()
}

// Reload refreshes the cached switch and drops queued events when disabled.
// It does not cancel a batch already taken by flush or an in-flight request.
func Reload() {
	global.mu.Lock()
	global.checkedAt = time.Time{}
	global.mu.Unlock()
	global.isEnabled()
}

// Flush sends what is queued now and waits for it (up to ctx).
func Flush(ctx context.Context) {
	global.flush(ctx)
}

func (s *sender) configure(opts Options) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts = opts
	s.url = receiverURL(opts.URL)
	if opts.Env != "" {
		s.env = EnvFromAPI(opts.Env)
		s.explicitEnv = s.env
	} else {
		s.env = ""
		s.explicitEnv = ""
	}
	if s.session == "" {
		s.session = newID()
	}
	s.checkedAt = time.Time{}
	if !s.started && s.url != "" {
		s.started = true
		go s.loop()
	}
}

func receiverURL(override string) string {
	if override != "" {
		return override
	}
	if v, ok := os.LookupEnv("FENNEC_TELEMETRY_URL"); ok {
		return strings.TrimSpace(v)
	}
	if testing.Testing() {
		return ""
	}
	return defaultURL
}

func (s *sender) record(client, event string, fields Fields) {
	if !s.isEnabled() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recordLocked(client, event, fields)
}

func (s *sender) recordLocked(client, event string, fields Fields) {
	if s.url == "" || s.opts.Client == "" {
		return
	}
	if event == "onboarding_action" {
		if s.user == "" {
			return
		}
		copy := Fields{}
		for k, v := range fields {
			copy[k] = v
		}
		now := time.Now()
		copy["retry_delay_ms"] = int64(-1)
		if !s.onboardingPrevious.IsZero() {
			copy["retry_delay_ms"] = now.Sub(s.onboardingPrevious).Milliseconds()
		}
		s.onboardingPrevious = now
		fields = copy
	}
	id := installID(s.opts.Home, true)
	if id == "" {
		return
	}
	if client == "" {
		client = s.opts.Client
	}
	env := s.env
	if env == "" {
		env = "prod"
	}
	e := map[string]any{
		"event": event, "schema": Schema, "client": client,
		"env":     env,
		"version": s.opts.Version, "channel": Channel(s.opts.Version),
		"os": osName(), "arch": runtime.GOARCH,
		"install_id": id, "session_id": s.session,
		"occurred_at_ms":  time.Now().UnixMilli(),
		"instrumentation": 1,
	}
	if s.user != "" {
		e["user_id"] = s.user
	}
	for k, v := range fields {
		if k == "target_version" {
			version, ok := v.(string)
			if event == "operation_finished" && fields["op"] == "update_check" && ok && numericReleaseVersion.MatchString(version) {
				e[k] = version
			}
			continue
		}
		if _, common := e[k]; !common && k != "user_id" && (safeValue(v) || safeTraceValue(k, v)) {
			e[k] = v
		}
	}
	if event == "preparation_usable" || event == "preparation_step" {
		for _, key := range []string{"install_id", "session_id", "user_id", "project_id", "message_id", "run_id"} {
			delete(e, key)
		}
	}
	if len(s.queue) >= maxQueue {
		s.queue = s.queue[1:]
	}
	s.queue = append(s.queue, e)
	if len(s.queue) >= maxBatch {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
}

func (s *sender) isEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.opts.Cloud && time.Since(s.checkedAt) < enabledTTL {
		return s.enabled
	}
	s.enabled = settingEnabled(s.opts.Home)
	if s.opts.Cloud {
		prefs := cloudPreferences(s.opts.Home)
		if s.cloudGeneration != prefs.Generation {
			s.queue = nil
			s.cloudGeneration = prefs.Generation
		}
		s.enabled = s.enabled && prefs.Enabled
		s.user = prefs.UserID
		if prefs.Env != "" {
			s.env = EnvFromAPI(prefs.Env)
		} else if s.explicitEnv != "" {
			s.env = s.explicitEnv
		} else {
			s.env = settingsEnv(s.opts.Home)
		}
	} else if s.explicitEnv != "" {
		s.env = s.explicitEnv
	} else {
		s.env = settingsEnv(s.opts.Home)
	}
	s.checkedAt = time.Now()
	if !s.enabled {
		s.held = nil
		if s.heldTimer != nil {
			s.heldTimer.Stop()
			s.heldTimer = nil
		}
		s.onboardingPrevious = time.Time{}
		s.queue = nil
		removeInstallID(s.opts.Home)
	}
	return s.enabled
}

func (s *sender) loop() {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
		case <-s.wake:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		s.flush(ctx)
		cancel()
	}
}

func (s *sender) flush(ctx context.Context) {
	for {
		if !s.isEnabled() {
			return
		}
		s.mu.Lock()
		url := s.url
		n := min(len(s.queue), maxBatch)
		batch := append([]map[string]any(nil), s.queue[:n]...)
		s.queue = s.queue[n:]
		s.mu.Unlock()
		if n == 0 || url == "" {
			return
		}
		body, err := json.Marshal(map[string]any{"events": batch})
		if err != nil {
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "fennec-telemetry")
		resp, err := s.client.Do(req)
		if err != nil {
			// Telemetry is best effort: a failed batch is dropped, not retried,
			// so being offline never builds up a backlog.
			return
		}
		resp.Body.Close()
	}
}

// settingEnabled reads the switch from the environment and settings.json.
func settingEnabled(home string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FENNEC_TELEMETRY"))) {
	case "off", "0", "false", "no":
		return false
	}
	if v := strings.TrimSpace(os.Getenv("DO_NOT_TRACK")); v != "" && v != "0" {
		return false
	}
	if home == "" {
		return true
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config/fennec/settings.json"))
	if err != nil || len(raw) > 1<<20 {
		return true
	}
	var prefs struct {
		NoTelemetry bool `json:"no_telemetry"`
	}
	if json.Unmarshal(raw, &prefs) != nil {
		return true
	}
	return !prefs.NoTelemetry
}

// SettingEnabled reports the switch as stored for home (and the environment).
func SettingEnabled(home string) bool { return settingEnabled(home) }

func idPath(home string) string { return filepath.Join(home, ".config/fennec/telemetry-id") }

// installID returns this install's random ID, making it when create is set.
func installID(home string, create bool) string {
	if home == "" {
		return ""
	}
	path := idPath(home)
	if raw, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(raw)); validID(id) {
			return id
		}
	}
	if !create {
		return ""
	}
	id := newID()
	if os.MkdirAll(filepath.Dir(path), 0o700) != nil {
		return ""
	}
	tmp := fmt.Sprintf("%s.%d.tmp", path, os.Getpid())
	if os.WriteFile(tmp, []byte(id+"\n"), 0o600) != nil || os.Rename(tmp, path) != nil {
		_ = os.Remove(tmp)
		return ""
	}
	return id
}

func removeInstallID(home string) {
	if home != "" {
		_ = os.Remove(idPath(home))
	}
}

// newID is a random version 4 UUID.
func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func validID(id string) bool {
	if len(id) != 36 || id[14] != '4' {
		return false
	}
	for i, r := range id {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdef", r) {
				return false
			}
		}
	}
	return strings.ContainsRune("89ab", rune(id[19]))
}

// Channel is stable, nightly or dev for a Fennec version string.
func Channel(version string) string {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	switch {
	case strings.Contains(v, "-nightly"):
		return "nightly"
	case v == "" || v == "dev" || strings.Contains(v, "-") || strings.Contains(v, "+"):
		return "dev"
	default:
		return "stable"
	}
}

var numericReleaseVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,10}$`)

var schemaWord = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)

func safeTraceValue(key string, value any) bool {
	if key != "project_id" && key != "message_id" && key != "run_id" {
		return false
	}
	id, ok := value.(string)
	return ok && validID(id)
}

// safeValue keeps only what the schema allows a field to be: a short
// lower-case word from its lists, a number or a boolean. Free text such as an
// error message or a path is dropped here, before it leaves the device.
func safeValue(v any) bool {
	switch v := v.(type) {
	case string:
		return schemaWord.MatchString(v)
	case bool, int, int32, int64, uint, uint32, uint64, float32:
		return true
	case float64:
		return !math.IsNaN(v) && !math.IsInf(v, 0)
	}
	return false
}

func osName() string {
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		return runtime.GOOS
	}
	return ""
}

// Identity is what a person can hand us with a bug report so we can find
// their events: the install ID and this run's session ID. Signed-in events
// also carry the account ID; these cover signed-out ones too.
type Identity struct {
	Instrumentation int    `json:"instrumentation"`
	Enabled         bool   `json:"enabled"`
	InstallID       string `json:"install_id,omitempty"`
	SessionID       string `json:"session_id,omitempty"`
}

// Current returns this process's identity. While telemetry is off it has no
// IDs, because none are kept.
func Current() Identity {
	if !global.isEnabled() {
		return Identity{Instrumentation: 1}
	}
	global.mu.Lock()
	defer global.mu.Unlock()
	return Identity{Instrumentation: 1, Enabled: true, InstallID: installID(global.opts.Home, true), SessionID: global.session}
}

// InstallID is the install ID stored for home, or "" when there is none
// (telemetry off, or nothing recorded yet).
func InstallID(home string) string {
	if !settingEnabled(home) {
		return ""
	}
	return installID(home, false)
}

var accountID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// SetUser sets the signed-in Fennec account ID that later events carry as
// user_id (schema 2), or clears it with "" on sign-out. Only a lower-case
// UUID is kept; nothing else about the account is ever sent.
func SetUser(id string) {
	id = strings.ToLower(strings.TrimSpace(id))
	if !accountID.MatchString(id) {
		id = ""
	}
	global.mu.Lock()
	if global.user != id {
		global.onboardingPrevious = time.Time{}
	}
	global.user = id
	global.mu.Unlock()
	releaseHeld()
}

// signInWait is how long RecordWhenSignedIn waits for the account ID.
var signInWait = 2 * time.Minute

// RecordWhenSignedIn records a sign-in's own event once SetUser gives the
// account ID, so it carries user_id like the events after it (FEN-1115: a
// Mac's sign-in used to be sent a moment before the ID was read, so it could
// not be joined to the steps after it by account). Already known, it is
// recorded now; if the ID does not come within signInWait, or the account is
// cleared, account-required events are discarded rather than sent anonymously.
func RecordWhenSignedIn(event string, fields Fields) {
	recordWhenSignedIn("", event, fields)
}

func recordWhenSignedIn(client, event string, fields Fields) {
	if !Enabled() {
		return
	}
	global.mu.Lock()
	if global.user != "" {
		global.recordLocked(client, event, fields)
		global.mu.Unlock()
		return
	}
	if len(global.held) >= maxQueue {
		global.held = global.held[1:]
	}
	global.held = append(global.held, heldEvent{client: client, event: event, fields: fields})
	if global.heldTimer == nil {
		global.heldTimer = time.AfterFunc(signInWait, releaseHeld)
	}
	global.mu.Unlock()
}

func releaseHeld() {
	if !Enabled() {
		return
	}
	global.mu.Lock()
	defer global.mu.Unlock()
	user := global.user
	held := global.held
	global.held = nil
	if global.heldTimer != nil {
		global.heldTimer.Stop()
		global.heldTimer = nil
	}
	for _, h := range held {
		// Account-bearing onboarding and successful login events must never
		// fall back to anonymous rows after timeout or sign-out.
		if user == "" && (strings.HasPrefix(h.event, "onboarding_") || h.event == "agent_cloud_toggle" || (h.event == "operation_finished" && h.fields["op"] == "login" && h.fields["outcome"] == "ok")) {
			continue
		}
		global.recordLocked(h.client, h.event, h.fields)
	}
}

// EnvFromAPI maps a Runta API URL, hostname, or environment name to the
// telemetry routing environment ("integration" or "prod").
func EnvFromAPI(apiOrEnv string) string {
	v := strings.ToLower(strings.TrimSpace(apiOrEnv))
	switch v {
	case "", "prod", "production":
		return "prod"
	case "integration", "int":
		return "integration"
	}
	if !strings.Contains(v, "://") {
		v = "https://" + v
	}
	parsed, err := url.Parse(v)
	if err != nil {
		return "prod"
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "runta.xyz" || strings.HasSuffix(host, ".runta.xyz") {
		return "integration"
	}
	return "prod"
}

// SetEnv updates the active Runta backend environment used for routing
// telemetry to fennec_telemetry (prod) or fennec_telemetry_integration.
func SetEnv(apiOrEnv string) {
	env := EnvFromAPI(apiOrEnv)
	global.mu.Lock()
	global.env = env
	global.explicitEnv = env
	global.mu.Unlock()
}

func settingsEnv(home string) string {
	if override := strings.TrimSpace(os.Getenv("FENNEC_RUNTA_ENV")); override != "" {
		return EnvFromAPI(override)
	}
	if home == "" {
		return "prod"
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config/fennec/settings.json"))
	if err != nil || len(raw) > 1<<20 {
		return "prod"
	}
	var prefs struct {
		Environment string `json:"environment"`
	}
	if json.Unmarshal(raw, &prefs) != nil {
		return "prod"
	}
	return EnvFromAPI(prefs.Environment)
}

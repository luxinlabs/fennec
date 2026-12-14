package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type schemaFile struct {
	Schema  int                 `json:"schema"`
	Common  map[string]string   `json:"common"`
	Routing map[string]string   `json:"routing"`
	Enums   map[string][]string `json:"enums"`
	Events  map[string]struct {
		Fields map[string]string `json:"fields"`
	} `json:"events"`
}

func loadSchema(t *testing.T) schemaFile {
	t.Helper()
	raw, err := os.ReadFile("../../website/deploy/telemetry-schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var s schemaFile
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// checkEvent fails when e has anything the receiver would drop.
func checkEvent(t *testing.T, s schemaFile, e map[string]any) {
	t.Helper()
	name, _ := e["event"].(string)
	spec, ok := s.Events[name]
	if !ok {
		t.Fatalf("event %q is not in the schema", name)
	}
	for field, value := range e {
		_, common := s.Common[field]
		_, routing := s.Routing[field]
		if common || routing {
			if values, isEnum := s.Enums[field]; isEnum && !slices.Contains(values, value.(string)) {
				t.Fatalf("%s.%s = %v is not a schema value", name, field, value)
			}
			continue
		}
		kind, ok := spec.Fields[field]
		if !ok {
			t.Fatalf("%s.%s is not in the schema", name, field)
		}
		switch {
		case kind == "number":
			if _, ok := value.(float64); !ok {
				t.Fatalf("%s.%s = %v is not a number", name, field, value)
			}
		case kind == "release_version":
			if v, ok := value.(string); !ok || !regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,10}$`).MatchString(v) {
				t.Fatalf("%s.%s = %v is not a numeric release version", name, field, value)
			}
		case kind == "bool":
			if _, ok := value.(bool); !ok {
				t.Fatalf("%s.%s = %v is not a bool", name, field, value)
			}
		case strings.HasPrefix(kind, "enum:"):
			if v, _ := value.(string); !slices.Contains(s.Enums[strings.TrimPrefix(kind, "enum:")], v) {
				t.Fatalf("%s.%s = %v is not a schema value", name, field, value)
			}
		}
	}
}

type receiver struct {
	mu     sync.Mutex
	events []map[string]any
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	var body struct {
		Events []map[string]any `json:"events"`
	}
	raw, _ := io.ReadAll(req.Body)
	_ = json.Unmarshal(raw, &body)
	r.mu.Lock()
	r.events = append(r.events, body.Events...)
	r.mu.Unlock()
	w.WriteHeader(http.StatusAccepted)
}

func (r *receiver) take() []map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.events
	r.events = nil
	return out
}

func setup(t *testing.T) (*receiver, string) {
	t.Helper()
	t.Setenv("FENNEC_TELEMETRY", "")
	t.Setenv("DO_NOT_TRACK", "")
	r := &receiver{}
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	home := t.TempDir()
	Configure(Options{Home: home, Client: "menubar", Version: "0.5.38", URL: server.URL})
	t.Cleanup(func() { Configure(Options{}) })
	return r, home
}

func TestEventsMatchSchema(t *testing.T) {
	s := loadSchema(t)
	if s.Schema != Schema {
		t.Fatalf("schema version %d, client built for %d", s.Schema, Schema)
	}
	r, home := setup(t)
	Record("app_started", nil)
	Operation("login", time.Now().Add(-time.Second), nil, nil)
	Operation("request", time.Now(), &statusError{503}, Fields{"route": "runtime", "status": 503})
	Operation("project_create", time.Now(), nil, Fields{"first": true})
	Operation("preparation", time.Now(), context.DeadlineExceeded, Fields{"attempts": 2})
	RecordFrom("desktop", "operation_finished", Fields{"op": "channel_open", "outcome": "ok", "duration_ms": 120})
	Record("preparation_failed", Fields{"step": "install_agents", "error": "remote_command", "exit_code": 1, "retrying": true, "attempts": 1, "reason": "exit 1 at /Users/alice/repo"})
	// FEN-902: credential import result and the owner's no-model notice.
	Lifecycle("credential_import", time.Now(), nil, Fields{"step": "no_credentials", "accounts": 0, "magpie": false})
	Lifecycle("owner_notice", time.Now(), nil, Fields{"step": "no_model"})
	Lifecycle("owner_wake_failed", time.Now(), noModel{}, nil)
	Flush(context.Background())
	events := r.take()
	if len(events) != 10 {
		t.Fatalf("got %d events", len(events))
	}
	id, _ := os.ReadFile(filepath.Join(home, ".config/fennec/telemetry-id"))
	for _, e := range events {
		checkEvent(t, s, e)
		if e["install_id"] != strings.TrimSpace(string(id)) || !validID(e["session_id"].(string)) {
			t.Fatalf("ids: %v", e)
		}
	}
	if events[1]["duration_ms"].(float64) < 1000 || events[1]["outcome"] != "ok" {
		t.Fatalf("login: %v", events[1])
	}
	if _, leaked := events[6]["reason"]; leaked {
		t.Fatalf("free text sent: %v", events[6])
	}
	if events[7]["step"] != "no_credentials" || events[7]["accounts"] != float64(0) || events[8]["step"] != "no_model" || events[9]["error"] != "no_model" {
		t.Fatalf("FEN-902 events: %v %v %v", events[7], events[8], events[9])
	}
	if events[2]["error"] != "http_5xx" || events[4]["outcome"] != "timeout" || events[5]["client"] != "desktop" {
		t.Fatalf("kinds: %v %v %v", events[2], events[4], events[5])
	}
}

func TestOffSendsNothingAndForgetsTheInstallID(t *testing.T) {
	r, home := setup(t)
	Record("app_started", nil)
	idFile := filepath.Join(home, ".config/fennec/telemetry-id")
	if _, err := os.Stat(idFile); err != nil {
		t.Fatal("install ID not made")
	}
	if err := os.WriteFile(filepath.Join(home, ".config/fennec/settings.json"), []byte(`{"no_telemetry":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	global.mu.Lock()
	global.checkedAt = time.Time{}
	global.mu.Unlock()
	Record("app_started", nil)
	Flush(context.Background())
	if got := r.take(); len(got) != 0 {
		t.Fatalf("sent while off: %v", got)
	}
	if _, err := os.Stat(idFile); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("install ID kept while off")
	}

	for _, env := range [][2]string{{"FENNEC_TELEMETRY", "off"}, {"DO_NOT_TRACK", "1"}} {
		_ = os.Remove(filepath.Join(home, ".config/fennec/settings.json"))
		t.Setenv(env[0], env[1])
		if SettingEnabled(home) {
			t.Fatalf("%s=%s left telemetry on", env[0], env[1])
		}
		t.Setenv(env[0], "")
	}
	if !SettingEnabled(home) {
		t.Fatal("telemetry should be on by default")
	}
}

type statusError struct{ status int }

func (e *statusError) Error() string   { return "HTTP" }
func (e *statusError) HTTPStatus() int { return e.status }

func TestErrorKind(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, ""},
		{context.DeadlineExceeded, "timeout"},
		{context.Canceled, "canceled"},
		{&json.SyntaxError{}, "decode"},
		{&json.UnmarshalTypeError{}, "decode"},
		{syscall.ENETDOWN, "network"},
		{syscall.ENETUNREACH, "network"},
		{syscall.EHOSTUNREACH, "network"},
		{errors.New("remote: context canceled"), "canceled"},
		{errors.New("remote: context deadline exceeded"), "timeout"},
		{errors.New("remote: no route to host"), "network"},
		{errors.New("remote: no such host"), "network"},
		{&statusError{401}, "auth"},
		{&statusError{402}, "billing"},
		{&statusError{429}, "rate_limited"},
		{&statusError{502}, "http_5xx"},
		{io.EOF, "network"},
		{syscall.ECONNRESET, "network"},
		{syscall.ENOSPC, "disk"},
		{errors.New("exit status 1: /Users/alice/x"), "remote_command"},
		{errors.New("wait: remote command exited without exit status or exit signal: partial output"), "network"},
		{errors.New("something odd"), "unknown"},
	} {
		if got := ErrorKind(c.err); got != c.want {
			t.Errorf("ErrorKind(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	s := loadSchema(t)
	for _, status := range []int{400, 401, 402, 404, 408, 409, 429, 500} {
		if !slices.Contains(s.Enums["error"], StatusKind(status)) {
			t.Errorf("StatusKind(%d) not in schema", status)
		}
	}
}

func TestChannel(t *testing.T) {
	for v, want := range map[string]string{"0.5.38": "stable", "0.5.38-nightly.20261203.abcdef012345": "nightly", "0.3.12032004-dev": "dev", "dev": "dev", "": "dev"} {
		if got := Channel(v); got != want {
			t.Errorf("Channel(%q) = %q, want %q", v, got, want)
		}
	}
}

// TestCallSitesUseSchemaValues scans the Go, Swift, JavaScript and Rust
// sources for the event names and operations they pass, so a typo cannot
// quietly send events the receiver drops.
func TestCallSitesUseSchemaValues(t *testing.T) {
	s := loadSchema(t)
	patterns := map[string]*regexp.Regexp{
		"op":    regexp.MustCompile(`telemetry\.Operation\("([a-z_]+)"|telemetryOp\('([a-z_]+)'|telemetry_op\(\s*"([a-z_]+)"|Telemetry\.operation\("([a-z_]+)"`),
		"event": regexp.MustCompile(`telemetry\.Record(?:From)?\((?:[a-zA-Z.]+, )?"([a-z_]+)"`),
		"route": regexp.MustCompile(`"route":\s*"([a-z_]+)"`),
	}
	found := map[string]int{}
	_ = filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "vendor", "Vendor", "target", ".git", "third_party", "dist", "build":
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(path)
		if (ext != ".go" && ext != ".swift" && ext != ".js" && ext != ".rs") || strings.HasSuffix(path, "_test.go") || strings.Contains(path, "website/deploy") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(raw), "telemetry") {
			return nil
		}
		for kind, re := range patterns {
			for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
				value := ""
				for _, g := range m[1:] {
					if g != "" {
						value = g
					}
				}
				var ok bool
				if kind == "event" {
					_, ok = s.Events[value]
				} else {
					ok = slices.Contains(s.Enums[kind], value)
				}
				if !ok {
					t.Errorf("%s: %s %q is not in telemetry-schema.json", path, kind, value)
				}
				found[kind]++
			}
		}
		return nil
	})
	if found["op"] == 0 || found["event"] == 0 {
		t.Fatalf("found no telemetry call sites: %v", found)
	}
}

func TestCurrentIdentity(t *testing.T) {
	_, home := setup(t)
	id := Current()
	if !id.Enabled || !validID(id.InstallID) || !validID(id.SessionID) || InstallID(home) != id.InstallID {
		t.Fatalf("identity: %+v (stored %q)", id, InstallID(home))
	}
	t.Setenv("FENNEC_TELEMETRY", "off")
	global.mu.Lock()
	global.checkedAt = time.Time{}
	global.mu.Unlock()
	if off := Current(); off.Enabled || off.InstallID != "" || off.SessionID != "" || InstallID(home) != "" {
		t.Fatalf("identity while off: %+v", off)
	}
}

func TestSignedInEventsCarryTheAccountID(t *testing.T) {
	r, _ := setup(t)
	defer SetUser("")
	user := "0192F3A4-5B6C-7D8E-9F01-23456789ABCD"
	Record("app_started", nil)
	SetUser(user)
	Record("app_started", nil)
	SetUser("alice@example.com")
	Record("app_started", nil)
	SetUser(user)
	SetUser("")
	Record("app_started", nil)
	Flush(context.Background())
	events := r.take()
	if len(events) != 4 {
		t.Fatalf("events: %v", events)
	}
	s := loadSchema(t)
	for i, e := range events {
		checkEvent(t, s, e)
		want := ""
		if i == 1 {
			want = strings.ToLower(user)
		}
		if got, _ := e["user_id"].(string); got != want {
			t.Fatalf("event %d user_id = %q, want %q", i, got, want)
		}
	}
}

func TestEnvRouting(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"", "prod"},
		{"production", "prod"},
		{"prod", "prod"},
		{"https://api.runta.com", "prod"},
		{"integration", "integration"},
		{"int", "integration"},
		{"https://api.runta.xyz", "integration"},
		{"https://api.runta.xyz/", "integration"},
		{"api.runta.xyz", "integration"},
		{"https://custom.example.com", "prod"},
	} {
		if got := EnvFromAPI(tc.in); got != tc.want {
			t.Fatalf("EnvFromAPI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	r, home := setup(t)
	if err := os.MkdirAll(filepath.Join(home, ".config/fennec"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".config/fennec/settings.json"), []byte(`{"environment":"integration"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	Record("app_started", nil)
	SetEnv("https://api.runta.com")
	Record("app_started", nil)
	SetEnv("https://api.runta.xyz")
	RecordFrom("desktop", "app_started", nil)
	Flush(context.Background())
	events := r.take()
	if len(events) != 3 {
		t.Fatalf("events: %v", events)
	}
	want := []string{"integration", "prod", "integration"}
	s := loadSchema(t)
	for i, e := range events {
		checkEvent(t, s, e)
		if got, _ := e["env"].(string); got != want[i] {
			t.Fatalf("event %d env = %q, want %q", i, got, want[i])
		}
	}

	// Cloud sender reads env from synced CloudPreferences.
	cloudHome := t.TempDir()
	if err := SaveCloudPreferences(cloudHome, CloudPreferences{Enabled: true, Env: "integration", SourceID: newID()}); err != nil {
		t.Fatal(err)
	}
	Configure(Options{Home: cloudHome, Client: "cloud", Version: "0.5.40", URL: global.url, Cloud: true})
	Record("app_started", nil)
	Flush(context.Background())
	cloudEvents := r.take()
	if len(cloudEvents) != 1 || cloudEvents[0]["env"] != "integration" {
		t.Fatalf("cloud events: %v", cloudEvents)
	}
}

type noModel struct{}

func (noModel) Error() string         { return "no model" }
func (noModel) TelemetryKind() string { return "no_model" }

// fen telemetry off and the app's switch write settings.json and reload: the
// switch applies at once, not after the enabled cache expires.
func TestReloadAppliesTheSwitchAtOnce(t *testing.T) {
	r, home := setup(t)
	Record("app_started", nil)
	Flush(context.Background())
	r.take()
	if err := os.WriteFile(filepath.Join(home, ".config/fennec/settings.json"), []byte(`{"no_telemetry":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	Reload()
	if Enabled() || Current().Enabled {
		t.Fatal("telemetry still on right after it was turned off")
	}
	Record("app_started", nil)
	Flush(context.Background())
	if got := r.take(); len(got) != 0 {
		t.Fatalf("sent after telemetry was turned off: %v", got)
	}
}

func TestUpdateCheckTargetVersionLeavesSenderOnlyAsNumericRelease(t *testing.T) {
	r, _ := setup(t)
	s := loadSchema(t)
	versions := []any{"0.5.63", "0.5.63-dev.private", "0.5.63+private", "0.5.63\n", "/Users/private", "private", 123}
	for _, version := range versions {
		Operation("update_check", time.Now(), nil, Fields{
			"target_version": version, "update_source": "github", "update_stage": "complete", "update_reason": "fallback",
		})
	}
	Operation("message_send", time.Now(), nil, Fields{"target_version": "0.5.63"})
	Flush(context.Background())
	events := r.take()
	if len(events) != len(versions)+1 {
		t.Fatalf("got %d events", len(events))
	}
	for i, event := range events {
		checkEvent(t, s, event)
		if i == 0 {
			if event["target_version"] != "0.5.63" {
				t.Fatalf("target lost before sending: %v", event)
			}
		} else if _, exists := event["target_version"]; exists {
			t.Fatalf("invalid or unrelated target version escaped: %v", event)
		}
	}
}

package fenbaselink

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agentservice"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaitReady(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	reads := 0
	err := waitReady(ctx, func(status any) error {
		reads++
		return json.Unmarshal([]byte(fmtRuntimeStatus(reads > 1)), status)
	})
	if err != nil || reads != 2 {
		t.Fatalf("readiness = %v after %d reads", err, reads)
	}
	if err := waitReady(ctx, func(status any) error {
		return json.Unmarshal([]byte(`{"loaded":false}`), status)
	}); err == nil {
		t.Fatal("accepted a stopped runtime")
	}
	failure := errors.New("connection lost")
	if err := waitReady(ctx, func(any) error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("lost read error: %v", err)
	}
	canceled, stop := context.WithCancel(context.Background())
	stop()
	if err := waitReady(canceled, func(status any) error {
		return json.Unmarshal([]byte(fmtRuntimeStatus(false)), status)
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("lost cancellation: %v", err)
	}
}

func fmtRuntimeStatus(ready bool) string {
	if ready {
		return `{"loaded":true,"ready":true}`
	}
	return `{"loaded":true,"ready":false}`
}

func isolate(t *testing.T) string {
	t.Helper()
	t.Setenv(EnvConfig, "")
	t.Setenv(EnvURI, "")
	t.Setenv(EnvContext, "")
	return t.TempDir()
}

func TestLoginKeepsPasswordOutOfContextFile(t *testing.T) {
	home := isolate(t)
	if _, err := Resolve(home, "", false); err != ErrNotConfigured {
		t.Fatalf("empty resolve = %v", err)
	}
	if Selected(home) {
		t.Fatal("selected without a context")
	}
	saved, err := Login(home, "fennec://alice:file-password@fenbase.example/demo", "", false, "manual")
	if err != nil || saved.Name != "demo@fenbase.example" || saved.Server != "fennec://alice@fenbase.example/demo" {
		t.Fatalf("login = %+v, %v", saved, err)
	}
	config, err := os.ReadFile(ConfigPath(home))
	if err != nil || strings.Contains(string(config), "file-password") {
		t.Fatalf("context file leaks the password: %s, %v", config, err)
	}
	for _, path := range []string{ConfigPath(home), CredentialsPath(home)} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("%s mode = %v, %v", path, info, err)
		}
	}
	if ConfigPath(home) != filepath.Join(home, ".config", "fennec", "fenbase", "config.json") {
		t.Fatalf("config path = %s", ConfigPath(home))
	}
	settings, err := Resolve(home, "", false)
	if err != nil || settings.Source != SourceCurrent || settings.Context != "demo@fenbase.example" || !strings.Contains(settings.URI, "file-password") {
		t.Fatalf("current resolve = %+v, %v", settings, err)
	}
	if !Selected(home) {
		t.Fatal("not selected after login")
	}
	if _, err := Login(home, "fennec://alice@fenbase.example/demo", "", false, "manual"); err == nil {
		t.Fatal("login without a password accepted")
	}
}

func TestContextsSwitchOverrideAndDelete(t *testing.T) {
	home := isolate(t)
	if _, err := Login(home, "fennec://alice:one@one.example:9443/demo", "", false, "manual"); err != nil {
		t.Fatal(err)
	}
	if _, err := Login(home, "fennec://bob:two@two.example/team", "work", false, "manual"); err != nil {
		t.Fatal(err)
	}
	config, _ := LoadConfig(home)
	if config.CurrentContext != "work" || len(config.Contexts) != 2 || config.Contexts[0].Name != "demo@one.example:9443" {
		t.Fatalf("config = %+v", config)
	}
	if err := Use(home, "demo@one.example:9443"); err != nil {
		t.Fatal(err)
	}
	if settings, _ := ResolveCurrent(home); settings.Context != "demo@one.example:9443" {
		t.Fatalf("use did not switch: %+v", settings)
	}
	if settings, _ := Resolve(home, "work", false); settings.Source != SourceFlag || !strings.Contains(settings.URI, "bob:two@") {
		t.Fatalf("--context = %+v", settings)
	}
	t.Setenv(EnvContext, "work")
	if settings, _ := Resolve(home, "", false); settings.Source != SourceEnvContext || settings.Context != "work" {
		t.Fatalf("FENBASE_CONTEXT = %+v", settings)
	}
	t.Setenv(EnvURI, "fennec://carol:env@env.example/demo")
	if settings, _ := Resolve(home, "", false); settings.Source != SourceEnv {
		t.Fatalf("FENBASE_URI = %+v", settings)
	}
	if settings, _ := Resolve(home, "work", false); settings.Source != SourceFlag {
		t.Fatalf("--context lost to the environment: %+v", settings)
	}
	if settings, _ := ResolveCurrent(home); settings.Context != "demo@one.example:9443" {
		t.Fatalf("daemon followed the environment: %+v", settings)
	}
	if err := Rename(home, "work", "team"); err != nil {
		t.Fatal(err)
	}
	if settings, err := Resolve(home, "team", false); err != nil || !strings.Contains(settings.URI, "bob:two@") {
		t.Fatalf("renamed context lost its password: %+v, %v", settings, err)
	}
	if err := Delete(home, "demo@one.example:9443"); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveCurrent(home); err != ErrNotConfigured {
		t.Fatalf("deleting the current context left %v", err)
	}
	if err := Use(home, "missing"); err == nil {
		t.Fatal("switched to a missing context")
	}
	custom := filepath.Join(t.TempDir(), "custom.json")
	t.Setenv(EnvConfig, custom)
	if ConfigPath(home) != custom || CredentialsPath(home) != strings.TrimSuffix(custom, ".json")+".credentials.json" {
		t.Fatalf("FENBASE_CONFIG ignored: %s", ConfigPath(home))
	}
}

func TestLoginRejectsInvalidURIAndName(t *testing.T) {
	home := isolate(t)
	if _, err := Login(home, "https://alice:x@example.com/demo", "", false, "manual"); err == nil {
		t.Fatal("saved a non-fennec URI")
	}
	if _, err := Login(home, "fennec://alice:x@example.com/demo", "bad name", false, "manual"); err == nil {
		t.Fatal("saved an invalid context name")
	}
}

func TestRedactAndPassword(t *testing.T) {
	for raw, want := range map[string]string{
		"fennec://alice:s3cret@fenbase.example/demo":      "fennec://alice@fenbase.example/demo",
		"fennec://alice:s3cret@fenbase.example:9443/demo": "fennec://alice@fenbase.example:9443/demo",
		"fennec://alice:s3cret@[::1]:7443/":               "fennec://alice@[::1]:7443/",
	} {
		if got := Redact(raw); got != want || strings.Contains(got, "s3cret") {
			t.Errorf("Redact(%q) = %q, want %q", raw, got, want)
		}
	}
	filled, err := WithPassword("fennec://alice@fenbase.example/demo", "p@ss word")
	if err != nil {
		t.Fatal(err)
	}
	target, err := (Settings{URI: filled}).Target()
	if err != nil || target.Password != "p@ss word" || target.Workspace != "demo" || !strings.HasSuffix(target.Endpoint, ":7443/v1") {
		t.Fatalf("target = %+v, %v", target, err)
	}
}

func TestStatusNeverIncludesPassword(t *testing.T) {
	link, err := New(Settings{URI: "fennec://alice:do-not-leak@fenbase.example/demo"})
	if err != nil {
		t.Fatal(err)
	}
	status := link.Status()
	if status.Target != "fennec://alice@fenbase.example/demo" || status.User != "alice" || status.Workspace != "demo" || status.State != StateDisconnected {
		t.Fatalf("status = %+v", status)
	}
}

func TestConsumeAdvancesCursorAndResyncsOnGap(t *testing.T) {
	events := make(chan agentservice.SessionEvent, 8)
	for _, sequence := range []uint64{3, 4, 5, 7} {
		events <- agentservice.SessionEvent{Sequence: sequence}
	}
	cursor := uint64(4)
	var applied []uint64
	resync, err := consume(context.Background(), events, &cursor, func(event agentservice.SessionEvent) error {
		applied = append(applied, event.Sequence)
		return nil
	})
	if err != nil || !resync || cursor != 5 || len(applied) != 1 || applied[0] != 5 {
		t.Fatalf("resync=%v err=%v cursor=%d applied=%v", resync, err, cursor, applied)
	}
	close(events)
	if resync, err = consume(context.Background(), events, &cursor, nil); resync || err != nil {
		t.Fatalf("closed channel: resync=%v err=%v", resync, err)
	}
}

func TestSelectedRejectsMalformedConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv(EnvURI, "")
	t.Setenv(EnvContext, "")
	t.Setenv(EnvConfig, filepath.Join(home, "config.json"))
	if err := os.WriteFile(ConfigPath(home), []byte(`{broken`), 0600); err != nil {
		t.Fatal(err)
	}
	if Selected(home) {
		t.Fatal("malformed config selected Fenbase")
	}
}

// FEN-1380: one persisted service choice. A saved or current context alone
// never selects Fenbase; choosing a context does, and Fennec can be chosen
// back without forgetting the context.
func TestServiceSelectionIsExplicitAndPersisted(t *testing.T) {
	home := isolate(t)
	if _, err := Login(home, "fennec://alice:pw@fenbase.example/demo", "dev", false, "manual"); err != nil {
		t.Fatal(err)
	}
	if got := ServiceContext(home); got != "" {
		t.Fatalf("login alone selected %q", got)
	}
	if err := Use(home, "dev"); err != nil {
		t.Fatal(err)
	}
	if got := ServiceContext(home); got != "dev" {
		t.Fatalf("service after use = %q", got)
	}
	if err := SelectFennec(home); err != nil {
		t.Fatal(err)
	}
	config, err := LoadConfig(home)
	if err != nil || config.CurrentContext != "dev" || config.Selected || ServiceContext(home) != "" {
		t.Fatalf("after selecting Fennec: %+v, %v", config, err)
	}
	if err := Use(home, "dev"); err != nil {
		t.Fatal(err)
	}
	if err := Delete(home, "dev"); err != nil {
		t.Fatal(err)
	}
	if config, err := LoadConfig(home); err != nil || config.Selected || ServiceContext(home) != "" {
		t.Fatalf("after deleting the selected context: %+v, %v", config, err)
	}
}

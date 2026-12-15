package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fennec/internal/account"
	"fennec/internal/audit"
	"fennec/internal/control"
	"fennec/internal/localssh"
	"fennec/internal/tailnet"
)

func TestInitializeConnectorDefaultVsControllerOnly(t *testing.T) {
	t.Run("default starts connector", func(t *testing.T) {
		home := t.TempDir()
		settings := newDesktopSettings(home)
		mgr := account.New(t.Context(), serviceCredentials{}, "")
		s := &daemonServices{home: home, account: mgr, settings: settings}
		if err := s.initialize(context.Background(), runtaComputer{token: "token"}, 1, "owner-a"); err != nil {
			t.Fatal(err)
		}
		defer s.close()

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			s.mu.Lock()
			addr, perms := s.connectorAddress, s.permissions
			s.mu.Unlock()
			if addr != "" && perms != nil {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatal("default initialize did not start connector listener")
	})

	t.Run("controller-only skips connector", func(t *testing.T) {
		home := t.TempDir()
		settings := newDesktopSettings(home)
		if _, err := settings.set(false)(context.Background(), json.RawMessage(`{"controller_only":true}`)); err != nil {
			t.Fatal(err)
		}
		mgr := account.New(t.Context(), serviceCredentials{}, "")
		s := &daemonServices{home: home, account: mgr, settings: settings}
		if err := s.initialize(context.Background(), runtaComputer{token: "token"}, 1, "owner-a"); err != nil {
			t.Fatal(err)
		}
		defer s.close()

		time.Sleep(100 * time.Millisecond)
		s.runtimeEvent(1, map[string]json.RawMessage{"type": json.RawMessage(`"connector_ready"`)})

		s.mu.Lock()
		defer s.mu.Unlock()
		if s.connectorCancel != nil || s.connectorAddress != "" || s.connectorInput != nil || s.permissions != nil || s.connectorReady || s.linkCancel != nil {
			t.Fatalf("connector started in controller-only mode: cancel=%v addr=%q input=%v perms=%v ready=%v link=%v",
				s.connectorCancel != nil, s.connectorAddress, s.connectorInput != nil, s.permissions != nil, s.connectorReady, s.linkCancel != nil)
		}
		if s.status["stage"] != "disabled" || s.status["detail"] != "controller-only" {
			t.Fatalf("unexpected connector status: %#v", s.status)
		}
	})
}

func TestFenLoginControllerOnlyPersistsAndShowsInStatus(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	socket := filepath.Join(home, ".config/fennec/ipc/control.sock")
	settings := newDesktopSettings(home)
	mgr := account.New(t.Context(), serviceCredentials{}, "")
	services := &daemonServices{home: home, account: mgr, settings: settings}

	handlers := map[string]control.Handler{
		"daemon.ping": func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{"pid": os.Getpid(), "build_id": "test-build", "executable": os.Args[0]}, nil
		},
		"settings.set": func(ctx context.Context, raw json.RawMessage) (any, error) {
			if _, err := settings.update(ctx, raw, nil); err != nil {
				return nil, err
			}
			services.syncControllerOnly(settings.controllerOnlyEnabled())
			return desktopSettingsResponse(home, settings.snapshot().(desktopPreferences), audit.Summary{}), nil
		},
		"account.login": func(context.Context, json.RawMessage) (any, error) {
			return account.Snapshot{Status: "authorizing", URL: "https://dashboard.runta.com/device?code=TEST"}, nil
		},
		"state.get": func(context.Context, json.RawMessage) (any, error) {
			return map[string]any{
				"services": services.snapshot(),
				"settings": desktopSettingsResponse(home, settings.snapshot().(desktopPreferences), audit.Summary{}),
			}, nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = control.Serve(ctx, socket, handlers, nil) }()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(socket); err == nil {
			break
		}
	}

	readStatus := func() map[string]any {
		t.Helper()
		var out bytes.Buffer
		if err := fenCommand([]string{"status"}, &out); err != nil {
			t.Fatalf("fen status: %v", err)
		}
		var state map[string]any
		if err := json.Unmarshal(out.Bytes(), &state); err != nil {
			t.Fatalf("decode status: %v", err)
		}
		return state
	}

	before := readStatus()
	if mode := before["services"].(map[string]any)["mode"]; mode != "default" {
		t.Fatalf("default mode = %v, want default", mode)
	}
	if enabled := before["settings"].(map[string]any)["controller_only"]; enabled != false {
		t.Fatalf("default settings.controller_only = %v, want false", enabled)
	}

	var loginOut bytes.Buffer
	if err := fenCommand([]string{"login", "--controller-only"}, &loginOut); err != nil {
		t.Fatalf("fen login --controller-only: %v", err)
	}
	if !newDesktopSettings(home).controllerOnlyEnabled() {
		t.Fatal("controller_only was not persisted to settings.json")
	}

	after := readStatus()
	svc := after["services"].(map[string]any)
	if svc["mode"] != "controller-only" {
		t.Fatalf("status services.mode = %v, want controller-only", svc["mode"])
	}
	if conn := svc["connector"].(map[string]any); conn["stage"] != "disabled" {
		t.Fatalf("status services.connector = %#v, want stage=disabled", conn)
	}
	if enabled := after["settings"].(map[string]any)["controller_only"]; enabled != true {
		t.Fatalf("status settings.controller_only = %v, want true", enabled)
	}

	if err := fenCommand([]string{"login", "--unknown"}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "--controller-only") {
		t.Fatalf("unexpected error for unknown flag: %v", err)
	}
}

func TestControllerOnlyConnectorFeaturesFailFast(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	settings := newDesktopSettings(home)
	if _, err := settings.set(false)(context.Background(), json.RawMessage(`{"controller_only":true}`)); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{localssh.GitCredentialRelayCommand, "get"},
		{"connector"},
		{"link-runtime"},
	} {
		err := Run(args, &bytes.Buffer{})
		if !errors.Is(err, errControllerOnly) {
			t.Fatalf("Run(%v) = %v, want %q", args, err, errControllerOnly)
		}
	}

	mgr := account.New(t.Context(), serviceCredentials{}, "")
	s := &daemonServices{home: home, account: mgr, settings: settings, epoch: 1, ctx: context.Background(), config: brokerConfiguration{RuntimeID: "rt-1"}}

	if _, err := s.bootstrapLink(context.Background(), 1, "rt-1", localssh.LinkBootstrap{}); !errors.Is(err, errControllerOnly) {
		t.Fatalf("bootstrapLink = %v, want %q", err, errControllerOnly)
	}
	if _, err := s.dialResidentRelay(context.Background(), 1, "rt-1", "dev", 22); !errors.Is(err, errControllerOnly) {
		t.Fatalf("dialResidentRelay = %v, want %q", err, errControllerOnly)
	}
	if _, err := s.connectorHealthOperation(context.Background(), 1, "rt-1", "connector_health", localssh.LinkHealth{}); !errors.Is(err, errControllerOnly) {
		t.Fatalf("connectorHealthOperation = %v, want %q", err, errControllerOnly)
	}
	if _, err := s.decide(context.Background(), json.RawMessage(`{"action":"clear_trust"}`)); err == nil || !strings.Contains(err.Error(), errControllerOnly.Error()) {
		t.Fatalf("decide = %v, want %q", err, errControllerOnly)
	}

	handlers := s.tailnetHandlers()
	if _, err := handlers["tailnet.this_mac"](context.Background(), json.RawMessage(`{"work":true}`)); err == nil || !strings.Contains(err.Error(), errControllerOnly.Error()) {
		t.Fatalf("tailnet.this_mac(work=true) = %v, want %q", err, errControllerOnly)
	}
	if _, err := handlers["tailnet.primary"](context.Background(), json.RawMessage(`{"id":"`+tailnet.ThisMac+`"}`)); err == nil || !strings.Contains(err.Error(), errControllerOnly.Error()) {
		t.Fatalf("tailnet.primary(this-mac) = %v, want %q", err, errControllerOnly)
	}

	// Contrast: default mode does not reject git-credential-relay as controller-only.
	if _, err := settings.set(false)(context.Background(), json.RawMessage(`{"controller_only":false}`)); err != nil {
		t.Fatal(err)
	}
	if err := Run([]string{localssh.GitCredentialRelayCommand, "get"}, &bytes.Buffer{}); errors.Is(err, errControllerOnly) {
		t.Fatalf("default mode git-credential-relay returned %v", err)
	}
}

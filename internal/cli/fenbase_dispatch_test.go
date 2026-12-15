package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run the real CLI entry point in a child so exit codes and output are checked
// without invoking the user's daemon or sharing process environment changes.
func TestFenCompatibilityProcess(t *testing.T) {
	raw := os.Getenv("FEN_COMPAT_ARGS")
	if raw == "" {
		return
	}
	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		panic(err)
	}
	if err := fenCommand(args, os.Stdout); err != nil {
		io.WriteString(os.Stderr, err.Error()+"\n")
		os.Exit(ExitCode(err))
	}
	os.Exit(0)
}

func TestFenDisabledCompatibility(t *testing.T) {
	golden, err := os.ReadFile("testdata/fen_help_main.golden")
	if err != nil {
		t.Fatal(err)
	}
	const loginUsage = "usage: fen login [--reauth] [--wait] [--timeout <duration>] [--controller-only] [--json]\n"
	const attachUsage = "usage: fen [attach [session-id]]\n"
	cases := []struct {
		args, output string
		code         int
	}{
		{"--help", string(golden), 0}, {"help", string(golden), 0},
		{"login fennec://alice:pw@127.0.0.1/demo", loginUsage, 1},
		{"login --offline -", loginUsage, 1}, {"login --name work -", loginUsage, 1},
		{"login --password-stdin -", loginUsage, 1}, {"login --timeout bad", "invalid --timeout duration \"bad\"\n", 1},
		{"logout work", "usage: fen logout\n", 1}, {"logout --context work", "usage: fen logout\n", 1},
		{"attach", "session picker needs an interactive terminal; use fen attach <session-id>\n", 1},
		{"attach --context work id", attachUsage, 1}, {"attach id --json", attachUsage, 1},
		{"attach --after 3 id", attachUsage, 1}, {"attach --json id", attachUsage, 1},
		{"attach id --fenbase", attachUsage, 1},
		{"attach --fenbase", "usage: fen attach --fenbase [--after sequence] [--json] <session-id>; set FENBASE_URI\n", 1},
		{"attach --fenbase --json invalid", "invalid Fenbase session ID\n", 1},
		{"attach --fenbase --after 3 invalid", "invalid Fenbase session ID\n", 1},
		{"attach --fenbase --context work id", "flag provided but not defined: -context\n", 1},
		{"attach --fenbase --uri anything id", "flag provided but not defined: -uri\n", 1},
		{"attach --fenbase --help", "flag: help requested\n", 1},
		{"context list", attachUsage, 1}, {"contexts", attachUsage, 1}, {"call status", attachUsage, 1},
		{"admin dashboard", attachUsage, 1},
		{"fenbase --help", "fenbase_disabled\n", 1}, {"fenbase admin dashboard", "fenbase_disabled\n", 1},
	}
	for _, fixture := range []string{"absent", "old", "bad-json", "uri", "context", "config"} {
		t.Run(fixture, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("FENNEC_TEST_MODE", "1")
			t.Setenv("FENNEC_PURPOSE", "isolated-v1")
			for _, key := range []string{"FENBASE_URI", "FENBASE_CONTEXT", "FENBASE_CONFIG"} {
				t.Setenv(key, "")
			}
			path := filepath.Join(home, ".config/fennec/fenbase/config.json")
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			switch fixture {
			case "old":
				if err := os.WriteFile(path, []byte(`{"current-context":"old","contexts":[{"name":"old","server":"fennec://alice@127.0.0.1/demo"}]}`), 0600); err != nil {
					t.Fatal(err)
				}
			case "bad-json":
				if err := os.WriteFile(path, []byte(`{broken`), 0600); err != nil {
					t.Fatal(err)
				}
			case "uri":
				t.Setenv("FENBASE_URI", "fennec://alice:pw@127.0.0.1/demo")
			case "context":
				t.Setenv("FENBASE_CONTEXT", "old")
			case "config":
				t.Setenv("FENBASE_CONFIG", filepath.Join(home, "missing/config.json"))
			}
			// These all fall through before reading even the developer switch. Bare
			// login/logout/attach therefore retain their original daemon/broker route.
			for _, args := range []string{"login", "login --reauth --wait", "logout", "logout --json", "attach", "attach id", "attach --json", "login fennec://a:b@h/w", "context list", "admin dashboard"} {
				var output bytes.Buffer
				if handled, err := fenbaseDispatch(strings.Fields(args), &output); handled || err != nil || output.Len() != 0 {
					t.Fatalf("intercepted %s: %v %v %q", args, handled, err, output.String())
				}
			}
			for _, tc := range cases {
				t.Run(tc.args, func(t *testing.T) {
					raw, _ := json.Marshal(strings.Fields(tc.args))
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFenCompatibilityProcess$")
					cmd.Env = append(os.Environ(), "FEN_COMPAT_ARGS="+string(raw))
					output, err := cmd.CombinedOutput()
					code := 0
					if err != nil {
						if e, ok := err.(*exec.ExitError); ok {
							code = e.ExitCode()
						} else {
							t.Fatal(err)
						}
					}
					if code != tc.code || string(output) != tc.output {
						t.Fatalf("code=%d output=%q; want %d %q", code, output, tc.code, tc.output)
					}
				})
			}
		})
	}
}

func TestFenExperimentalNamespace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FENBASE_CONFIG", "")
	t.Setenv("FENBASE_CONTEXT", "")
	t.Setenv("FENBASE_URI", "")
	path := filepath.Join(home, ".config/fennec/settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"fenbase":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range []string{"fenbase --help", "fenbase context --help", "fenbase contexts --help", "fenbase admin --help", "fenbase context list --json"} {
		var output bytes.Buffer
		if err := fenCommand(strings.Fields(args), &output); err != nil || output.Len() == 0 {
			t.Fatalf("%s: %v %q", args, err, output.String())
		}
	}
	for _, tc := range []struct{ args, message string }{
		{"fenbase attach invalid", "invalid Fenbase session ID"},
		{"attach --context work invalid", "invalid Fenbase session ID"},
		{"fenbase context create", "hosted Fenbase creation is disabled"},
		{"fenbase call", "usage:"}, {"fenbase login", "usage:"}, {"fenbase logout", "usage:"},
	} {
		if err := fenCommand(strings.Fields(tc.args), io.Discard); err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Fatalf("%s: %v", tc.args, err)
		}
	}

	for _, args := range []string{
		"fenbase login --offline --name work fennec://alice:pw@fenbase.example/demo",
		"fenbase context current",
		"fenbase logout work",
	} {
		if err := fenCommand(strings.Fields(args), io.Discard); err != nil {
			t.Fatalf("%s: %v", args, err)
		}
	}
	for _, args := range []string{"login", "login fennec://alice:pw@host/demo", "logout work", "attach id", "attach --json id", "context list", "admin dashboard"} {
		if handled, err := fenbaseDispatch(strings.Fields(args), io.Discard); handled || err != nil {
			t.Fatalf("enabled gate intercepted ordinary command %s: %v", args, err)
		}
	}
	// The gate is read again for each invocation, including dashboard/help.
	if err := os.WriteFile(path, []byte(`{"fenbase":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := fenCommand([]string{"fenbase", "admin", "dashboard"}, io.Discard); err == nil || err.Error() != "fenbase_disabled" {
		t.Fatal(err)
	}
}

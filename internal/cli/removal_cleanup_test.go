package cli

import (
	"context"
	"fennec/internal/launcher"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Removal after the application is trashed restores the user's startup
// files byte for byte, removes Fennec's configuration, the stable
// dispatcher and both LaunchAgent registrations (not its logs), and stops
// the daemon only after every file step.
func TestRemovalCleanupRestoresTheUsersEnvironment(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh not installed")
	}
	home := t.TempDir()
	app := filepath.Join(home, ".Trash/Fennec.app")
	original := "# mine\nexport EDITOR=vim\n"
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	stable := launcher.StableExecutable(home)
	if err := os.MkdirAll(filepath.Dir(stable), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stable, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	report := launcher.InstallShellTargets(launcher.ShellTargets{Home: home, Shell: zsh, Dispatcher: stable})
	if len(report.Written) != 1 {
		t.Fatalf("written %v", report.Written)
	}
	shims := filepath.Join(home, ".local/share/fennec/shims")
	if err := os.MkdirAll(shims, 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(shims, "codex"), []byte("#!/bin/sh\n# Fennec managed launcher v1\n"), 0755)
	os.WriteFile(filepath.Join(shims, "mine"), []byte("#!/bin/sh\n"), 0755)
	os.MkdirAll(filepath.Join(home, ".config/fennec"), 0700)
	os.WriteFile(filepath.Join(home, ".config/fennec/takeover.json"), []byte(`{"agents":["codex"]}`), 0600)
	for _, name := range []string{"prepared-runtime.json", "installed-runtime.json", "preparation.json", "preparation-cache-status.json", "route-results.json"} {
		os.WriteFile(filepath.Join(home, ".config/fennec", name), []byte(`{}`), 0600)
	}
	os.WriteFile(filepath.Join(home, ".config/fennec/settings.json"), []byte(`{"language":"zh-CN"}`), 0600)
	for _, dir := range []string{"Library/Caches/com.runta.fennec", "Library/WebKit/com.runta.fennec", "Library/HTTPStorages/com.runta.fennec", "Library/Logs/Fennec", ".config/other"} {
		os.MkdirAll(filepath.Join(home, dir), 0700)
		os.WriteFile(filepath.Join(home, dir, "data"), []byte("x"), 0600)
	}
	agents := filepath.Join(home, "Library/LaunchAgents")
	os.MkdirAll(agents, 0700)
	os.WriteFile(cleanupPlistPath(home), cleanupPlist(stable, app, "/dev/null"), 0644)
	os.WriteFile(filepath.Join(agents, daemonLabel+".plist"), daemonPlist(filepath.Join(app, "Contents/MacOS/fen"), "/dev/null"), 0644)

	stopped := 0
	performRemovalCleanup(context.Background(), home, app, nil, true, func() {
		if _, err := os.Stat(launcher.StableDir(home)); err == nil {
			t.Error("daemon stopped before the file steps finished")
		}
		stopped++
	})
	if data, _ := os.ReadFile(filepath.Join(home, ".zshrc")); string(data) != original {
		t.Fatalf(".zshrc: %q", data)
	}
	for _, gone := range []string{".zshenv", ".local/share/fennec/shims/codex", ".local/share/fennec/shell-init.sh", ".local/share/fennec/env-init.sh", ".config/fennec/takeover.json", ".config/fennec/prepared-runtime.json", ".config/fennec/installed-runtime.json", ".config/fennec/preparation.json", ".config/fennec/preparation-cache-status.json", ".config/fennec/route-results.json", "Library/LaunchAgents/" + daemonLabel + ".plist", "Library/LaunchAgents/" + cleanupLabel + ".plist"} {
		if _, err := os.Lstat(filepath.Join(home, gone)); !os.IsNotExist(err) {
			t.Errorf("%s still present", gone)
		}
	}
	if _, err := os.Stat(launcher.StableDir(home)); !os.IsNotExist(err) {
		t.Error("stable dispatcher still present")
	}
	// FEN-29: the configuration goes with the application, so a reinstall
	// starts fresh (e.g. in the system language); logs and others' files stay.
	for _, gone := range []string{".config/fennec", ".local/share/fennec", "Library/Caches/com.runta.fennec", "Library/WebKit/com.runta.fennec", "Library/HTTPStorages/com.runta.fennec", "Library/Application Support/com.runta.fennec"} {
		if _, err := os.Lstat(filepath.Join(home, gone)); !os.IsNotExist(err) {
			t.Errorf("configuration %s still present", gone)
		}
	}
	for _, kept := range []string{"Library/Logs/Fennec/data", ".config/other/data"} {
		if _, err := os.Stat(filepath.Join(home, kept)); err != nil {
			t.Errorf("%s removed", kept)
		}
	}
	if stopped != 1 {
		t.Fatalf("daemon stopped %d times", stopped)
	}
}

func TestAgentForCommand(t *testing.T) {
	for command, want := range map[string]string{"codex": "codex", "cursor-agent": "cursor", "claude": "claude", "vim": ""} {
		if got := agentForCommand(command); got != want {
			t.Errorf("%s: %q, want %q", command, got, want)
		}
	}
}

// A stale incoming.app left by an interrupted update (Nov 15 on a real Mac)
// made the Trash watcher treat every removal as an update in progress.
func TestTrashDetectionIgnoresAbandonedUpdate(t *testing.T) {
	parent := t.TempDir()
	app := filepath.Join(parent, "Fennec.app")
	incoming := filepath.Join(parent, ".fennec-update-1/incoming.app")
	os.MkdirAll(incoming, 0755)
	old := time.Now().Add(-72 * time.Hour)
	os.Chtimes(incoming, old, old)
	os.Chtimes(filepath.Dir(incoming), old, old)
	if !bundleRemovedOrTrashed(app, nil) {
		t.Fatal("a removed application was not detected beside an abandoned update")
	}
}

func TestRemoveChatGPTStateFilesRemovesPerUserAndLegacyFiles(t *testing.T) {
	home := t.TempDir()
	userA := chatgptStatePath(home, "user-a")
	userB := chatgptStatePath(home, "user-b")
	legacy := filepath.Join(home, ".config/fennec/chatgpt.json")
	keep := filepath.Join(filepath.Dir(userA), "models.json")
	for _, path := range []string{userA, userB, legacy, keep} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
			t.Fatal(err)
		}
	}

	removeChatGPTStateFiles(home)

	for _, gone := range []string{userA, userB, legacy} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Errorf("%s still present", gone)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("sibling file removed: %v", err)
	}
}

func TestRemovalCleanupCleansCustomZDotDirWithoutManifest(t *testing.T) {
	home := t.TempDir()
	zdot := filepath.Join(home, "custom-zdot")
	if err := os.MkdirAll(zdot, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", zdot)
	original := "# custom zdot\n"
	zshrc := filepath.Join(zdot, ".zshrc")
	if err := os.WriteFile(zshrc, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(home, "Applications/Fennec.app")
	exe := launcherBundle(t, app, "0.5.64")
	report := launcher.InstallShellTargets(launcher.ShellTargets{
		Home:       home,
		Shell:      "/bin/zsh",
		ZDotDir:    zdot,
		Dispatcher: exe,
	})
	if len(report.Written) == 0 {
		t.Fatalf("expected shell files written, got %+v", report)
	}
	_ = os.Remove(filepath.Join(home, ".local/share/fennec/shell-files.json"))

	performRemovalCleanup(context.Background(), home, app, nil, true, nil)

	if data, err := os.ReadFile(zshrc); err != nil || string(data) != original {
		t.Fatalf("custom ZDOTDIR/.zshrc not restored: %q (err=%v)", data, err)
	}
	if _, err := os.Lstat(filepath.Join(zdot, ".zshenv")); !os.IsNotExist(err) {
		t.Fatalf("created custom ZDOTDIR/.zshenv still present: %v", err)
	}
}

func TestTrashedExecutableDetectedEvenDuringRecentUpdateStaging(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "Applications", "Fennec.app")
	if err := os.MkdirAll(filepath.Join(root, "Applications", ".fennec-update-1", "incoming.app"), 0755); err != nil {
		t.Fatal(err)
	}
	trashed := filepath.Join(root, ".Trash", "Fennec.app", "Contents", "MacOS", "fen")
	if !bundleRemovedOrTrashed(app, func() string { return trashed }) {
		t.Fatal("trashed executable was masked by recent update staging")
	}
}

func TestRemovalCleanupRemovesAutoUpdateAndRecentEmptyUpdateDirs(t *testing.T) {
	home := t.TempDir()
	appsDir := filepath.Join(home, "Applications")
	app := filepath.Join(appsDir, "Fennec.app")
	autoUpdate := filepath.Join(appsDir, ".fennec-autoupdate", "staged-payload")
	emptyUpdate := filepath.Join(appsDir, ".fennec-update-empty")
	if err := os.MkdirAll(autoUpdate, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(emptyUpdate, 0755); err != nil {
		t.Fatal(err)
	}

	performRemovalCleanup(context.Background(), home, app, nil, true, nil)

	for _, gone := range []string{filepath.Join(appsDir, ".fennec-autoupdate"), emptyUpdate} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Errorf("%s still present after removal cleanup", gone)
		}
	}
}

func TestRemovalCleanupBootsOutCallerLast(t *testing.T) {
	runCase := func(callerIsDaemon bool) []string {
		home := t.TempDir()
		app := filepath.Join(home, "Applications", "Fennec.app")
		agents := filepath.Join(home, "Library/LaunchAgents")
		if err := os.MkdirAll(agents, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(agents, daemonLabel+".plist"), daemonPlist(filepath.Join(app, "Contents/MacOS/fen"), "/dev/null"), 0644); err != nil {
			t.Fatal(err)
		}
		var order []string
		prev := removalBootout
		removalBootout = func(_ context.Context, target string) {
			switch target {
			case rolloverTarget():
				order = append(order, "rollover")
			case cleanupTarget():
				order = append(order, "cleanup")
			default:
				order = append(order, target)
			}
		}
		defer func() { removalBootout = prev }()
		performRemovalCleanup(context.Background(), home, app, nil, true, func() {
			order = append(order, "daemon")
		}, callerIsDaemon)
		return order
	}

	if got := runCase(true); len(got) != 3 || got[0] != "rollover" || got[1] != "cleanup" || got[2] != "daemon" {
		t.Fatalf("daemon caller bootout order = %v, want [rollover cleanup daemon]", got)
	}
	if got := runCase(false); len(got) != 3 || got[0] != "rollover" || got[1] != "daemon" || got[2] != "cleanup" {
		t.Fatalf("cleanup caller bootout order = %v, want [rollover daemon cleanup]", got)
	}
}

// With the last agent turned off the terminal is the user's again: startup
// files byte for byte, no shims or initializers, the wrapped entry restored,
// and nothing left that would install the integration again (FEN-1405).
func TestWithdrawTerminalIntegrationRestoresTheTerminal(t *testing.T) {
	home := t.TempDir()
	original := "# mine\nexport EDITOR=vim\n"
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(original), 0644); err != nil {
		t.Fatal(err)
	}
	dispatcher := filepath.Join(home, "fen")
	if err := os.WriteFile(dispatcher, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	native := filepath.Join(bin, "native-codex")
	if err := os.WriteFile(native, []byte("#!/bin/sh\necho native\n"), 0755); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(bin, "codex")
	if err := os.Symlink(native, entry); err != nil {
		t.Fatal(err)
	}
	if err := launcher.InstallEntry(entry, dispatcher, "codex"); err != nil {
		t.Fatal(err)
	}
	enabled := map[string]bool{"codex": true}
	shims := filepath.Join(home, ".local/share/fennec/shims")
	if err := launcher.SyncShims(shims, dispatcher, enabled, bin); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shims, "mine"), []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	report := launcher.InstallShellTargets(launcher.ShellTargets{Home: home, Shell: "/bin/zsh", Dispatcher: dispatcher, Agents: enabled})
	if report.Error != "" || len(report.Written) != 1 {
		t.Fatalf("report %+v", report)
	}
	if !terminalIntegrationWanted(home) {
		t.Fatal("installed integration not seen")
	}
	var notes []string
	failed := withdrawTerminalIntegration(context.Background(), home, []string{entry}, func(line string) { notes = append(notes, line) })
	if len(failed) != 0 || len(notes) != 0 {
		t.Fatalf("failed %v notes %v", failed, notes)
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".zshrc")); string(data) != original {
		t.Fatalf(".zshrc: %q", data)
	}
	for _, gone := range []string{".zshenv", ".local/share/fennec/shims/codex", ".local/share/fennec/shims/fen", ".local/share/fennec/shell-init.sh", ".local/share/fennec/env-init.sh", ".local/share/fennec/shell-files.json", "bin/codex.fennec-original.json"} {
		if _, err := os.Lstat(filepath.Join(home, gone)); !os.IsNotExist(err) {
			t.Errorf("%s still present", gone)
		}
	}
	if link, err := os.Readlink(entry); err != nil || link != native {
		t.Fatalf("entry not restored: %q %v", link, err)
	}
	// A file the user put beside the shims stays; it does not count as an
	// integration to keep current.
	if _, err := os.Stat(filepath.Join(shims, "mine")); err != nil {
		t.Fatalf("user file removed: %v", err)
	}
	if err := os.Remove(filepath.Join(shims, "mine")); err != nil {
		t.Fatal(err)
	}
	if terminalIntegrationWanted(home) {
		t.Fatal("integration still wanted after withdrawal")
	}
}

func TestRestoreCodexDesktopUnsetsBridgeEnvironment(t *testing.T) {
	home := t.TempDir()
	stateFile := chatgptStatePath(home, "user-a")
	if err := os.MkdirAll(filepath.Dir(stateFile), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, []byte(`{"enabled":true}`), 0600); err != nil {
		t.Fatal(err)
	}

	prevLaunchctl, prevRestart := codexDesktopLaunchctl, codexDesktopRestart
	t.Cleanup(func() {
		codexDesktopLaunchctl, codexDesktopRestart = prevLaunchctl, prevRestart
	})

	envValue := "ws://127.0.0.1:47631/fennec/0123456789abcdef"
	var calls []string
	var restarted []string
	codexDesktopLaunchctl = func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if len(args) == 2 && args[0] == "getenv" && args[1] == chatgptEnvironment {
			return []byte(envValue + "\n"), nil
		}
		if len(args) == 2 && args[0] == "unsetenv" && args[1] == chatgptEnvironment {
			envValue = ""
		}
		return nil, nil
	}
	codexDesktopRestart = func(_ context.Context, url string) (bool, error) {
		restarted = append(restarted, url)
		return true, nil
	}

	restoreCodexDesktop(context.Background(), home)

	if envValue != "" {
		t.Fatalf("%s was not unset: %q", chatgptEnvironment, envValue)
	}
	if len(calls) != 2 || calls[0] != "getenv "+chatgptEnvironment || calls[1] != "unsetenv "+chatgptEnvironment {
		t.Fatalf("launchctl calls = %v, want getenv then unsetenv", calls)
	}
	if len(restarted) != 1 || restarted[0] != "" {
		t.Fatalf("restart calls = %v, want single empty-url restart", restarted)
	}
	if _, err := os.Lstat(stateFile); !os.IsNotExist(err) {
		t.Fatalf("chatgpt state file survived restore: %v", err)
	}

	// Non-Fennec values are left untouched.
	calls = nil
	envValue = "ws://example.com:9000/custom"
	restoreCodexDesktop(context.Background(), home)
	if envValue != "ws://example.com:9000/custom" || len(calls) != 1 {
		t.Fatalf("non-Fennec %s was modified: value=%q calls=%v", chatgptEnvironment, envValue, calls)
	}
}

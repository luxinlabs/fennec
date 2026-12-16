package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/control"
	"fennec/internal/installation"
	"fennec/internal/launcher"
	"fennec/internal/uninstall"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUninstallProcessSelectionUsesExactPathsAndPreservesCaller(t *testing.T) {
	allowed := map[string]bool{"/Applications/Fennec.app/Contents/MacOS/fen": true, "/Users/test/My Apps/Fennec.app/Contents/MacOS/Fennec": true}
	output := "10 /Applications/Fennec.app/Contents/MacOS/fen\n11 /Users/test/My Apps/Fennec.app/Contents/MacOS/Fennec\n12 /Applications/Fennec.app/Contents/MacOS/fen\n13 /Applications/Fennec.app/Contents/MacOS/fen-other\n14 /bin/node\n15 /tmp/fennec-uninstall/worker\n"
	got := ownedUninstallProcesses(output, allowed, 12, 15)
	if len(got) != 2 || got[10] == "" || got[11] == "" {
		t.Fatal("incorrect process scope", got)
	}
}
func TestUninstallRetryCannotSubstituteCloudTarget(t *testing.T) {
	target := &uninstall.CloudTarget{ID: "confirmed", Owner: "owner", Revision: 7}
	previous := uninstall.Record{Plan: uninstall.Plan{ID: "original", DeleteCloud: true, Cloud: target}}
	current := uninstall.Plan{ID: "new-preview", ResumeID: "original", DeleteCloud: true, Cloud: target}
	if !matchesPendingUninstall(current, previous) {
		t.Fatal("valid retry rejected")
	}
	current.Cloud = &uninstall.CloudTarget{ID: "replacement", Owner: "owner", Revision: 7}
	if matchesPendingUninstall(current, previous) {
		t.Fatal("replacement runtime accepted")
	}
	current.Cloud = target
	current.DeleteCloud = false
	if matchesPendingUninstall(current, previous) {
		t.Fatal("pending cloud deletion silently abandoned")
	}
}

func TestResolveUninstallExecutableMapsStableDispatcherToRegisteredBundle(t *testing.T) {
	home := t.TempDir()
	app := filepath.Join(home, "Applications/Fennec.app")
	bundleExe := launcherBundle(t, app, "0.5.64")
	stable, err := launcher.RefreshStable(home, bundleExe)
	if err != nil {
		t.Fatalf("RefreshStable: %v", err)
	}
	if got := resolveUninstallExecutable(home, stable); got != bundleExe {
		t.Fatalf("resolveUninstallExecutable(stable) = %q, want %q", got, bundleExe)
	}
	plan, err := uninstall.DiscoverLocal(home, resolveUninstallExecutable(home, stable), nil, "", "")
	if err != nil {
		t.Fatalf("DiscoverLocal via resolved stable executable failed: %v", err)
	}
	if plan.App != app {
		t.Fatalf("plan.App = %q, want %q", plan.App, app)
	}
}

func TestUninstallCommandStandaloneDefaultAndPurge(t *testing.T) {
	stubCodexDesktop(t, "", nil)
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	fen := filepath.Join(home, ".local/bin/fen")
	share := filepath.Join(home, ".local/share/fennec")
	helpers := []string{filepath.Join(share, "fennec-terminal-linux-amd64"), filepath.Join(share, "fennec-terminal-linux-arm64")}
	writeInstall := func() {
		for _, p := range append([]string{fen}, helpers...) {
			os.MkdirAll(filepath.Dir(p), 0700)
			os.WriteFile(p, []byte("x"), 0755)
		}
	}
	writeInstall()
	config := filepath.Join(home, ".config/fennec/settings.json")
	os.MkdirAll(filepath.Dir(config), 0700)
	os.WriteFile(config, []byte(`{"ok":true}`), 0600)

	var out bytes.Buffer
	if err := runUninstallCommand(nil, home, fen, &out); err == nil {
		t.Fatal("non-interactive uninstall without --yes succeeded")
	}
	daemon := exec.Command("sleep", "60")
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	daemonStopped := make(chan struct{})
	go func() { _ = daemon.Wait(); close(daemonStopped) }()
	t.Cleanup(func() { _ = daemon.Process.Kill() })
	srvCtx, cancelSrv := context.WithCancel(context.Background())
	t.Cleanup(cancelSrv)
	ready := make(chan struct{})
	go control.Serve(srvCtx, filepath.Join(home, ".config/fennec/ipc/control.sock"), map[string]control.Handler{
		"daemon.ping": func(context.Context, json.RawMessage) (any, error) {
			select {
			case <-daemonStopped:
				cancelSrv()
				return nil, &control.Fault{Code: "daemon_unavailable", Message: "stopped"}
			default:
				return map[string]any{"pid": daemon.Process.Pid}, nil
			}
		},
	}, func() { close(ready) })
	<-ready

	if err := runUninstallCommand([]string{"--yes"}, home, fen, &out); err != nil {
		t.Fatalf("default uninstall: %v", err)
	}
	select {
	case <-daemonStopped:
	default:
		t.Fatal("daemon was not stopped")
	}
	for _, gone := range append([]string{fen}, helpers...) {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s still present", gone)
		}
	}
	if _, err := os.Stat(config); err != nil {
		t.Fatal("config removed without --purge")
	}
	if got := out.String(); !strings.Contains(got, ".config/fennec") || !strings.Contains(got, "--purge") {
		t.Fatalf("output did not mention kept config and --purge: %q", got)
	}
	writeInstall()
	out.Reset()
	if err := runUninstallCommand([]string{"--yes", "--purge"}, home, fen, &out); err != nil {
		t.Fatalf("purge uninstall: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config/fennec")); !os.IsNotExist(err) {
		t.Fatal("config still present after --purge")
	}
	if strings.Contains(out.String(), "--purge") {
		t.Fatalf("purge output claimed config was kept: %q", out.String())
	}
}

func TestStandaloneUninstallStopsMacAppServicesAndRemovesLaunchAgentPlists(t *testing.T) {
	stubCodexDesktop(t, "", nil)
	home, _ := filepath.EvalSymlinks(t.TempDir())
	writeFile := func(rel, body string, mode os.FileMode) string {
		p := filepath.Join(home, rel)
		os.MkdirAll(filepath.Dir(p), 0700)
		os.WriteFile(p, []byte(body), mode)
		return p
	}
	fen := writeFile(".local/bin/fen", "x", 0755)
	config := writeFile(".config/fennec/settings.json", `{"ok":true}`, 0600)
	app := filepath.Join(home, "Applications/Fennec.app")
	createTrashFixtureApp(t, app)
	loginLog := filepath.Join(home, "login-item.log")
	writeFile("Applications/Fennec.app/Contents/MacOS/Fennec", "#!/bin/sh\necho \"$*\" >> '"+loginLog+"'\nif [ \"$2\" = status ]; then echo '{\"enabled\":true,\"error\":false}'; else echo '{\"enabled\":false,\"error\":false}'; fi\n", 0755)
	daemonPlistPath := writeFile("Library/LaunchAgents/"+daemonLabel+".plist", string(daemonPlist(filepath.Join(app, "Contents/MacOS/fen"), "/dev/null")), 0644)
	cleanupPlist := writeFile("Library/LaunchAgents/"+cleanupLabel+".plist", "<plist/>", 0644)

	local, err := uninstall.DiscoverLocal(home, fen, nil, "", "")
	if err != nil {
		t.Fatalf("DiscoverLocal: %v", err)
	}
	var launchdStopped, controlStopped int
	ops := standaloneServiceOps{
		disableLogin: func(ctx context.Context, h string) error { return disableAppLoginItem(ctx, app, true) },
		stopLaunchd:  func(context.Context, string) error { launchdStopped++; return nil },
		stopControl:  func(context.Context, string) error { controlStopped++; return nil },
	}
	if err := executeStandaloneUninstallWithOps(context.Background(), uninstall.Plan{ID: "standalone-mac", Local: local}, uninstall.Request{ConfirmLocal: true}, ops); err != nil {
		t.Fatalf("executeStandaloneUninstallWithOps: %v", err)
	}
	if launchdStopped != 1 || controlStopped < 1 {
		t.Fatalf("expected launchdStopped=1 controlStopped>=1, got %d %d", launchdStopped, controlStopped)
	}
	if data, err := os.ReadFile(loginLog); err != nil || !strings.Contains(string(data), "--platform-login-item off") {
		t.Fatalf("expected login item disable call, got %q err=%v", data, err)
	}
	for _, gone := range []string{fen, daemonPlistPath, cleanupPlist} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s still present after uninstall", gone)
		}
	}
	if _, err := os.Stat(config); err != nil {
		t.Fatalf("config removed without --purge: %v", err)
	}
}

func TestStandaloneUninstallFailsWhenLaunchAgentStopFails(t *testing.T) {
	stubCodexDesktop(t, "", nil)
	home, _ := filepath.EvalSymlinks(t.TempDir())
	fen := filepath.Join(home, ".local/bin/fen")
	daemonPlistPath := filepath.Join(home, "Library/LaunchAgents", daemonLabel+".plist")
	for _, p := range []string{fen, daemonPlistPath} {
		os.MkdirAll(filepath.Dir(p), 0700)
		os.WriteFile(p, []byte("x"), 0755)
	}
	local, err := uninstall.DiscoverLocal(home, fen, nil, "", "")
	if err != nil {
		t.Fatalf("DiscoverLocal: %v", err)
	}
	ops := standaloneServiceOps{
		stopLaunchd: func(context.Context, string) error { return os.ErrPermission },
		stopControl: func(context.Context, string) error { return nil },
	}
	if err := executeStandaloneUninstallWithOps(context.Background(), uninstall.Plan{ID: "fail", Local: local}, uninstall.Request{ConfirmLocal: true}, ops); err == nil || !strings.Contains(err.Error(), "stopping_local") {
		t.Fatalf("expected stopping_local failure, got %v", err)
	}
	if _, err := os.Stat(daemonPlistPath); err != nil {
		t.Fatalf("plist removed despite failed stop: %v", err)
	}
}

func TestPruneUninstallStagingCleansAllAppParentsAndPreservesInUse(t *testing.T) {
	root := t.TempDir()
	sysApps := filepath.Join(root, "Applications")
	userApps := filepath.Join(root, "UserApplications")
	sysAutoUpdate := filepath.Join(sysApps, ".fennec-autoupdate")
	sysEmptyUpdate := filepath.Join(sysApps, ".fennec-update-empty")
	userAutoUpdate := filepath.Join(userApps, ".fennec-autoupdate")
	otherApp := filepath.Join(sysApps, "Other.app")
	inUseDir := filepath.Join(sysApps, ".fennec-update-inuse")
	inUseExe := filepath.Join(inUseDir, "Fennec.app", "Contents/MacOS/fen")

	for _, dir := range []string{
		filepath.Join(sysAutoUpdate, "staged-payload"),
		sysEmptyUpdate,
		filepath.Join(userAutoUpdate, "staged-payload"),
		otherApp,
		filepath.Dir(inUseExe),
	} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(inUseExe, []byte("mapped"), 0755); err != nil {
		t.Fatal(err)
	}

	prev := installation.RunningExecutables
	installation.RunningExecutables = func() []string { return []string{inUseExe} }
	t.Cleanup(func() { installation.RunningExecutables = prev })

	pruneUninstallStaging([]string{
		filepath.Join(sysApps, ".fennec-update-old", "Fennec.app"),
		filepath.Join(userApps, "Fennec.app"),
	})

	for _, gone := range []string{sysAutoUpdate, sysEmptyUpdate, userAutoUpdate} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Errorf("%s still present after uninstall staging prune", gone)
		}
	}
	for _, kept := range []string{inUseDir, otherApp} {
		if _, err := os.Stat(kept); err != nil {
			t.Errorf("%s was removed unexpectedly: %v", kept, err)
		}
	}
}

func TestStandaloneUninstallRemovesOnlyFennecShellBlocks(t *testing.T) {
	stubCodexDesktop(t, "", nil)
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	fen := filepath.Join(home, ".local/bin/fen")
	os.MkdirAll(filepath.Dir(fen), 0700)
	os.WriteFile(fen, []byte("x"), 0755)

	initPath := filepath.Join(home, ".local/share/fennec/shell-init.sh")
	block := "\n# >>> Fennec CLI integration >>>\n[ ! -r '" + initPath + "' ] || . '" + initPath + "'\n# <<< Fennec CLI integration <<<\n"
	userFiles := map[string]string{
		".zshenv":  "export KEEP_ZSHENV=1\n",
		".zshrc":   "export KEEP_ZSHRC=1\n",
		".bashrc":  "export KEEP_BASHRC=1\n",
		".profile": "export KEEP_PROFILE=1\n",
	}
	for name, keep := range userFiles {
		if err := os.WriteFile(filepath.Join(home, name), []byte(keep+block), 0644); err != nil {
			t.Fatal(err)
		}
	}
	fish := filepath.Join(home, ".config/fish/conf.d/fennec.fish")
	os.MkdirAll(filepath.Dir(fish), 0700)
	os.WriteFile(fish, []byte("# Fennec CLI integration\nset -gx PATH /tmp/shims $PATH\n"), 0600)

	var out bytes.Buffer
	if err := runUninstallCommand([]string{"--yes"}, home, fen, &out); err != nil {
		t.Fatalf("standalone uninstall: %v", err)
	}
	for name, keep := range userFiles {
		data, err := os.ReadFile(filepath.Join(home, name))
		if err != nil || string(data) != keep {
			t.Fatalf("%s = %q (err=%v), want %q", name, data, err, keep)
		}
	}
	if _, err := os.Lstat(fish); !os.IsNotExist(err) {
		t.Fatalf("managed fish config still present: %v", err)
	}

	// Failure path: unmanaged fish config is preserved and blocks uninstall.
	os.MkdirAll(filepath.Dir(fen), 0700)
	os.WriteFile(fen, []byte("x"), 0755)
	unmanaged := "# my own fish config\n"
	os.WriteFile(fish, []byte(unmanaged), 0600)
	if err := runUninstallCommand([]string{"--yes"}, home, fen, &out); err == nil {
		t.Fatal("uninstall removed unmanaged fish config")
	}
	if data, err := os.ReadFile(fish); err != nil || string(data) != unmanaged {
		t.Fatalf("unmanaged fish config changed: %q %v", data, err)
	}
}

type codexDesktopStub struct {
	envValue       string
	launchctlCalls []string
	restartURLs    []string
	restartErr     error
}

func stubCodexDesktop(t *testing.T, envValue string, restartErr error) *codexDesktopStub {
	t.Helper()
	prevLaunchctl, prevRestart := codexDesktopLaunchctl, codexDesktopRestart
	t.Cleanup(func() {
		codexDesktopLaunchctl, codexDesktopRestart = prevLaunchctl, prevRestart
	})
	stub := &codexDesktopStub{envValue: envValue, restartErr: restartErr}
	codexDesktopLaunchctl = func(_ context.Context, args ...string) ([]byte, error) {
		stub.launchctlCalls = append(stub.launchctlCalls, strings.Join(args, " "))
		if len(args) == 2 && args[0] == "getenv" && args[1] == chatgptEnvironment && stub.envValue != "" {
			return []byte(stub.envValue + "\n"), nil
		}
		if len(args) == 2 && args[0] == "unsetenv" && args[1] == chatgptEnvironment {
			stub.envValue = ""
		}
		return nil, nil
	}
	codexDesktopRestart = func(_ context.Context, url string) (bool, error) {
		stub.restartURLs = append(stub.restartURLs, url)
		if stub.restartErr != nil {
			return false, stub.restartErr
		}
		return true, nil
	}
	return stub
}

func setupStandaloneWrappedEntry(t *testing.T) (home, fen, native, entry string) {
	t.Helper()
	var err error
	home, err = filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeExec := func(rel, body string) string {
		p := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	fen = writeExec(".local/bin/fen", "#!/bin/sh\n")
	native = writeExec("bin/native-codex", "#!/bin/sh\necho native\n")
	entry = filepath.Join(home, "bin/codex")
	if err := os.Symlink(native, entry); err != nil {
		t.Fatal(err)
	}
	if err := launcher.InstallEntry(entry, fen, "codex"); err != nil {
		t.Fatal(err)
	}
	return home, fen, native, entry
}

func writeStandaloneZshrcWithBlock(t *testing.T, home string) (path, keep string) {
	t.Helper()
	initPath := filepath.Join(home, ".local/share/fennec/shell-init.sh")
	block := "\n# >>> Fennec CLI integration >>>\n[ ! -r '" + initPath + "' ] || . '" + initPath + "'\n# <<< Fennec CLI integration <<<\n"
	keep = "export KEEP_ZSHRC=1\n"
	path = filepath.Join(home, ".zshrc")
	if err := os.WriteFile(path, []byte(keep+block), 0644); err != nil {
		t.Fatal(err)
	}
	return path, keep
}

func TestStandaloneUninstallRestoresWrappedEntryAndCodexDesktop(t *testing.T) {
	home, fen, native, entry := setupStandaloneWrappedEntry(t)
	stub := stubCodexDesktop(t, "ws://127.0.0.1:47631"+chatgptPathPrefix+"0123456789abcdef", nil)

	local, err := uninstall.DiscoverLocal(home, fen, []string{entry}, "", "")
	if err != nil {
		t.Fatalf("DiscoverLocal: %v", err)
	}
	ops := standaloneServiceOps{stopControl: func(context.Context, string) error { return nil }}
	if err := executeStandaloneUninstallWithOps(context.Background(), uninstall.Plan{ID: "standalone-entry", Local: local}, uninstall.Request{ConfirmLocal: true}, ops); err != nil {
		t.Fatalf("executeStandaloneUninstallWithOps: %v", err)
	}
	if link, err := os.Readlink(entry); err != nil || link != native {
		t.Fatalf("entry not restored: link=%q err=%v, want %q", link, err, native)
	}
	if _, err := os.Lstat(entry + ".fennec-original.json"); !os.IsNotExist(err) {
		t.Fatalf("entry sidecar still present: %v", err)
	}
	if len(stub.launchctlCalls) != 2 || stub.launchctlCalls[0] != "getenv "+chatgptEnvironment || stub.launchctlCalls[1] != "unsetenv "+chatgptEnvironment {
		t.Fatalf("launchctl calls = %v, want getenv then unsetenv of %s", stub.launchctlCalls, chatgptEnvironment)
	}
	if len(stub.restartURLs) != 1 || stub.restartURLs[0] != "" {
		t.Fatalf("restart calls = %v, want single empty-url restart", stub.restartURLs)
	}
}

func TestStandaloneUninstallPreservesExternallyUpdatedEntryAndRemovesShellBlocks(t *testing.T) {
	home, fen, _, entry := setupStandaloneWrappedEntry(t)
	stubCodexDesktop(t, "", nil)

	replacement := []byte("#!/bin/sh\necho updated-agent\n")
	if err := os.WriteFile(entry, replacement, 0755); err != nil {
		t.Fatal(err)
	}
	zshrc, keep := writeStandaloneZshrcWithBlock(t, home)

	local, err := uninstall.DiscoverLocal(home, fen, []string{entry}, "", "")
	if err != nil {
		t.Fatalf("DiscoverLocal: %v", err)
	}
	ops := standaloneServiceOps{stopControl: func(context.Context, string) error { return nil }}
	if err := executeStandaloneUninstallWithOps(context.Background(), uninstall.Plan{ID: "standalone-updated-entry", Local: local}, uninstall.Request{ConfirmLocal: true}, ops); err != nil {
		t.Fatalf("executeStandaloneUninstallWithOps: %v", err)
	}
	if actual, err := os.ReadFile(entry); err != nil || !bytes.Equal(actual, replacement) {
		t.Fatalf("externally updated entry changed: %q (err=%v), want %q", actual, err, replacement)
	}
	if _, err := os.Lstat(entry + ".fennec-original.json"); !os.IsNotExist(err) {
		t.Fatalf("entry sidecar still present: %v", err)
	}
	if data, err := os.ReadFile(zshrc); err != nil || string(data) != keep {
		t.Fatalf(".zshrc = %q (err=%v), want %q", data, err, keep)
	}
}

func TestStandaloneUninstallIgnoresChatGPTRestartError(t *testing.T) {
	home, fen, native, entry := setupStandaloneWrappedEntry(t)
	stub := stubCodexDesktop(t, "ws://127.0.0.1:47631"+chatgptPathPrefix+"0123456789abcdef", errors.New("restart failed"))
	zshrc, keep := writeStandaloneZshrcWithBlock(t, home)

	local, err := uninstall.DiscoverLocal(home, fen, []string{entry}, "", "")
	if err != nil {
		t.Fatalf("DiscoverLocal: %v", err)
	}
	ops := standaloneServiceOps{stopControl: func(context.Context, string) error { return nil }}
	if err := executeStandaloneUninstallWithOps(context.Background(), uninstall.Plan{ID: "standalone-restart-err", Local: local}, uninstall.Request{ConfirmLocal: true}, ops); err != nil {
		t.Fatalf("executeStandaloneUninstallWithOps: %v", err)
	}
	if len(stub.restartURLs) != 1 || stub.restartURLs[0] != "" {
		t.Fatalf("restart calls = %v, want single empty-url restart", stub.restartURLs)
	}
	if link, err := os.Readlink(entry); err != nil || link != native {
		t.Fatalf("entry not restored: link=%q err=%v, want %q", link, err, native)
	}
	if _, err := os.Lstat(entry + ".fennec-original.json"); !os.IsNotExist(err) {
		t.Fatalf("entry sidecar still present: %v", err)
	}
	if data, err := os.ReadFile(zshrc); err != nil || string(data) != keep {
		t.Fatalf(".zshrc = %q (err=%v), want %q", data, err, keep)
	}
	if logData, err := os.ReadFile(filepath.Join(home, "Library/Logs/Fennec/cleanup.log")); err != nil || !strings.Contains(string(logData), "ChatGPT restart: restart failed") {
		t.Fatalf("cleanup log = %q (err=%v), want restart error logged", logData, err)
	}
}

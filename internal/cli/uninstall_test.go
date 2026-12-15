package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fennec/internal/control"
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

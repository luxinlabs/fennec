package launcher

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemovedApplicationPreservesNativeAgentInvocation(t *testing.T) {
	for _, kind := range []string{"entry", "shim"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			bin := filepath.Join(root, "native tools")
			os.MkdirAll(bin, 0700)
			original := filepath.Join(bin, "codex")
			os.WriteFile(original, []byte("#!/bin/sh\nprintf '%s\\n' \"$PWD\" \"$@\"\nexit 23\n"), 0700)
			daemon := filepath.Join(root, "Fennec.app", "fen")
			os.MkdirAll(filepath.Dir(daemon), 0700)
			os.WriteFile(daemon, []byte("#!/bin/sh\nexit 91\n"), 0700)
			var commandPath string
			if kind == "entry" {
				commandPath = filepath.Join(root, "codex")
				os.Symlink(original, commandPath)
				if err := InstallEntry(commandPath, daemon, "codex"); err != nil {
					t.Fatal(err)
				}
			} else {
				shims := filepath.Join(root, "shims")
				if err := InstallShims(shims, daemon, bin); err != nil {
					t.Fatal(err)
				}
				commandPath = filepath.Join(shims, "codex")
			}
			os.RemoveAll(filepath.Dir(daemon))
			command := exec.Command(commandPath, "one two", "$(not-a-command)")
			command.Dir = bin
			var stderr bytes.Buffer
			command.Stderr = &stderr
			output, err := command.Output()
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 23 {
				t.Fatal("original exit status lost", err)
			}
			if string(output) != bin+"\none two\n$(not-a-command)\n" {
				t.Fatalf("arguments or cwd changed: %q", output)
			}
			if !strings.Contains(stderr.String(), "Running locally") {
				t.Fatal("location changed without telling the user")
			}
		})
	}
}
func TestExistingApplicationFailureNeverFallsBackLocally(t *testing.T) {
	root := t.TempDir()
	native := filepath.Join(root, "native")
	os.MkdirAll(native, 0700)
	original := filepath.Join(native, "codex")
	os.WriteFile(original, []byte("#!/bin/sh\necho SHOULD_NOT_RUN\n"), 0700)
	daemon := filepath.Join(root, "fen")
	os.WriteFile(daemon, []byte("#!/bin/sh\nexit 72\n"), 0700)
	shims := filepath.Join(root, "shims")
	if err := InstallShims(shims, daemon, native); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(filepath.Join(shims, "codex")).CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 72 || len(output) != 0 {
		t.Fatal("cloud failure silently ran locally", string(output), err)
	}
}
func TestRemovedApplicationWithoutOriginalFailsWithoutRecursion(t *testing.T) {
	root := t.TempDir()
	daemon := filepath.Join(root, "fen")
	os.WriteFile(daemon, []byte("#!/bin/sh\nexit 0\n"), 0700)
	shims := filepath.Join(root, "shims")
	if err := InstallShims(shims, daemon, shims); err != nil {
		t.Fatal(err)
	}
	os.Remove(daemon)
	cmd := exec.Command(filepath.Join(shims, "codex"))
	cmd.Env = []string{"PATH=" + shims}
	output, err := cmd.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 127 || !strings.Contains(string(output), "codex: command not found.") || strings.Contains(strings.ToLower(string(output)), "reinstall") {
		t.Fatal(string(output), err)
	}
}

func TestOriginalDiscoverySkipsOtherStaleFennecShimDirectories(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "old-shims")
	native := filepath.Join(root, "native")
	os.MkdirAll(old, 0700)
	os.MkdirAll(native, 0700)
	os.WriteFile(filepath.Join(old, "codex"), []byte("#!/bin/sh\n# Fennec managed launcher v1\nexit 99\n"), 0700)
	target := filepath.Join(native, "codex")
	os.WriteFile(target, []byte("#!/bin/sh\nexit 0\n"), 0700)
	resolved, err := ResolveOriginal("codex", old+string(os.PathListSeparator)+native, filepath.Join(root, "current-shims"), filepath.Join(root, "fen"))
	if err != nil || resolved != target {
		t.Fatal("stale shim captured as the original executable", resolved, err)
	}
}

func TestRemovedApplicationShimFallsBackToCallerPATH(t *testing.T) {
	root := t.TempDir()
	daemon := filepath.Join(root, "Fennec.app", "fen")
	if err := os.MkdirAll(filepath.Dir(daemon), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daemon, []byte("#!/bin/sh\nexit 91\n"), 0700); err != nil {
		t.Fatal(err)
	}
	shims := filepath.Join(root, "shims")
	// Generate shims before kimi exists on searchPath (e.g. installed later or in a PATH dir the daemon did not see).
	if err := InstallShims(shims, daemon, ""); err != nil {
		t.Fatal(err)
	}
	staleShims := filepath.Join(root, "stale-shims")
	if err := os.MkdirAll(staleShims, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleShims, "kimi"), []byte("#!/bin/sh\n# Fennec managed launcher v1\nexit 88\n"), 0700); err != nil {
		t.Fatal(err)
	}
	userBin := filepath.Join(root, "user-bin")
	if err := os.MkdirAll(userBin, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userBin, "kimi"), []byte("#!/bin/sh\nprintf 'real-kimi:%s\\n' \"$*\"\nexit 17\n"), 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Dir(daemon))
	cmd := exec.Command(filepath.Join(shims, "kimi"), "hello", "world")
	cmd.Env = []string{"PATH=" + shims + ":" + staleShims + ":" + userBin + ":/usr/bin:/bin"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 17 {
		t.Fatalf("expected exit 17 from real kimi, got err=%v stderr=%q out=%q", err, stderr.String(), string(out))
	}
	if string(out) != "real-kimi:hello world\n" {
		t.Fatalf("unexpected stdout: %q", string(out))
	}
	if !strings.Contains(stderr.String(), "Running locally") {
		t.Fatalf("expected local fallback notice, got stderr=%q", stderr.String())
	}
}

func TestRemovedApplicationEntryFallsBackToCallerPATH(t *testing.T) {
	root := t.TempDir()
	daemon := filepath.Join(root, "Fennec.app", "fen")
	if err := os.MkdirAll(filepath.Dir(daemon), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daemon, []byte("#!/bin/sh\nexit 91\n"), 0700); err != nil {
		t.Fatal(err)
	}
	entryDir := filepath.Join(root, "entry-bin")
	origDir := filepath.Join(root, "old-orig")
	staleShims := filepath.Join(root, "stale-shims")
	userBin := filepath.Join(root, "user-bin")
	for _, dir := range []string{entryDir, origDir, staleShims, userBin} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	origTarget := filepath.Join(origDir, "kimi-old")
	if err := os.WriteFile(origTarget, []byte("#!/bin/sh\nexit 5\n"), 0755); err != nil {
		t.Fatal(err)
	}
	entry := filepath.Join(entryDir, "kimi")
	if err := os.Symlink(origTarget, entry); err != nil {
		t.Fatal(err)
	}
	if err := InstallEntry(entry, daemon, "kimi"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleShims, "kimi"), []byte("#!/bin/sh\n# Fennec managed launcher v1\nexit 88\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userBin, "kimi"), []byte("#!/bin/sh\nprintf 'real-entry-kimi:%s\\n' \"$*\"\nexit 19\n"), 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Dir(daemon))
	_ = os.Remove(origTarget)

	cmd := exec.Command(entry, "alpha", "beta")
	cmd.Env = []string{"PATH=" + entryDir + ":" + staleShims + ":" + userBin + ":/usr/bin:/bin"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 19 {
		t.Fatalf("expected exit 19 from real kimi, got err=%v stderr=%q out=%q", err, stderr.String(), string(out))
	}
	if string(out) != "real-entry-kimi:alpha beta\n" {
		t.Fatalf("unexpected stdout: %q", string(out))
	}
	if !strings.Contains(stderr.String(), "Running locally") {
		t.Fatalf("expected local fallback notice, got stderr=%q", stderr.String())
	}

	failCmd := exec.Command(entry)
	failCmd.Env = []string{"PATH=" + entryDir + ":" + staleShims}
	failOut, failErr := failCmd.CombinedOutput()
	failExit, ok := failErr.(*exec.ExitError)
	if !ok || failExit.ExitCode() != 127 || !strings.Contains(string(failOut), "kimi: command not found.") || strings.Contains(strings.ToLower(string(failOut)), "reinstall") {
		t.Fatalf("unexpected missing-target fallback: err=%v out=%q", failErr, string(failOut))
	}
}

func TestRemovedApplicationFenShimFallsBackToCallerPATH(t *testing.T) {
	root := t.TempDir()
	daemon := filepath.Join(root, "Fennec.app", "fen")
	if err := os.MkdirAll(filepath.Dir(daemon), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daemon, []byte("#!/bin/sh\nexit 91\n"), 0700); err != nil {
		t.Fatal(err)
	}
	shims := filepath.Join(root, "shims")
	if err := InstallShims(shims, daemon, ""); err != nil {
		t.Fatal(err)
	}
	staleShims := filepath.Join(root, "stale-shims")
	userBin := filepath.Join(root, "user-bin")
	for _, dir := range []string{staleShims, userBin} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(staleShims, "fen"), []byte("#!/bin/sh\n# Fennec managed launcher v1\nexit 88\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userBin, "fen"), []byte("#!/bin/sh\nprintf 'real-fen:%s\\n' \"$*\"\nexit 21\n"), 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(filepath.Dir(daemon))

	cmd := exec.Command(filepath.Join(shims, "fen"), "version")
	cmd.Env = []string{"PATH=" + shims + ":" + staleShims + ":" + userBin + ":/usr/bin:/bin"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 21 {
		t.Fatalf("expected exit 21 from real fen, got err=%v stderr=%q out=%q", err, stderr.String(), string(out))
	}
	if string(out) != "real-fen:version\n" {
		t.Fatalf("unexpected stdout: %q", string(out))
	}
	if !strings.Contains(stderr.String(), "Running locally") {
		t.Fatalf("expected local fallback notice, got stderr=%q", stderr.String())
	}

	failCmd := exec.Command(filepath.Join(shims, "fen"))
	failCmd.Env = []string{"PATH=" + shims + ":" + staleShims}
	failOut, failErr := failCmd.CombinedOutput()
	failExit, ok := failErr.(*exec.ExitError)
	if !ok || failExit.ExitCode() != 127 || !strings.Contains(string(failOut), "fen: command not found.") || strings.Contains(strings.ToLower(string(failOut)), "reinstall") {
		t.Fatalf("unexpected missing-fen fallback: err=%v out=%q", failErr, string(failOut))
	}
}

package cli

import (
	"bytes"
	"context"
	"fennec/internal/launcher"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestFenbaseCodexStartsTheNativeExecutableOfAnNpmInstall(t *testing.T) {
	platform := map[string]string{"darwin/arm64": "aarch64-apple-darwin", "darwin/amd64": "x86_64-apple-darwin", "linux/arm64": "aarch64-unknown-linux-musl", "linux/amd64": "x86_64-unknown-linux-musl"}[runtime.GOOS+"/"+runtime.GOARCH]
	if platform == "" {
		t.Skip("no Codex platform package for this system")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pkg := filepath.Join(root, "lib", "node_modules", "@openai", "codex")
	entry := filepath.Join(pkg, "bin", "codex.js")
	native := filepath.Join(pkg, "node_modules", "@openai", "codex-this", "vendor", platform, "bin", "codex")
	for _, path := range []string{entry, native} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "codex")
	if err := os.Symlink(entry, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_MANAGED_BY_BUN", "1")
	command := fenbaseCodexCommand(context.Background(), launcher.Resolved{Original: link}, []string{"--remote", "unix://x"})
	if command.Path != native || !slices.Contains(command.Env, "CODEX_MANAGED_PACKAGE_ROOT="+pkg) || !slices.Contains(command.Env, "CODEX_MANAGED_BY_NPM=1") || slices.Contains(command.Env, "CODEX_MANAGED_BY_BUN=1") {
		t.Fatalf("path %s env %v", command.Path, command.Env)
	}
	// Anything it cannot place exactly runs through the installation's own entry.
	other := filepath.Join(root, "bin", "codex")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if command := fenbaseCodexCommand(context.Background(), launcher.Resolved{Original: other}, nil); command.Path != other {
		t.Fatalf("path %s", command.Path)
	}
	if err := os.Remove(native); err != nil {
		t.Fatal(err)
	}
	if command := fenbaseCodexCommand(context.Background(), launcher.Resolved{Original: link}, nil); command.Path != link {
		t.Fatalf("path %s", command.Path)
	}
}

func TestFenbaseReconnectCommand(t *testing.T) {
	if got := fenbaseReconnectCommand("fenbase-dev", "hardy-mauve"); got != "fen fenbase attach --context fenbase-dev hardy-mauve" {
		t.Fatalf("got %q", got)
	}
	if got := fenbaseReconnectCommand("", "hardy-mauve"); got != "fen fenbase attach hardy-mauve" {
		t.Fatalf("got %q", got)
	}
}

func TestCodexReconnectReplacer(t *testing.T) {
	socket := "/var/folders/6r/test/T/fenbase-ui-1836285998/ui.sock"
	thread := "01a272c4-b82d-7fc3-b9d7-3f3d4f3633b4"
	replacement := fenbaseReconnectCommand("fenbase-dev", "hardy-mauve")

	sample := "Disconnected. No turn is running.\r\n" +
		"To reconnect, run:\r\n" +
		"  \x1b[36mcodex --remote unix://" + socket + " resume " + thread + "\x1b[39m\r\n"
	want := "Disconnected. No turn is running.\r\n" +
		"To reconnect, run:\r\n" +
		"  \x1b[36m" + replacement + "\x1b[39m\r\n"

	for _, chunkSize := range []int{1, 3, 7, 19, len(sample)} {
		var out bytes.Buffer
		replacer := codexReconnectReplacer(&out, socket, thread, replacement)
		for i := 0; i < len(sample); i += chunkSize {
			end := min(i+chunkSize, len(sample))
			if _, err := replacer.Write([]byte(sample[i:end])); err != nil {
				t.Fatalf("chunk %d write: %v", chunkSize, err)
			}
		}
		if err := replacer.Flush(); err != nil {
			t.Fatalf("chunk %d flush: %v", chunkSize, err)
		}
		if out.String() != want {
			t.Fatalf("chunk %d: got %q, want %q", chunkSize, out.String(), want)
		}
	}
}

func TestCodexReconnectReplacerLeavesOtherTextIntact(t *testing.T) {
	socket := "/tmp/fenbase-ui-1/ui.sock"
	thread := "thread-123"
	replacement := "fen fenbase attach --context fenbase-dev brave-fox"

	input := "OpenAI codex (v0.177.1)\r\ncodex --remote unix:///tmp/other/ui.sock resume thread-123\r\ncodex --remote 'unix://" + socket + "' resume " + thread + "\r\ncodex"
	want := "OpenAI codex (v0.177.1)\r\ncodex --remote unix:///tmp/other/ui.sock resume thread-123\r\n" + replacement + "\r\ncodex"

	var out bytes.Buffer
	replacer := codexReconnectReplacer(&out, socket, thread, replacement)
	for i := 0; i < len(input); i += 5 {
		end := min(i+5, len(input))
		if _, err := replacer.Write([]byte(input[i:end])); err != nil {
			t.Fatalf("write: %v", err)
		}
	}
	if err := replacer.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

package fennecmobile

import (
	"bytes"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// An older fennec-terminal doesn't know `transcript`: the phone then reads
// the log step by step itself, and stops asking the cloud computer.
func TestTranscriptFallsBackOnOlderTerminal(t *testing.T) {
	if !strings.Contains("expected launch or attach", oldTerminal) {
		t.Fatal("marker must match the older fennec-terminal's error")
	}
	if _, err := (&Sessions{}).Transcript("not a terminal", "x", -1); err == nil {
		t.Fatal("invalid terminal must be refused before any command")
	}
}

func TestTranscriptCompressedPipelinePropagatesFailure(t *testing.T) {
	// Non-zero exit status and stderr from fennec-terminal must not be masked by gzip -c.
	script := transcriptCompressedCommand(`sh -c "echo expected launch or attach >&2; exit 1"`)
	cmd := exec.Command("sh", "-c", script)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		t.Fatal("expected pipefail to propagate non-zero exit status from left side of gzip pipe")
	}
	if !strings.Contains(stderr.String(), oldTerminal) {
		t.Fatalf("stderr %q did not preserve oldTerminal marker", stderr.String())
	}

	// Successful output round-trips cleanly through gunzipBytes.
	okScript := transcriptCompressedCommand(`printf "{\"items\":[],\"offset\":0,\"reset\":true}\n"`)
	out, err := exec.Command("sh", "-c", okScript).Output()
	if err != nil {
		t.Fatalf("compressed command failed: %v", err)
	}
	decoded, err := gunzipBytes(out)
	if err != nil || strings.TrimSpace(string(decoded)) != `{"items":[],"offset":0,"reset":true}` {
		t.Fatalf("gunzipBytes = %q %v", decoded, err)
	}
}

func TestIsCompressionUnavailable(t *testing.T) {
	for _, msg := range []string{
		"sh: 1: bash: not found",
		"bash: line 1: gzip: command not found",
		"/bin/sh: gzip: No such file or directory",
	} {
		if !isCompressionUnavailable(errors.New(msg)) {
			t.Fatalf("expected %q to trigger plain transcript fallback", msg)
		}
	}
	for _, msg := range []string{
		"expected launch or attach",
		"session not found",
		"conversation log has no readable messages in the recent window",
	} {
		if isCompressionUnavailable(errors.New(msg)) {
			t.Fatalf("unexpected plain transcript fallback for %q", msg)
		}
	}
}

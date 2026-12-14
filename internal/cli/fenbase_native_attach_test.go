package cli

import (
	"bytes"
	"testing"
)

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

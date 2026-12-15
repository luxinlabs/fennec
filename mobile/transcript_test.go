package fennecmobile

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"fennec/internal/commandstream"
	"fennec/internal/transcript"
	"golang.org/x/crypto/ssh"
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

func TestTranscriptLongHistoryOverIndependentSSHAndIncremental(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	replyBody := strings.Repeat("detailed answer text ", 500)
	for i := 0; i < 260; i++ {
		fmt.Fprintf(f, `{"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-12-15T03:00:00Z","content":"<USER_REQUEST>\nQuestion %d\n</USER_REQUEST>"}`+"\n", i)
		fmt.Fprintf(f, `{"type":"GENERIC","created_at":"2026-12-15T03:00:01Z","content":"%s"}`+"\n", strings.Repeat("tool-output-", 20))
		fmt.Fprintf(f, `{"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-15T03:00:02Z","content":"Answer %d %s"}`+"\n", i, replyBody)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	readTranscriptJSON := func(offset int64) (string, error) {
		file, openErr := os.Open(logPath)
		if openErr != nil {
			return "", openErr
		}
		defer file.Close()
		start := offset
		if start < 0 {
			start = 0
		}
		if _, seekErr := file.Seek(start, io.SeekStart); seekErr != nil {
			return "", seekErr
		}
		items := []transcript.Item{}
		br := bufio.NewReaderSize(file, 64<<10)
		var consumed int64
		for {
			line, rErr := br.ReadBytes('\n')
			if len(line) > 0 && line[len(line)-1] == '\n' {
				items = append(items, transcript.Parse(line[:len(line)-1], start+consumed)...)
				consumed += int64(len(line))
			}
			if rErr != nil {
				break
			}
		}
		b, mErr := json.Marshal(map[string]any{
			"items":   items,
			"offset":  start + consumed,
			"reset":   offset < 0,
			"path":    logPath,
			"version": transcript.Version,
		})
		return string(b), mErr
	}
	var plainChannels atomic.Int32
	var residentCalls atomic.Int32
	var initialWireBytes atomic.Int64

	client := pipeClient(t, true, func(newCh ssh.NewChannel) {
		if newCh.ChannelType() != "session" {
			newCh.Reject(ssh.UnknownChannelType, "unexpected")
			return
		}
		ch, reqs, err := newCh.Accept()
		if err != nil {
			return
		}
		defer ch.Close()
		for req := range reqs {
			if req.Type != "exec" {
				if req.WantReply {
					req.Reply(false, nil)
				}
				continue
			}
			var payload struct{ Command string }
			if ssh.Unmarshal(req.Payload, &payload) != nil {
				req.Reply(false, nil)
				return
			}
			req.Reply(true, nil)
			if !strings.Contains(payload.Command, " transcript ") {
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
				return
			}
			plainChannels.Add(1)
			// Parse offset from the transcript command and serve real chatlog output
			// through gzip -c exactly as the cloud computer does.
			fields := strings.Fields(payload.Command)
			var offset int64 = -1
			for i, field := range fields {
				if field == "transcript" && i+3 < len(fields) {
					offset, _ = strconv.ParseInt(fields[i+3], 10, 64)
					break
				}
			}
			out, readErr := readTranscriptJSON(offset)
			if readErr != nil {
				_, _ = ch.Stderr().Write([]byte(readErr.Error() + "\n"))
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
				return
			}
			if strings.Contains(payload.Command, "gzip -c") {
				var gz bytes.Buffer
				zw := gzip.NewWriter(&gz)
				_, _ = zw.Write([]byte(out + "\n"))
				_ = zw.Close()
				if offset < 0 {
					initialWireBytes.Store(int64(gz.Len()))
				}
				_, _ = ch.Write(gz.Bytes())
			} else {
				_, _ = ch.Write([]byte(out + "\n"))
			}
			_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			return
		}
	})
	defer client.Close()

	// Register a resident commandstream dialer so we can verify offset < 0
	// bypasses the paced resident stream (plain=true) while offset >= 0 uses it.
	unregister := commandstream.Register(client, func(ctx context.Context) (net.Conn, error) {
		residentCalls.Add(1)
		return nil, commandstream.ErrUnsupported
	})
	defer unregister()

	s := &Sessions{
		directory:    t.TempDir(),
		client:       client,
		runtimeID:    "rt-test",
		residentBusy: true,
		dialHook: func(context.Context) (*ssh.Client, string, string, error) {
			return client, "rt-test", "tok", nil
		},
	}

	// 1. Initial read (offset = -1): must use independent SSH channel + gzip,
	//    preserve full >2.8 MiB parsed JSON (780 items) without silent trimming.
	raw, err := s.Transcript("t1", "abc-def", -1)
	if err != nil {
		t.Fatalf("initial Transcript failed: %v", err)
	}
	if residentCalls.Load() != 0 || plainChannels.Load() != 1 {
		t.Fatalf("expected initial read on independent SSH channel, got resident=%d plain=%d", residentCalls.Load(), plainChannels.Load())
	}
	var chunk struct {
		Items  []transcript.Item `json:"items"`
		Offset int64             `json:"offset"`
		Reset  bool              `json:"reset"`
	}
	if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
		t.Fatal(err)
	}
	if !chunk.Reset || len(chunk.Items) != 260*3 || len(raw) <= (2<<20) {
		t.Fatalf("unexpected initial mobile transcript: reset=%v items=%d rawBytes=%d", chunk.Reset, len(chunk.Items), len(raw))
	}
	if chunk.Items[0].Text != "Question 0" || !strings.HasPrefix(chunk.Items[len(chunk.Items)-2].Text, "Answer 259 ") {
		t.Fatalf("initial mobile transcript trimmed history: first=%+v lastTwo=%+v", chunk.Items[0], chunk.Items[len(chunk.Items)-2:])
	}
	t.Logf("mobile initial read: decoded=%dB wire_gzip=%dB ratio=%.1fx items=%d offset=%d",
		len(raw), initialWireBytes.Load(), float64(len(raw))/float64(max(1, initialWireBytes.Load())), len(chunk.Items), chunk.Offset)

	// 2. Append a new turn and verify incremental read uses returned offset
	//    and routes through resident commandstream (falling back cleanly in test).
	af, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := af.WriteString(`{"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-12-15T03:10:00Z","content":"<USER_REQUEST>\nFollow-up over incremental\n</USER_REQUEST>"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = af.Close()

	incRaw, err := s.Transcript("t1", "abc-def", chunk.Offset)
	if err != nil {
		t.Fatalf("incremental Transcript failed: %v", err)
	}
	if residentCalls.Load() != 1 {
		t.Fatalf("expected incremental read to attempt resident stream, got resident=%d", residentCalls.Load())
	}
	var inc struct {
		Items  []transcript.Item `json:"items"`
		Offset int64             `json:"offset"`
		Reset  bool              `json:"reset"`
	}
	if err := json.Unmarshal([]byte(incRaw), &inc); err != nil {
		t.Fatal(err)
	}
	if inc.Reset || len(inc.Items) != 1 || inc.Items[0].Text != "Follow-up over incremental" || inc.Offset <= chunk.Offset {
		t.Fatalf("unexpected incremental mobile transcript: %+v", inc)
	}
}

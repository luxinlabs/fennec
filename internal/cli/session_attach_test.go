package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
	"fennec/internal/control"
)

func TestSessionAttachImportsAndPostsAttachments(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "pr.diff")
	second := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(first, []byte("diff --git a/a b/a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("# notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	absFirst, _ := filepath.Abs(first)
	absSecond, _ := filepath.Abs(second)
	attachmentA := board.Attachment{ID: strings.Repeat("a", 64), Name: "pr.diff", MediaType: "text/plain", Size: 18}
	attachmentB := board.Attachment{ID: strings.Repeat("b", 64), Name: "notes.md", MediaType: "text/markdown", Size: 8}

	t.Run("steer", func(t *testing.T) {
		var imports []map[string]any
		err := runSessionCommand([]string{"steer", "--project", "p", "--number", "1", "--body", "review this", "--attach", first, "--json"}, strings.NewReader(""), io.Discard, func(_ context.Context, method string, params map[string]any, into any) error {
			if method == "board.attachment.import" {
				imports = append(imports, params)
				return json.Unmarshal(mustJSON(t, attachmentA), into)
			}
			if method != "board.call" || params["path"] != "/v1/projects/p/requests/1/continue" {
				t.Fatalf("unexpected call: %s %v", method, params)
			}
			body := params["body"].(map[string]any)
			if body["body"] != "review this" || body["author"] != "me" {
				t.Fatalf("wrong body: %#v", body)
			}
			got, ok := body["attachments"].([]board.Attachment)
			if !ok || len(got) != 1 || got[0] != attachmentA {
				t.Fatalf("attachments not posted: %#v", body["attachments"])
			}
			return json.Unmarshal([]byte(`{"status":"working","messages":[{"uid":"follow-1","id":2,"author":"me","body":"review this","follow_up":true}],"runs":[{"id":"run-1","state":"running","input_uids":["follow-1"]}]}`), into)
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(imports) != 1 || imports[0]["path"] != absFirst || imports[0]["kind"] != "file" || imports[0]["name"] != "pr.diff" {
			t.Fatalf("bad import: %#v", imports)
		}
	})

	t.Run("create", func(t *testing.T) {
		var imports []map[string]any
		err := runSessionCommand([]string{"create", "--project", "p", "--title", "Review", "--body", "please review", "--attach", first, "--attach", second, "--agent", "codex", "--local", "--json"}, strings.NewReader(""), io.Discard, func(_ context.Context, method string, params map[string]any, into any) error {
			if method == "board.attachment.import" {
				imports = append(imports, params)
				if params["name"] == "pr.diff" {
					return json.Unmarshal(mustJSON(t, attachmentA), into)
				}
				return json.Unmarshal(mustJSON(t, attachmentB), into)
			}
			if method != "board.call" || params["path"] != "/v1/projects/p/requests" {
				t.Fatalf("unexpected call: %s %v", method, params)
			}
			body := params["body"].(map[string]any)
			got, ok := body["attachments"].([]board.Attachment)
			if !ok || len(got) != 2 || got[0] != attachmentA || got[1] != attachmentB {
				t.Fatalf("attachments not posted: %#v", body["attachments"])
			}
			if _, present := body["attachments"]; !present {
				t.Fatal("attachments missing")
			}
			return json.Unmarshal([]byte(`{}`), into)
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(imports) != 2 || imports[0]["path"] != absFirst || imports[0]["name"] != "pr.diff" ||
			imports[1]["path"] != absSecond || imports[1]["name"] != "notes.md" ||
			imports[0]["kind"] != "file" || imports[1]["kind"] != "file" {
			t.Fatalf("bad imports: %#v", imports)
		}
	})

	t.Run("without attach payload unchanged", func(t *testing.T) {
		err := runSessionCommand([]string{"steer", "--project", "p", "--number", "1", "--body", "plain", "--json"}, strings.NewReader(""), io.Discard, func(_ context.Context, method string, params map[string]any, into any) error {
			if method != "board.call" {
				t.Fatalf("unexpected method %s", method)
			}
			body := params["body"].(map[string]any)
			if _, present := body["attachments"]; present {
				t.Fatalf("attachments present without --attach: %#v", body)
			}
			if len(body) != 2 || body["author"] != "me" || body["body"] != "plain" {
				t.Fatalf("payload changed: %#v", body)
			}
			return json.Unmarshal([]byte(`{"status":"working","messages":[{"uid":"follow-1","id":2,"author":"me","body":"plain","follow_up":true}],"runs":[{"id":"run-1","state":"running","input_uids":["follow-1"]}]}`), into)
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("base name only from parent path", func(t *testing.T) {
		nested := filepath.Join(dir, "nested")
		if err := os.MkdirAll(nested, 0o700); err != nil {
			t.Fatal(err)
		}
		rel := filepath.Join(nested, "pr.diff")
		if err := os.WriteFile(rel, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		err := runSessionCommand([]string{"steer", "--project", "p", "--number", "1", "--body", "ok", "--attach", filepath.Join(nested, "..", "nested", "pr.diff"), "--json"}, strings.NewReader(""), io.Discard, func(_ context.Context, method string, params map[string]any, into any) error {
			if method == "board.attachment.import" {
				if params["name"] != "pr.diff" {
					t.Fatalf("staged name was not base: %#v", params)
				}
				return json.Unmarshal(mustJSON(t, attachmentA), into)
			}
			return json.Unmarshal([]byte(`{"status":"working","messages":[{"uid":"follow-1","id":2,"author":"me","body":"ok","follow_up":true}],"runs":[{"id":"run-1","state":"running","input_uids":["follow-1"]}]}`), into)
		})
		if err != nil {
			t.Fatal(err)
		}
	})
}

func TestSessionAttachRejectsBeforeConnecting(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.bin")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	over := filepath.Join(dir, "over.bin")
	if err := os.WriteFile(over, make([]byte, board.MaxFileBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	ok := filepath.Join(dir, "ok.txt")
	if err := os.WriteFile(ok, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	subdir := filepath.Join(dir, "subdir")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.txt")
	nine := []string{"steer", "--project", "p", "--number", "1", "--body", "x"}
	for i := 0; i < board.MaxAttachments+1; i++ {
		path := filepath.Join(dir, "f"+string(rune('a'+i))+".txt")
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		nine = append(nine, "--attach", path)
	}
	for _, args := range [][]string{
		{"status", "--project", "p", "--number", "1", "--attach", ok},
		{"steer", "--project", "p", "--number", "1", "--body", "x", "--attach", missing},
		{"steer", "--project", "p", "--number", "1", "--body", "x", "--attach", subdir},
		{"steer", "--project", "p", "--number", "1", "--body", "x", "--attach", empty},
		{"steer", "--project", "p", "--number", "1", "--body", "x", "--attach", over},
		{"steer", "--project", "p", "--number", "1", "--body", "x", "--attach", ""},
		{"steer", "--project", "p", "--number", "1", "--body", "x", "--attach", ".."},
		{"steer", "--project", "p", "--number", "1", "--body", "x", "--attach", ok, "--attach", ok},
		nine,
	} {
		err := runSessionCommand(append(args, "--json"), strings.NewReader(""), io.Discard, func(context.Context, string, map[string]any, any) error {
			t.Fatal("invalid input reached daemon")
			return nil
		})
		if ExitCode(err) != 2 || !json.Valid([]byte(err.Error())) {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestSessionAttachKeepsInlineBodyCap(t *testing.T) {
	dir := t.TempDir()
	attach := filepath.Join(dir, "extra.bin")
	payload := make([]byte, 200<<10)
	for i := range payload {
		payload[i] = byte(i*3 + 7)
	}
	if err := os.WriteFile(attach, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	overBody := strings.Repeat("x", (64<<10)+1)
	exactBody := strings.Repeat("y", 64<<10)
	attachment := board.Attachment{
		ID:        sha256Hex(payload),
		Name:      "extra.bin",
		MediaType: "application/octet-stream",
		Size:      int64(len(payload)),
	}

	for _, args := range [][]string{
		{"steer", "--project", "p", "--number", "1", "--body", overBody},
		{"steer", "--project", "p", "--number", "1", "--body", overBody, "--attach", attach},
		{"create", "--project", "p", "--title", "T", "--body", overBody, "--local"},
		{"create", "--project", "p", "--title", "T", "--body", overBody, "--attach", attach, "--local"},
	} {
		err := runSessionCommand(append(args, "--json"), strings.NewReader(""), io.Discard, func(context.Context, string, map[string]any, any) error {
			t.Fatal("oversize body reached daemon")
			return nil
		})
		if ExitCode(err) != 2 {
			t.Fatalf("%v: %v", args, err)
		}
	}

	err := runSessionCommand([]string{"steer", "--project", "p", "--number", "1", "--body", exactBody, "--attach", attach, "--json"}, strings.NewReader(""), io.Discard, func(_ context.Context, method string, params map[string]any, into any) error {
		if method == "board.attachment.import" {
			return json.Unmarshal(mustJSON(t, attachment), into)
		}
		body := params["body"].(map[string]any)
		if body["body"] != exactBody {
			t.Fatal("exact 64 KiB body rejected")
		}
		got := body["attachments"].([]board.Attachment)
		if len(got) != 1 || got[0].ID != attachment.ID {
			t.Fatalf("missing attachment: %#v", body["attachments"])
		}
		return json.Unmarshal([]byte(`{"status":"working","messages":[{"uid":"follow-1","id":2,"author":"me","body":"x","follow_up":true}],"runs":[{"id":"run-1","state":"running","input_uids":["follow-1"]}]}`), into)
	})
	if err != nil {
		t.Fatal(err)
	}

	err = runSessionCommand([]string{"steer", "--project", "p", "--number", "1", "--body", string(payload), "--json"}, strings.NewReader(""), io.Discard, func(context.Context, string, map[string]any, any) error {
		t.Fatal("200 KiB body reached daemon")
		return nil
	})
	if ExitCode(err) != 2 {
		t.Fatalf("200 KiB as body should fail: %v", err)
	}

	err = runSessionCommand([]string{"steer", "--project", "p", "--number", "1", "--body", "short prompt", "--attach", attach, "--json"}, strings.NewReader(""), io.Discard, func(_ context.Context, method string, params map[string]any, into any) error {
		if method == "board.attachment.import" {
			if params["kind"] != "file" || params["name"] != "extra.bin" {
				t.Fatalf("bad import: %#v", params)
			}
			return json.Unmarshal(mustJSON(t, attachment), into)
		}
		got := params["body"].(map[string]any)["attachments"].([]board.Attachment)
		if len(got) != 1 || got[0].Size != int64(len(payload)) {
			t.Fatalf("large attach not posted: %#v", got)
		}
		return json.Unmarshal([]byte(`{"status":"working","messages":[{"uid":"follow-1","id":2,"author":"me","body":"short prompt","follow_up":true}],"runs":[{"id":"run-1","state":"running","input_uids":["follow-1"]}]}`), into)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestSessionCallerForwardsTimeoutOnNonGETBoardCall(t *testing.T) {
	type seen struct {
		timeoutMS int64
		budget    time.Duration
	}
	got := make(chan seen, 1)
	client := serveBoardForTest(t, map[string]control.Handler{
		"board.call": func(ctx context.Context, raw json.RawMessage) (any, error) {
			var params struct {
				TimeoutMS int64 `json:"timeout_ms"`
			}
			_ = json.Unmarshal(raw, &params)
			deadline, _ := ctx.Deadline()
			got <- seen{params.TimeoutMS, time.Until(deadline)}
			return "ok", nil
		},
	})

	for _, test := range []struct {
		name       string
		timeout    time.Duration
		wantParam  time.Duration
		wantBudget time.Duration
	}{
		{"180s POST", 180 * time.Second, 180 * time.Second, 180 * time.Second},
		{"above cap", 15 * time.Minute, 15 * time.Minute, control.BoardMaxTimeout},
		{"no deadline", 0, 0, control.BoardDefaultTimeout},
	} {
		ctx := context.Background()
		if test.timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, test.timeout)
			defer cancel()
		}
		params := map[string]any{"method": "POST", "path": "/v1/projects/p/requests", "body": map[string]any{}}
		var result string
		if err := callSessionControl(ctx, client, "board.call", params, &result); err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if _, mutated := params["timeout_ms"]; mutated {
			t.Fatalf("%s: caller params map was mutated", test.name)
		}
		observed := <-got
		if test.wantParam == 0 {
			if observed.timeoutMS != 0 {
				t.Fatalf("%s: unexpected timeout_ms %d", test.name, observed.timeoutMS)
			}
		} else if param := time.Duration(observed.timeoutMS) * time.Millisecond; param < test.wantParam-5*time.Second || param > test.wantParam {
			t.Fatalf("%s: timeout_ms %d, want about %s", test.name, observed.timeoutMS, test.wantParam)
		}
		if observed.budget < test.wantBudget-5*time.Second || observed.budget > test.wantBudget {
			t.Fatalf("%s: handler budget %s, want about %s", test.name, observed.budget, test.wantBudget)
		}
	}

	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	var result string
	if err := callSessionControl(expired, client, "board.call", map[string]any{"method": "POST", "path": "/v1/projects/p/requests"}, &result); err == nil {
		t.Fatal("expired deadline unexpectedly succeeded")
	}
}

func TestSessionAttachScalesDefaultTimeout(t *testing.T) {
	big := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(big, make([]byte, board.MaxFileBytes), 0o644); err != nil {
		t.Fatal(err)
	}
	attachment := board.Attachment{ID: strings.Repeat("a", 64), Name: "big.bin", MediaType: "application/octet-stream", Size: board.MaxFileBytes}

	for _, test := range []struct {
		name string
		args []string
		want time.Duration
	}{
		{"8 MiB default", []string{"create", "--project", "p", "--title", "T", "--body", "B", "--attach", big, "--local", "--json"}, attachTimeoutFor(time.Minute, board.MaxFileBytes)},
		{"no attach default", []string{"create", "--project", "p", "--title", "T", "--body", "B", "--local", "--json"}, time.Minute},
		{"explicit timeout wins", []string{"create", "--project", "p", "--title", "T", "--body", "B", "--attach", big, "--timeout", "4m", "--local", "--json"}, 4 * time.Minute},
	} {
		var left time.Duration
		err := runSessionCommand(test.args, strings.NewReader(""), io.Discard, func(ctx context.Context, method string, _ map[string]any, into any) error {
			if method == "board.attachment.import" {
				return json.Unmarshal(mustJSON(t, attachment), into)
			}
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Fatalf("%s: missing deadline", test.name)
			}
			left = time.Until(deadline)
			return json.Unmarshal([]byte(`{}`), into)
		})
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if left < test.want-5*time.Second || left > test.want {
			t.Fatalf("%s: deadline %s, want about %s", test.name, left, test.want)
		}
	}
	if got := attachTimeoutFor(time.Minute, board.MaxFileBytes); got <= time.Minute {
		t.Fatalf("8 MiB timeout %s did not exceed 1m default", got)
	}
	if got := attachTimeoutFor(time.Minute, 8*board.MaxFileBytes); got != control.BoardMaxTimeout {
		t.Fatalf("max attachments timeout %s, want %s", got, control.BoardMaxTimeout)
	}
}

func TestSessionAttachUploadProgress(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.bin")
	second := filepath.Join(dir, "b.bin")
	if err := os.WriteFile(first, make([]byte, 1536), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, make([]byte, 512), 0o644); err != nil {
		t.Fatal(err)
	}
	att := board.Attachment{ID: strings.Repeat("a", 64), Name: "a.bin", MediaType: "application/octet-stream", Size: 1536}
	call := func(_ context.Context, method string, _ map[string]any, into any) error {
		if method == "board.attachment.import" {
			return json.Unmarshal(mustJSON(t, att), into)
		}
		return json.Unmarshal([]byte(`{"number":1}`), into)
	}
	args := []string{"create", "--project", "p", "--title", "T", "--body", "B", "--attach", first, "--attach", second, "--local", "--json"}

	var ttyOut, ttyErr bytes.Buffer
	if err := runSessionCommandWithProgress(args, strings.NewReader(""), &ttyOut, &ttyErr, true, call); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ttyErr.String(), "Uploading 2 attachment(s), 2.0 KiB total... ") || !strings.HasSuffix(ttyErr.String(), "\r\033[2K") {
		t.Fatalf("bad tty progress: %q", ttyErr.String())
	}

	var plainOut, plainErr bytes.Buffer
	if err := runSessionCommandWithProgress(args, strings.NewReader(""), &plainOut, &plainErr, false, call); err != nil {
		t.Fatal(err)
	}
	if plainErr.Len() != 0 {
		t.Fatalf("unexpected non-tty progress: %q", plainErr.String())
	}
	if !bytes.Equal(ttyOut.Bytes(), plainOut.Bytes()) || isTerminalWriter(&plainErr) {
		t.Fatalf("stdout changed: tty=%q plain=%q", ttyOut.String(), plainOut.String())
	}
}

func TestSessionCreatePrechecksCloudModelBeforeAttach(t *testing.T) {
	file := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(file, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	att := board.Attachment{ID: strings.Repeat("a", 64), Name: "big.bin", MediaType: "application/octet-stream", Size: 4}
	argsFor := func(agent, model string) []string {
		return []string{"create", "--project", "p", "--title", "T", "--body", "B", "--agent", agent, "--model", model, "--attach", file, "--cloud", "--json"}
	}
	err := runSessionCommand(argsFor("codex", "bad-model"), strings.NewReader(""), io.Discard, func(_ context.Context, method string, params map[string]any, into any) error {
		if method != "model.get" || params["agent"] != "codex" {
			t.Fatalf("unexpected call before model check: %s %v", method, params)
		}
		return json.Unmarshal([]byte(`{"agent":"codex","models":[{"id":""},{"id":"gpt-5.4"},{"id":"gpt-5.3"}]}`), into)
	})
	if ExitCode(err) != 2 || !strings.Contains(err.Error(), board.ModelRefused) || !strings.Contains(err.Error(), `codex has no model \"bad-model\"; choose one of: gpt-5.4, gpt-5.3`) {
		t.Fatalf("bad refusal: %v (exit %d)", err, ExitCode(err))
	}
	for _, tc := range []struct {
		agent, model string
		modelErr     error
		wantMethods  string
	}{
		{"codex", "gpt-5.4", nil, "model.get,board.attachment.import,board.call"},
		{"kimi", "custom", nil, "board.attachment.import,board.call"},
		{"codex", "custom", errors.New("unavailable"), "model.get,board.attachment.import,board.call"},
	} {
		var seen []string
		err := runSessionCommand(argsFor(tc.agent, tc.model), strings.NewReader(""), io.Discard, func(_ context.Context, method string, _ map[string]any, into any) error {
			seen = append(seen, method)
			switch method {
			case "model.get":
				if tc.modelErr != nil {
					return tc.modelErr
				}
				return json.Unmarshal([]byte(`{"agent":"codex","models":[{"id":""},{"id":"gpt-5.4"}]}`), into)
			case "board.attachment.import":
				return json.Unmarshal(mustJSON(t, att), into)
			default:
				return json.Unmarshal([]byte(`{"number":1}`), into)
			}
		})
		if err != nil || strings.Join(seen, ",") != tc.wantMethods {
			t.Fatalf("%s/%s: err=%v seen=%v want %s", tc.agent, tc.model, err, seen, tc.wantMethods)
		}
	}
}

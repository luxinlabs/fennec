package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"fennec/internal/board"
	"fennec/internal/control"
)

func TestSessionCommandLifecycleUsesBoardAPI(t *testing.T) {
	store := board.Store{Home: t.TempDir()}
	project, err := store.CreateProject(board.Project{Name: "CLI lifecycle"})
	if err != nil {
		t.Fatal(err)
	}
	var stopped string
	call := func(ctx context.Context, method string, params map[string]any, into any) error {
		if method == "agent.account.get" || method == "agents.list" {
			return errors.New("readiness unavailable in test")
		}
		if method == "sessions.stop" || method == "sessions.read" {
			request, err := store.Request(project.ID, 1)
			if err != nil {
				return err
			}
			if params["session_id"] != request.Session {
				t.Fatalf("wrong session: %v", params)
			}
			if method == "sessions.stop" {
				stopped = request.Session
				_, err = store.Fail(project.ID, 1, stopped)
			}
			if err != nil {
				return err
			}
			return json.Unmarshal([]byte(`{"text":"latest terminal output"}`), into)
		}
		if method != "board.call" {
			t.Fatalf("unexpected method: %s", method)
		}
		body, err := json.Marshal(params["body"])
		if err != nil {
			return err
		}
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(params["method"].(string), params["path"].(string), bytes.NewReader(body))
		request.Host = "board.fennec"
		store.Handler().ServeHTTP(recorder, request)
		if recorder.Code != 200 {
			t.Fatalf("HTTP %d: %s", recorder.Code, recorder.Body.String())
		}
		if strings.HasSuffix(params["path"].(string), "/continue") {
			// The scheduler types the follow-up into the session and, once
			// the agent has submitted it, records it (steer waits for that).
			var posted board.Request
			if err := json.Unmarshal(recorder.Body.Bytes(), &posted); err != nil {
				return err
			}
			uids := []string{}
			for _, m := range posted.PendingFollowUps() {
				uids = append(uids, m.UID)
			}
			if _, err := store.Steer(project.ID, 1, posted.Session, uids); err != nil {
				return err
			}
		}
		return json.Unmarshal(recorder.Body.Bytes(), into)
	}
	run := func(action, input string, args ...string) []byte {
		t.Helper()
		command := []string{action, "--project", project.ID, "--json"}
		if action != "create" {
			command = append(command, "--number", "1")
		}
		var output bytes.Buffer
		if err := runSessionCommand(append(command, args...), strings.NewReader(input), &output, call); err != nil {
			t.Fatal(err)
		}
		if !json.Valid(output.Bytes()) {
			t.Fatalf("invalid JSON: %s", output.String())
		}
		return output.Bytes()
	}
	run("create", "Keep this requirement\nincluding its second line", "--title", "CLI test", "--body", "-", "--agent", "codex")
	created, _ := store.Request(project.ID, 1)
	if created.Agent != "codex" || created.Messages[0].Body != "Keep this requirement\nincluding its second line" {
		t.Fatalf("bad create: %+v", created)
	}
	if _, err = store.Reconcile(project.ID, 1, created.Session, "live"); err != nil {
		t.Fatal(err)
	}
	run("steer", "Additional instruction", "--body", "-")
	steered, _ := store.Request(project.ID, 1)
	if steered.Session != created.Session || !steered.Messages[len(steered.Messages)-1].FollowUp {
		t.Fatalf("steer did not preserve running session: %+v", steered)
	}
	if !bytes.Contains(run("status", ""), []byte("Additional instruction")) {
		t.Fatal("status omitted messages")
	}
	if !bytes.Contains(run("output", ""), []byte("latest terminal output")) {
		t.Fatal("output omitted terminal")
	}
	run("stop", "")
	if stopped != created.Session {
		t.Fatal("stop did not target current session")
	}
	run("retry", "")
	retried, _ := store.Request(project.ID, 1)
	if retried.Session == created.Session {
		t.Fatal("retry did not start a new run")
	}
	if _, err = store.Fail(project.ID, 1, retried.Session); err != nil {
		t.Fatal(err)
	}
	run("done", "")
	finished, _ := store.Request(project.ID, 1)
	if finished.Status != board.Resolved {
		t.Fatalf("not done: %s", finished.Status)
	}
}

func TestSessionAnswerPayloadAndFence(t *testing.T) {
	for _, test := range []struct {
		name  string
		args  []string
		input string
		allow *bool
		text  string
		picks string
	}{
		{name: "text", args: []string{"--text", "-"}, input: "Use blue", text: "Use blue"},
		{name: "picks", args: []string{"--picks", "[[0],[1,2]]"}, picks: "[[0],[1,2]]"},
		{name: "allow", args: []string{"--allow"}, allow: boolPointer(true)},
		{name: "deny", args: []string{"--deny", "--text", "Use a safer command"}, allow: boolPointer(false), text: "Use a safer command"},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := append([]string{"answer", "--project", "project", "--number", "7", "--question", "question-id"}, test.args...)
			err := runSessionCommand(args, strings.NewReader(test.input), io.Discard, func(_ context.Context, method string, params map[string]any, into any) error {
				if method != "board.call" || params["path"] != "/v1/projects/project/requests/7/answer" {
					t.Fatalf("wrong route: %s %v", method, params)
				}
				answer := params["body"].(board.Answer)
				if answer.Question != "question-id" || answer.Text != test.text {
					t.Fatalf("wrong answer: %+v", answer)
				}
				if test.allow != nil && (answer.Allow == nil || *test.allow != *answer.Allow) {
					t.Fatal("permission decision lost")
				}
				if test.picks != "" {
					raw, _ := json.Marshal(answer.Picks)
					if string(raw) != test.picks {
						t.Fatal("picks lost")
					}
				}
				return json.Unmarshal([]byte(`{}`), into)
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func boolPointer(value bool) *bool { return &value }

func TestSessionCommandRejectsInputBeforeConnecting(t *testing.T) {
	for _, args := range [][]string{
		{"delete"},
		{"status", "--project", "../other", "--number", "1"},
		{"status", "--project", "p", "--number", "0"},
		{"status", "--project", "p", "--number", "1", "--body", "ignored"},
		{"status", "--project", "p", "--number", "1", "--body-file", "ignored.txt"},
		{"status", "--project", "p", "--number", "1", "--attach", "ignored.txt"},
		{"create", "--project", "p", "--title", "Title", "--body", " "},
		{"create", "--project", "p", "--title", "Title", "--body", "-"},
		{"create", "--project", "p", "--title", "Title", "--body", "Text", "--agent", "invalid"},
		{"create", "--project", "p", "--title", "Title", "--body", "Text", "--cloud", "--local"},
		{"create", "--project", "p", "--title", "Title", "--body", "Text", "--model", "gpt-6.2-sol"},
		{"create", "--project", "p", "--title", "Title", "--body", "Text", "--agent", "codex", "--model", "gpt 6; rm"},
		{"answer", "--project", "p", "--number", "1", "--allow"},
		{"answer", "--project", "p", "--number", "1", "--question", "q", "--allow", "--deny"},
		{"answer", "--project", "p", "--number", "1", "--question", "q", "--picks", "[1]"},
		{"answer", "--project", "p", "--number", "1", "--question", "q"},
		{"status", "--project", "p", "--number", "1", "--timeout", "0s"},
	} {
		err := runSessionCommand(append(args, "--json"), strings.NewReader(strings.Repeat("x", (64<<10)+1)), io.Discard, func(context.Context, string, map[string]any, any) error {
			t.Fatal("invalid input reached daemon")
			return nil
		})
		if ExitCode(err) != 2 || !json.Valid([]byte(err.Error())) {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestSessionCommandErrorsAreStructuredAndRedacted(t *testing.T) {
	for _, test := range []struct {
		err  error
		exit int
	}{
		{&control.Fault{Code: "login_required", Message: "secret-token"}, 3},
		{&control.Fault{Code: "not_found", Message: "secret-token"}, 4},
		{&control.Fault{Code: "not_ready", Message: "secret-token", Retryable: true}, 5},
		{&control.Fault{Code: "conflict", Message: "secret-token"}, 6},
		{context.DeadlineExceeded, 5},
		{errors.New("secret-token"), 1},
	} {
		calls := 0
		err := runSessionCommand([]string{"steer", "--project", "p", "--number", "1", "--body", "text", "--json"}, strings.NewReader(""), io.Discard, func(context.Context, string, map[string]any, any) error { calls++; return test.err })
		if ExitCode(err) != test.exit || !json.Valid([]byte(err.Error())) || strings.Contains(err.Error(), "secret-token") || calls != 1 {
			t.Fatalf("bad error: %v (%d calls)", err, calls)
		}
	}
}

func TestSessionReadTimeoutNamesTheLimit(t *testing.T) {
	const message = "Session too large to read in time; retry with a longer --timeout"
	hang := func(ctx context.Context, _ string, _ map[string]any, _ any) error {
		<-ctx.Done()
		return ctx.Err()
	}
	for _, action := range []string{"status", "output"} {
		started := time.Now()
		err := runSessionCommand([]string{action, "--project", "p", "--number", "1", "--timeout", "200ms", "--json"}, strings.NewReader(""), io.Discard, hang)
		if ExitCode(err) != 5 || !json.Valid([]byte(err.Error())) || !strings.Contains(err.Error(), `"code":"timeout"`) || !strings.Contains(err.Error(), message) || strings.Contains(err.Error(), "temporarily unavailable") || time.Since(started) > 5*time.Second {
			t.Fatalf("%s: %v (exit %d)", action, err, ExitCode(err))
		}
	}
	// A fault from the board read keeps its secret out of the structured error.
	err := runSessionCommand([]string{"status", "--project", "p", "--number", "1", "--json"}, strings.NewReader(""), io.Discard, func(context.Context, string, map[string]any, any) error {
		return &control.Fault{Code: "timeout", Message: "secret-token"}
	})
	if ExitCode(err) != 5 || !strings.Contains(err.Error(), `"code":"timeout"`) || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("bad timeout fault error: %v", err)
	}
	// A mutation that times out keeps the generic wording.
	err = runSessionCommand([]string{"steer", "--project", "p", "--number", "1", "--body", "text", "--timeout", "100ms"}, strings.NewReader(""), io.Discard, hang)
	if ExitCode(err) != 5 || strings.Contains(err.Error(), "too large") {
		t.Fatalf("steer timeout: %v", err)
	}
}

// fen session status with a short --timeout against a board read that never
// answers: exit 5, code timeout and the limit named, not "unavailable".
func TestSessionStatusTimeoutEndToEnd(t *testing.T) {
	home := shortTempDir(t, "fen-session-")
	t.Setenv("HOME", home)
	t.Setenv("FENNEC_NO_AUTOSTART", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	ready, done := make(chan struct{}), make(chan error, 1)
	handlers := map[string]control.Handler{
		"daemon.ping": func(context.Context, json.RawMessage) (any, error) { return map[string]any{"pid": os.Getpid()}, nil },
		"board.call": func(context.Context, json.RawMessage) (any, error) {
			select {
			case <-release:
			case <-time.After(10 * time.Second):
			}
			return nil, &control.Fault{Code: "board_failed", Message: "secret-token"}
		},
	}
	go func() {
		done <- control.Serve(ctx, filepath.Join(home, ".config/fennec/ipc/control.sock"), handlers, func() { close(ready) })
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("daemon did not start")
	}
	defer func() { cancel(); <-done }()
	var output bytes.Buffer
	handled, err := fenControlCommand([]string{"session", "status", "--project", "p", "--number", "1", "--timeout", "1s", "--json"}, &output)
	if !handled || ExitCode(err) != 5 || !strings.Contains(err.Error(), `"code":"timeout"`) || !strings.Contains(err.Error(), "--timeout") || strings.Contains(err.Error(), "secret-token") || output.Len() != 0 {
		t.Fatalf("status timeout: %v %s", err, output.String())
	}
}

func TestSessionMutationDoesNotRetryDaemonFault(t *testing.T) {
	home := shortTempDir(t, "fen-session-")
	t.Setenv("HOME", home)
	t.Setenv("FENNEC_NO_AUTOSTART", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready, done := make(chan struct{}), make(chan error, 1)
	handlers := map[string]control.Handler{
		"daemon.ping": func(context.Context, json.RawMessage) (any, error) { return map[string]any{"pid": os.Getpid()}, nil },
		"board.call": func(context.Context, json.RawMessage) (any, error) {
			return nil, &control.Fault{Code: "not_ready", Message: "secret-token", Retryable: true}
		},
	}
	go func() {
		done <- control.Serve(ctx, filepath.Join(home, ".config/fennec/ipc/control.sock"), handlers, func() { close(ready) })
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatal(err)
	case <-time.After(3 * time.Second):
		t.Fatal("daemon did not start")
	}
	defer func() { cancel(); <-done }()
	var output bytes.Buffer
	handled, err := fenControlCommand([]string{"session", "steer", "--project", "p", "--number", "1", "--body", "text", "--timeout", "1s", "--json"}, &output)
	if !handled || ExitCode(err) != 5 || !strings.Contains(err.Error(), `"code":"unavailable"`) || output.Len() != 0 {
		t.Fatalf("mutation was retried or failed without structured error: %v %s", err, output.String())
	}
}

func TestSessionOperationsUseResumedExecutionSession(t *testing.T) {
	for _, action := range []string{"output", "stop"} {
		t.Run(action, func(t *testing.T) {
			calls := 0
			err := runSessionCommand([]string{action, "--project", "p", "--number", "1"}, strings.NewReader(""), io.Discard, func(_ context.Context, method string, params map[string]any, into any) error {
				calls++
				if method == "board.call" {
					return json.Unmarshal([]byte(`{"number":1,"session":"new-run-id","runs":[{"id":"new-run-id","session":"original-terminal-id"}]}`), into)
				}
				if params["session_id"] != "original-terminal-id" {
					t.Fatalf("targeted run ID instead of resumed terminal: %v", params)
				}
				return json.Unmarshal([]byte(`{}`), into)
			})
			if err != nil || calls != 2 {
				t.Fatalf("%v, calls=%d", err, calls)
			}
		})
	}
}

func TestSessionBodyFilePostsFileContents(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "body.txt")
	if err := os.WriteFile(path, []byte("From a file"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		args []string
		want string
		resp string
	}{
		{
			name: "steer",
			args: []string{"steer", "--project", "p", "--number", "1", "--body-file", path, "--json"},
			want: "/v1/projects/p/requests/1/continue",
			resp: `{"status":"working","messages":[{"uid":"follow-1","id":2,"author":"me","body":"From a file","follow_up":true}],"runs":[{"id":"run-1","state":"running","input_uids":["follow-1"]}]}`,
		},
		{
			name: "create",
			args: []string{"create", "--project", "p", "--title", "Title", "--body-file", path, "--agent", "codex", "--local", "--json"},
			want: "/v1/projects/p/requests",
			resp: `{}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			err := runSessionCommand(test.args, strings.NewReader(""), io.Discard, func(_ context.Context, method string, params map[string]any, into any) error {
				calls++
				if method != "board.call" || params["path"] != test.want {
					t.Fatalf("wrong route: %s %v", method, params)
				}
				body := params["body"].(map[string]any)
				if body["body"] != "From a file" {
					t.Fatalf("wrong body: %#v", body)
				}
				return json.Unmarshal([]byte(test.resp), into)
			})
			if err != nil || calls != 1 {
				t.Fatalf("%v, calls=%d", err, calls)
			}
		})
	}
}

func TestSessionBodyFileRejectsBeforeConnecting(t *testing.T) {
	dir := t.TempDir()
	empty := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(empty, []byte(" \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oversize := filepath.Join(dir, "oversize.txt")
	if err := os.WriteFile(oversize, []byte(strings.Repeat("x", (64<<10)+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing.txt")
	for _, args := range [][]string{
		{"steer", "--project", "p", "--number", "1", "--body", "text", "--body-file", empty},
		{"create", "--project", "p", "--title", "Title", "--body", "text", "--body-file", empty},
		{"steer", "--project", "p", "--number", "1", "--body-file", missing},
		{"create", "--project", "p", "--title", "Title", "--body-file", missing},
		{"steer", "--project", "p", "--number", "1", "--body-file", empty},
		{"create", "--project", "p", "--title", "Title", "--body-file", empty},
		{"steer", "--project", "p", "--number", "1", "--body-file", oversize},
		{"create", "--project", "p", "--title", "Title", "--body-file", oversize},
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

// FEN-743: --model goes to the board with its agent, and the board's reason
// for refusing a model reaches the person, as invalid input.
func TestSessionCreateSendsTheModelAndShowsWhyItWasRefused(t *testing.T) {
	var sent map[string]any
	call := func(_ context.Context, method string, params map[string]any, into any) error {
		if method != "board.call" {
			return nil
		}
		sent, _ = params["body"].(map[string]any)
		return &control.Fault{Code: board.ModelRefused, Message: `kimi has no model "k9"; choose one of: kimi-code/k3`}
	}
	err := runSessionCommand([]string{"create", "--project", "p", "--title", "T", "--body", "B", "--agent", "kimi", "--model", "k9", "--cloud", "--json"}, strings.NewReader(""), io.Discard, call)
	if sent["agent"] != "kimi" || sent["model"] != "k9" {
		t.Fatalf("sent %v", sent)
	}
	if ExitCode(err) != 2 || !strings.Contains(err.Error(), "choose one of: kimi-code/k3") || !strings.Contains(err.Error(), board.ModelRefused) {
		t.Fatalf("refusal: %v", err)
	}
	if got := refusedModel([]byte(`{"error":"kimi has no model \"k9\"","code":"unsupported_model"}`)); got != `kimi has no model "k9"` {
		t.Fatalf("refusedModel: %q", got)
	}
	if got := refusedModel([]byte(`{"error":"invalid"}`)); got != "" {
		t.Fatalf("other 400: %q", got)
	}
}

func TestSessionOutputAddsCleanedText(t *testing.T) {
	const rawRequest = `{"number":1,"status":"working","session":"sess"}`
	rawScreen := "▄▄▄▄▄▄▄▄▄▄\n╭────────╮\n│        │\n│ Hello  │   \n╰────────╯\n\n\n   \n──────────\n\n  World\t \n▀▀▀▀▀▀▀▀▀▀\n\n"
	rawResult, err := json.Marshal(map[string]any{
		"terminal": map[string]any{"state": "live"},
		"screen":   map[string]any{"text": rawScreen, "complete": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	err = runSessionCommand([]string{"output", "--project", "p", "--number", "1", "--json"}, strings.NewReader(""), &output, func(_ context.Context, method string, params map[string]any, into any) error {
		if method == "board.call" {
			return json.Unmarshal([]byte(rawRequest), into)
		}
		if method != "sessions.read" || params["session_id"] != "sess" {
			t.Fatalf("unexpected call: %s %v", method, params)
		}
		return json.Unmarshal(rawResult, into)
	})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Request json.RawMessage `json:"request"`
		Result  json.RawMessage `json:"result"`
		Text    *string         `json:"text"`
	}
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v (%s)", err, output.String())
	}
	if string(got.Request) != rawRequest {
		t.Fatalf("request changed:\ngot:  %s\nwant: %s", got.Request, rawRequest)
	}
	if string(got.Result) != string(rawResult) {
		t.Fatalf("result changed:\ngot:  %s\nwant: %s", got.Result, rawResult)
	}
	wantText := "│ Hello  │\n\n  World"
	if got.Text == nil {
		t.Fatalf("missing text key: %s", output.String())
	}
	if *got.Text != wantText {
		t.Fatalf("text=%q want %q", *got.Text, wantText)
	}
}

func TestSessionOutputOmitsTextWhenResultUnreadable(t *testing.T) {
	var output bytes.Buffer
	err := runSessionCommand([]string{"output", "--project", "p", "--number", "1", "--json"}, strings.NewReader(""), &output, func(_ context.Context, method string, params map[string]any, into any) error {
		if method == "board.call" {
			return json.Unmarshal([]byte(`{"number":1,"status":"working","session":"sess"}`), into)
		}
		if method != "sessions.read" || params["session_id"] != "sess" {
			t.Fatalf("unexpected call: %s %v", method, params)
		}
		return json.Unmarshal([]byte(`{"terminal":{"state":"live"},"screen":"unreadable"}`), into)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(output.Bytes()) {
		t.Fatalf("invalid JSON: %s", output.String())
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got["request"]; !ok {
		t.Fatalf("missing request: %s", output.String())
	}
	if _, ok := got["result"]; !ok {
		t.Fatalf("missing result: %s", output.String())
	}
	if _, hasText := got["text"]; hasText {
		t.Fatalf("unexpected text key: %s", output.String())
	}
}

func TestSessionCommandTimeoutExit5(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	client := serveBoardForTest(t, map[string]control.Handler{
		"board.call": func(context.Context, json.RawMessage) (any, error) { <-release; return nil, nil },
	})
	err := runSessionCommand([]string{"steer", "--project", "p", "--number", "1", "--body", "text", "--timeout", "50ms", "--json"}, strings.NewReader(""), io.Discard, func(ctx context.Context, method string, params map[string]any, into any) error {
		return callSessionControl(ctx, client, method, params, into)
	})
	if ExitCode(err) != 5 || !strings.Contains(err.Error(), `"code":"timeout"`) {
		t.Fatalf("steer timeout: %v (exit %d)", err, ExitCode(err))
	}
}

func TestSessionOutputEndedReturnsSessionEnded(t *testing.T) {
	const rawRequest = `{"number":1,"status":"done","session":"sess","messages":[{"id":1,"author":"codex","body":"done"}]}`
	var output bytes.Buffer
	err := runSessionCommand([]string{"output", "--project", "p", "--number", "1", "--json"}, strings.NewReader(""), &output, func(_ context.Context, method string, _ map[string]any, into any) error {
		if method == "board.call" {
			return json.Unmarshal([]byte(rawRequest), into)
		}
		return &control.Fault{Code: "operation_failed", Message: "control operation failed"}
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var got struct {
		Request json.RawMessage `json:"request"`
		Result  json.RawMessage `json:"result"`
		Ended   bool            `json:"ended"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v (%s)", err, output.String())
	}
	if string(got.Request) != rawRequest || string(got.Result) != "null" || !got.Ended || got.Message != "session ended" {
		t.Fatalf("unexpected output: %s", output.String())
	}
}

func TestSessionOutputActiveReadFailureReturnsOperationFailed(t *testing.T) {
	var output bytes.Buffer
	err := runSessionCommand([]string{"output", "--project", "p", "--number", "1", "--json"}, strings.NewReader(""), &output, func(_ context.Context, method string, _ map[string]any, into any) error {
		if method == "board.call" {
			return json.Unmarshal([]byte(`{"number":1,"status":"working","session":"sess"}`), into)
		}
		return &control.Fault{Code: "operation_failed", Message: "control operation failed"}
	})
	if ExitCode(err) != 1 || !strings.Contains(err.Error(), `"code":"operation_failed"`) || output.Len() != 0 {
		t.Fatalf("active read failure: %v (exit %d) stdout=%q", err, ExitCode(err), output.String())
	}
}

func withSessionAttachLockPath(t *testing.T, path string) {
	t.Helper()
	prev := sessionAttachLockPath
	sessionAttachLockPath = func() (string, error) { return path, nil }
	t.Cleanup(func() { sessionAttachLockPath = prev })
}

func TestSessionAttachLockSerializesHolders(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "session-attach.lock")
	firstHeld, releaseFirst := make(chan struct{}), make(chan struct{})
	firstDone, secondDone := make(chan error, 1), make(chan error, 1)
	var active atomic.Int32
	hold := func(done chan<- error, wait <-chan struct{}) {
		release, err := acquireSessionAttachLock(lockPath, 2*time.Second)
		if err != nil {
			done <- err
			return
		}
		if active.Add(1) != 1 {
			err = errors.New("lock overlap")
		} else if wait != nil {
			close(firstHeld)
			<-wait
		}
		active.Add(-1)
		release()
		done <- err
	}
	go hold(firstDone, releaseFirst)
	select {
	case <-firstHeld:
	case err := <-firstDone:
		t.Fatal(err)
	}
	go hold(secondDone, nil)
	select {
	case err := <-secondDone:
		t.Fatalf("second holder acquired lock early: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseFirst)
	if err1, err2 := <-firstDone, <-secondDone; err1 != nil || err2 != nil {
		t.Fatalf("first=%v second=%v", err1, err2)
	}
}

func TestSessionAttachLockTimeout(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "session-attach.lock")
	release, err := acquireSessionAttachLock(lockPath, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	const wait = 200 * time.Millisecond
	started := time.Now()
	second, err := acquireSessionAttachLock(lockPath, wait)
	elapsed := time.Since(started)
	if second != nil {
		second()
	}
	var cmdErr *sessionCommandError
	if !errors.As(err, &cmdErr) || cmdErr.code != "timeout" || ExitCode(err) != 5 || cmdErr.message != "Operation timed out; inspect status before retrying" || elapsed < wait || elapsed > wait+time.Second {
		t.Fatalf("got err=%v exit=%d elapsed=%s", err, ExitCode(err), elapsed)
	}
}

func TestSessionCreateAttachWaitsWithoutConsumingTimeout(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "session-attach.lock")
	withSessionAttachLockPath(t, lockPath)
	attach := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(attach, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}
	release, err := acquireSessionAttachLock(lockPath, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var released atomic.Bool
	var calls atomic.Int32
	done := make(chan error, 1)
	go func() {
		args := []string{"create", "--project", "p", "--title", "T", "--body", "B", "--attach", attach, "--timeout", "300ms", "--local", "--json"}
		done <- runSessionCommand(args, strings.NewReader(""), io.Discard, func(ctx context.Context, method string, _ map[string]any, into any) error {
			calls.Add(1)
			if !released.Load() {
				return errors.New("caller invoked while lock held")
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if method == "board.attachment.import" {
				return json.Unmarshal([]byte(`{"id":"att-1","name":"note.txt","media_type":"text/plain","size":5}`), into)
			}
			return json.Unmarshal([]byte(`{"number":1}`), into)
		})
	}()
	time.Sleep(500 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatalf("caller invoked %d times while lock was held", calls.Load())
	}
	released.Store(true)
	release()
	if err := <-done; err != nil || calls.Load() != 2 {
		t.Fatalf("err=%v calls=%d", err, calls.Load())
	}
}

func TestSessionWithoutAttachSkipsLock(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	withSessionAttachLockPath(t, filepath.Join(blocker, "missing", "session-attach.lock"))
	for _, test := range []struct {
		args []string
		resp string
	}{
		{[]string{"create", "--project", "p", "--title", "T", "--body", "B", "--local", "--json"}, `{"number":1}`},
		{[]string{"steer", "--project", "p", "--number", "1", "--body", "B", "--json"}, `{"status":"working","messages":[{"uid":"follow-1","id":2,"author":"me","body":"B","follow_up":true}],"runs":[{"id":"run-1","state":"running","input_uids":["follow-1"]}]}`},
	} {
		err := runSessionCommand(test.args, strings.NewReader(""), io.Discard, func(_ context.Context, _ string, _ map[string]any, into any) error {
			return json.Unmarshal([]byte(test.resp), into)
		})
		if err != nil {
			t.Fatalf("%s without --attach failed: %v", test.args[0], err)
		}
	}
}

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fen-cli-test-")
	if err != nil {
		panic(err)
	}
	sessionAttachLockPath = func() (string, error) { return filepath.Join(dir, "session-attach.lock"), nil }
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"fennec/internal/agentinput"
	"fennec/internal/board"
	"fennec/internal/control"
	"fennec/internal/setup"
	"golang.org/x/term"
)

const sessionHelp = `Usage: fen session <command> --workspace <id> [--number <n>] [--json]
  create  --title <title> (--body <text|-> | --body-file <path>) [--attach <file>...] [--agent <agent> [--model <model>]] [--cloud|--local]
  steer   --number <n> (--body <text|-> | --body-file <path>) [--attach <file>...]  (waits until the agent has submitted it, else fails with "queued, not submitted: <reason>")
  download --number <n> <remote-path> [-o <local>] [--max-bytes N] [--force]  (copy one file from the workspace directory; sha256 verified end to end)
  status  --number <n>  (state, waiting question, messages and reports; for a working/running execution session also input_pending / input_pending_kind / input_pending_preview when the TUI still holds an unsubmitted paste or follow-ups queue — preview is the placeholder only, never the draft body)
  output  --number <n>  (thread plus current terminal output)
  answer  --number <n> --question <id> [--text <text|-> | --picks '[[0]]' | --allow | --deny]
  stop    --number <n>  (stop its current session; poll status for reconciliation)
  retry   --number <n>  (retry failed, unknown or needs-you threads)
  done    --number <n>  (mark a review, needs-you, failed or unknown thread done)
All commands return JSON. --project is accepted as a legacy alias for --workspace. Use --body - or --text - to read stdin; --body-file to read a file.
--attach <file> (repeatable on create/steer) stages up to 8 regular files of 8 MiB each outside the 64 KiB body cap; each is put next to the session and named in the prompt so the agent can read it. Example: fen session create --workspace starter --title "Review PR" --body - --attach pr.diff < prompt.md
download <remote-path> is relative to the workspace directory (~/.fen/workspaces/<id>, or ~/.fen/<session> for standalone sessions); an absolute path must lie inside it. '..' and symlinks leaving the workspace are refused; only regular files are sent. The file is streamed to a temp file next to -o (default: its base name in the current directory), its sha256 is computed on the session and re-verified here, and only then is it renamed into place; a mismatch or truncated stream exits 1 and leaves nothing. An existing local file is never replaced unless --force. --max-bytes caps the size (default 64 MiB, at most 512 MiB; over the cap exits 2). Result: {project, number, session, path, bytes, sha256, remote_sha256, verified, local_path}. Example: fen session download --workspace starter --number 12 out/0001.mbox -o /tmp/p.mbox --json
Optional: --author <name> (default: me), --timeout <duration> (default: 60s; steer waits up to 2m30s for the agent to confirm; download waits 10m, longer for a larger --max-bytes).
create --model runs the agent on that model (Claude Code, Codex, Kimi Code and Cursor take one);
a model the agent lacks is refused with the models it has, never swapped for another.
create --cloud / --local overrides automatic routing for that session only
and does not rewrite shared agent routing.
Exit codes: 0 success, 1 operation failed, 2 invalid input, 3 sign-in required,
4 not found, 5 temporarily unavailable/timeout, 6 state conflict.
Mutations are not retried after an uncertain transport result; inspect status first.
`

const sessionReadTimeoutMessage = "Session too large to read in time; retry with a longer --timeout"

// stringList is a repeatable string flag (for --attach).
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

type sessionCommandError struct {
	code    string
	message string
	exit    int
	json    bool
}

func (err *sessionCommandError) Error() string {
	if err.json {
		data, _ := json.Marshal(map[string]any{"error": map[string]any{"code": err.code, "message": err.message, "exit_code": err.exit}})
		return string(data)
	}
	return err.message
}

func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var commandError *sessionCommandError
	if errors.As(err, &commandError) {
		return commandError.exit
	}
	var fault *control.Fault
	if errors.As(err, &fault) && fault.Code == "unavailable" {
		return 5
	}
	return 1
}

type sessionCaller func(context.Context, string, map[string]any, any) error

func fenSessionCommand(args []string, output io.Writer) error {
	var client *control.Client
	return runSessionCommand(args, os.Stdin, output, func(ctx context.Context, method string, params map[string]any, into any) error {
		if client == nil {
			if err := ensureControl(ctx); err != nil {
				return err
			}
			socket, err := controlSocket()
			if err != nil {
				return err
			}
			client = &control.Client{Socket: socket}
		}
		return callSessionControl(ctx, *client, method, params, into)
	})
}

func callSessionControl(ctx context.Context, client control.Client, method string, params map[string]any, into any) error {
	if method == "board.call" && params["method"] == "GET" {
		return callBoardWaiting(ctx, client, method, params, into)
	}
	if method == "board.call" && params != nil {
		if deadline, ok := ctx.Deadline(); ok {
			attempt := make(map[string]any, len(params)+1)
			for key, value := range params {
				attempt[key] = value
			}
			attempt["timeout_ms"] = max(time.Until(deadline).Milliseconds(), 1)
			params = attempt
		}
	}
	return client.Call(ctx, method, params, into)
}

// attachTimeoutFor scales the default timeout when --attach is used without an
// explicit --timeout: attachments upload in 128 KiB chunks over the resident
// channel, so a large attachment outlasts the plain 60s default. It keeps base
// unchanged when totalBytes <= 0, adds 1s per 64 KiB, and caps at BoardMaxTimeout.
func attachTimeoutFor(base time.Duration, totalBytes int64) time.Duration {
	if totalBytes <= 0 {
		return base
	}
	const bytesPerSecond = 64 << 10
	capTimeout := max(base, control.BoardMaxTimeout)
	if totalBytes/bytesPerSecond >= int64(capTimeout/time.Second) {
		return capTimeout
	}
	extra := time.Duration((totalBytes+bytesPerSecond-1)/bytesPerSecond) * time.Second
	return min(base+extra, capTimeout)
}

var sessionAttachLockPath = func() (string, error) {
	socket, err := controlSocket()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(socket), "session-attach.lock"), nil
}

func acquireSessionAttachLock(path string, wait time.Duration) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			var once sync.Once
			return func() { once.Do(func() { syscall.Flock(int(file.Fd()), syscall.LOCK_UN); file.Close() }) }, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN && err != syscall.EINTR {
			file.Close()
			return nil, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			file.Close()
			return nil, &sessionCommandError{code: "timeout", message: "Operation timed out; inspect status before retrying", exit: 5}
		}
		if err != syscall.EINTR {
			time.Sleep(min(25*time.Millisecond, remaining))
		}
	}
}

var sessionProjectID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]*$`)

func runSessionCommand(args []string, input io.Reader, output io.Writer, call sessionCaller) error {
	return runSessionCommandWithProgress(args, input, output, os.Stderr, isTerminalWriter(os.Stderr), call)
}

func runSessionCommandWithProgress(args []string, input io.Reader, output, progress io.Writer, progressTTY bool, call sessionCaller) (resultErr error) {
	jsonErrors := false
	for _, arg := range args {
		if arg == "--json" {
			jsonErrors = true
		}
	}
	readAction := len(args) > 0 && (args[0] == "status" || args[0] == "output")
	defer func() {
		if resultErr == nil {
			return
		}
		var commandError *sessionCommandError
		if errors.As(resultErr, &commandError) {
			commandError.json = jsonErrors
			return
		}
		failure := &sessionCommandError{code: "operation_failed", message: "Session operation failed; inspect status before retrying", exit: 1, json: jsonErrors}
		var fault *control.Fault
		if errors.As(resultErr, &fault) {
			switch fault.Code {
			case "login_required", "unauthorized":
				failure.code, failure.message, failure.exit = "login_required", "Run fen login to sign in", 3
			case "not_found":
				failure.code, failure.message, failure.exit = "not_found", "Project, thread or session not found", 4
			case "invalid_params":
				failure.code, failure.message, failure.exit = "invalid_input", "Check the supplied values", 2
			case board.ModelRefused:
				failure.code, failure.message, failure.exit = board.ModelRefused, fault.Message, 2
			case "billing_restricted":
				failure.code, failure.message, failure.exit = "billing_restricted", fault.Message, 1
			case "conflict", "board_changed":
				failure.code, failure.message, failure.exit = "conflict", "State changed or action is unavailable; read status again", 6
			case boardReadTimeoutCode:
				failure.code, failure.message, failure.exit = "timeout", "Operation timed out; inspect status before retrying", 5
			default:
				if fault.Retryable {
					failure.code, failure.message, failure.exit = "unavailable", "Service temporarily unavailable; inspect status before retrying", 5
				}
			}
		}
		if errors.Is(resultErr, context.DeadlineExceeded) || errors.Is(resultErr, context.Canceled) {
			failure.code, failure.message, failure.exit = "timeout", "Operation timed out; inspect status before retrying", 5
		}
		// A read of a large thread that ran out of --timeout: name the limit.
		if readAction && failure.code == "timeout" && !errors.Is(resultErr, context.Canceled) {
			failure.message = sessionReadTimeoutMessage
		}
		resultErr = failure
	}()
	invalid := func(message string) error {
		return &sessionCommandError{code: "invalid_input", message: message, exit: 2}
	}
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" {
		_, err := io.WriteString(output, sessionHelp)
		return err
	}
	action := args[0]
	allowed := map[string]bool{"workspace": true, "project": true, "json": true, "timeout": true}
	switch action {
	case "create":
		for _, name := range []string{"title", "body", "body-file", "attach", "agent", "model", "author", "cloud", "local"} {
			allowed[name] = true
		}
	case "steer":
		allowed["number"], allowed["body"], allowed["body-file"], allowed["attach"], allowed["author"] = true, true, true, true, true
	case "answer":
		for _, name := range []string{"number", "question", "text", "picks", "allow", "deny", "author"} {
			allowed[name] = true
		}
	case "download":
		for _, name := range []string{"number", "o", "output", "max-bytes", "force"} {
			allowed[name] = true
		}
	case "status", "output", "stop", "retry", "done":
		allowed["number"] = true
	default:
		return invalid("Unknown session command; run fen session --help")
	}
	flags := flag.NewFlagSet("session "+action, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	workspaceFlag := flags.String("workspace", "", "")
	project := flags.String("project", "", "")
	number := flags.Int("number", 0, "")
	title := flags.String("title", "", "")
	body := flags.String("body", "", "")
	bodyFile := flags.String("body-file", "", "")
	var attachFiles stringList
	flags.Var(&attachFiles, "attach", "")
	agent := flags.String("agent", "", "")
	model := flags.String("model", "", "")
	author := flags.String("author", "me", "")
	question := flags.String("question", "", "")
	text := flags.String("text", "", "")
	picks := flags.String("picks", "", "")
	allow := flags.Bool("allow", false, "")
	deny := flags.Bool("deny", false, "")
	cloud := flags.Bool("cloud", false, "")
	downloadShort := flags.String("o", "", "")
	downloadLong := flags.String("output", "", "")
	maxBytes := flags.Int64("max-bytes", 0, "")
	force := flags.Bool("force", false, "")
	local := flags.Bool("local", false, "")
	flags.BoolVar(&jsonErrors, "json", jsonErrors, "")
	timeout := flags.Duration("timeout", time.Minute, "")
	// Flags may follow the path (fen session download ... <path> -o out); the
	// flag package stops at the first positional argument, so parse in rounds.
	rest := args[1:]
	var positional []string
	if action == "download" {
		for i, arg := range rest {
			if arg == "--" {
				positional, rest = append(positional, rest[i+1:]...), rest[:i]
				break
			}
		}
	}
	parseErr := flags.Parse(rest)
	for action == "download" && parseErr == nil && flags.NArg() > 0 {
		positional = append(positional, flags.Arg(0))
		rest = flags.Args()[1:]
		parseErr = flags.Parse(rest)
	}
	if err := parseErr; err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = io.WriteString(output, sessionHelp)
			return err
		}
		return invalid("Invalid flags; run fen session --help")
	}
	if action == "create" && *cloud && *local {
		return invalid("Choose either --cloud or --local")
	}
	badFlag := false
	flags.Visit(func(value *flag.Flag) {
		if !allowed[value.Name] {
			badFlag = true
		}
	})
	if badFlag || flags.NArg() != 0 || action != "download" && len(positional) != 0 {
		return invalid("Unexpected argument for this session command; run fen session --help")
	}
	if *workspaceFlag != "" && *project == "" {
		*project = *workspaceFlag
	}
	if !sessionProjectID.MatchString(*project) || *timeout <= 0 {
		return invalid("Supply --workspace <id> and a positive --timeout")
	}
	if action != "create" && *number <= 0 {
		return invalid("Supply --number with a positive thread number")
	}
	readText := func(value string) (string, error) {
		if value == "-" {
			data, err := io.ReadAll(io.LimitReader(input, (64<<10)+1))
			if err != nil {
				return "", invalid("Could not read stdin")
			}
			value = string(data)
		}
		if len(value) > 64<<10 || strings.TrimSpace(value) == "" {
			return "", invalid("Text must be nonempty and at most 64 KiB")
		}
		return value, nil
	}
	readBody := func() (string, error) {
		if *body != "" && *bodyFile != "" {
			return "", invalid("Use either --body or --body-file")
		}
		if *bodyFile != "" {
			file, err := os.Open(*bodyFile)
			if err != nil {
				return "", invalid("Could not read --body-file")
			}
			defer file.Close()
			data, err := io.ReadAll(io.LimitReader(file, (64<<10)+1))
			if err != nil {
				return "", invalid("Could not read --body-file")
			}
			return readText(string(data))
		}
		return readText(*body)
	}
	explicitTimeout := false
	flags.Visit(func(value *flag.Flag) { explicitTimeout = explicitTimeout || value.Name == "timeout" })
	if action == "steer" && !explicitTimeout {
		*timeout = steerConfirmTimeout
	}
	if action == "download" {
		if len(positional) != 1 {
			return invalid("Supply exactly one remote path inside the session workspace")
		}
		request := sessionDownloadRequest{project: *project, number: *number, path: positional[0], output: *downloadShort, force: *force}
		if *downloadShort != "" && *downloadLong != "" {
			return invalid("Use either -o or --output")
		}
		if *downloadLong != "" {
			request.output = *downloadLong
		}
		flags.Visit(func(value *flag.Flag) {
			if value.Name == "max-bytes" {
				request.maxBytes = *maxBytes
				if request.maxBytes == 0 {
					request.maxBytes = -1 // explicit zero is invalid, not "default"
				}
			}
		})
		if !explicitTimeout {
			*timeout = downloadTimeoutFor(request.maxBytes)
		}
		ctx, cancel := context.WithTimeout(context.Background(), *timeout)
		defer cancel()
		return runSessionDownload(ctx, call, request, output)
	}
	path := "/v1/projects/" + *project + "/requests"
	if action != "create" {
		path += fmt.Sprintf("/%d", *number)
	}
	verb := "POST"
	var payload any
	var prepared []preparedAttach
	var attachBytes int64
	if action == "create" || action == "steer" {
		var err error
		prepared, err = prepareAttachFiles(attachFiles, invalid)
		if err != nil {
			return err
		}
		for _, file := range prepared {
			attachBytes += file.size
		}
		if !explicitTimeout && len(prepared) > 0 {
			*timeout = attachTimeoutFor(*timeout, attachBytes)
		}
		if len(prepared) > 0 {
			lockPath, err := sessionAttachLockPath()
			if err != nil {
				return err
			}
			release, err := acquireSessionAttachLock(lockPath, control.BoardMaxTimeout)
			if err != nil {
				return err
			}
			defer release()
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	switch action {
	case "create", "steer":
		value, err := readBody()
		if err != nil {
			return err
		}
		if action == "create" {
			if strings.TrimSpace(*title) == "" {
				return invalid("Supply --title")
			}
			if *agent != "" && !board.Agents[*agent] {
				return invalid("Unknown agent; run fen agents for available agents")
			}
			if *model != "" && *agent == "" {
				return invalid("--model needs --agent: name the agent that runs it")
			}
			if *model != "" && !(board.Choice{Agent: *agent, Model: *model}).Valid() {
				return invalid("Invalid --model name")
			}
			create := map[string]any{"author": *author, "title": *title, "body": value, "agent": *agent}
			if *model != "" {
				create["model"] = *model
			}
			location := ""
			switch {
			case *cloud:
				location = "cloud"
			case *local:
				location = "local"
			default:
				if resolved, err := resolveSessionCreateLocation(ctx, call, *agent); err != nil {
					return &sessionCommandError{code: "operation_failed", message: err.Error(), exit: 1}
				} else if resolved != "" {
					location = resolved
				}
			}
			if *model != "" && len(prepared) > 0 && location == "cloud" {
				if err := precheckCloudModel(ctx, call, *agent, *model); err != nil {
					return err
				}
			}
			attachments, err := importAttachFiles(ctx, call, prepared, invalid)
			if err != nil {
				return err
			}
			if location != "" {
				create["run_location"] = location
			}
			if len(attachments) > 0 {
				create["attachments"] = attachments
			}
			payload = create
		} else {
			attachments, err := importAttachFiles(ctx, call, prepared, invalid)
			if err != nil {
				return err
			}
			path += "/continue"
			steer := map[string]any{"author": *author, "body": value}
			if len(attachments) > 0 {
				steer["attachments"] = attachments
			}
			payload = steer
		}
	case "answer":
		if *question == "" {
			return invalid("Supply --question with the current question ID from status")
		}
		if *allow && *deny {
			return invalid("Choose either --allow or --deny")
		}
		answer := board.Answer{Author: *author, Question: *question}
		if *text != "" {
			value, err := readText(*text)
			if err != nil {
				return err
			}
			answer.Text = value
		}
		if *picks != "" && (json.Unmarshal([]byte(*picks), &answer.Picks) != nil || len(answer.Picks) == 0) {
			return invalid("--picks must be a nonempty JSON array of option-index arrays")
		}
		if *allow || *deny {
			value := *allow
			answer.Allow = &value
		}
		if answer.Allow != nil && (len(answer.Picks) != 0 || (*allow && answer.Text != "")) {
			return invalid("Permission approval cannot include picks or answer text")
		}
		if answer.Allow == nil && answer.Text == "" && len(answer.Picks) == 0 {
			return invalid("Supply --text, --picks, --allow or --deny")
		}
		path += "/answer"
		payload = answer
	case "retry":
		path += "/retry"
	case "done":
		verb, payload = "PATCH", map[string]string{"status": board.Resolved}
	default:
		verb = "GET"
	}
	var raw json.RawMessage
	callErr := func() error {
		if len(prepared) > 0 {
			if stop := startAttachUploadProgress(progress, progressTTY, len(prepared), attachBytes); stop != nil {
				defer stop()
			}
		}
		return call(ctx, "board.call", map[string]any{"method": verb, "path": path, "body": payload}, &raw)
	}()
	if callErr != nil {
		return callErr
	}
	if action == "steer" {
		return confirmSteer(ctx, call, path, raw, output)
	}
	if action == "status" {
		return encodeSessionStatus(ctx, call, raw, output)
	}
	if action == "stop" || action == "output" {
		var request board.Request
		if err := json.Unmarshal(raw, &request); err != nil {
			return err
		}
		sessionID := request.ExecutionSession()
		if sessionID == "" {
			if action == "stop" {
				return &sessionCommandError{code: "conflict", message: "Thread has no current session", exit: 6}
			}
			return json.NewEncoder(output).Encode(map[string]any{"request": raw, "result": nil})
		}
		method := "sessions.read"
		if action == "stop" {
			method = "sessions.stop"
		}
		var result json.RawMessage
		if err := call(ctx, method, map[string]any{"session_id": sessionID}, &result); err != nil {
			if action == "output" && !sessionStatusLooksActive(request) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
				return json.NewEncoder(output).Encode(map[string]any{
					"request": raw,
					"result":  nil,
					"ended":   true,
					"message": "session ended",
				})
			}
			return err
		}
		response := map[string]any{"request": raw, "result": result}
		if action == "output" {
			if screenText, ok := sessionScreenText(result); ok {
				response["text"] = cleanSessionScreenText(screenText)
			}
		}
		return json.NewEncoder(output).Encode(response)
	}
	return json.NewEncoder(output).Encode(raw)
}

// encodeSessionStatus prints the board request JSON and, for a working/running
// execution session, whether the agent TUI still holds unsubmitted input.
// An unreadable screen omits input_pending (unknown); a clean screen sets it
// false. Preview is only the placeholder/label, never the draft body.
func encodeSessionStatus(ctx context.Context, call sessionCaller, raw json.RawMessage, output io.Writer) error {
	var request board.Request
	if err := json.Unmarshal(raw, &request); err != nil {
		return err
	}
	var status map[string]any
	if err := json.Unmarshal(raw, &status); err != nil || status == nil {
		return json.NewEncoder(output).Encode(raw)
	}
	if pending, ok := sessionInputPending(ctx, call, request); ok {
		status["input_pending"] = pending.Pending
		if pending.Pending {
			status["input_pending_kind"] = pending.Kind
			status["input_pending_preview"] = pending.Preview
		}
	}
	return json.NewEncoder(output).Encode(status)
}

// sessionInputPending reads the execution session screen when the thread is
// working/running. ok is false when the screen could not be read (caller must
// omit input_pending, never invent false).
func sessionInputPending(ctx context.Context, call sessionCaller, request board.Request) (agentinput.State, bool) {
	sessionID := request.ExecutionSession()
	if sessionID == "" || !sessionStatusLooksActive(request) {
		return agentinput.State{}, false
	}
	var result json.RawMessage
	if err := call(ctx, "sessions.read", map[string]any{"session_id": sessionID}, &result); err != nil {
		return agentinput.State{}, false
	}
	text, ok := sessionScreenText(result)
	if !ok {
		return agentinput.State{}, false
	}
	return agentinput.Detect(text), true
}

func sessionStatusLooksActive(request board.Request) bool {
	if request.Status == board.Working {
		return true
	}
	if len(request.Runs) == 0 {
		return false
	}
	state := request.Runs[len(request.Runs)-1].State
	return state == "running" || state == "starting"
}

// sessionScreenText pulls the plain screen text from a sessions.read result.
// ok is false when the payload has no usable screen object.
func sessionScreenText(result json.RawMessage) (string, bool) {
	var keys map[string]json.RawMessage
	if json.Unmarshal(result, &keys) != nil {
		return "", false
	}
	if raw, ok := keys["screen"]; ok {
		var screen struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &screen) != nil {
			return "", false
		}
		return screen.Text, true
	}
	// Test fakes and some callers return the screen object at the top level.
	if _, ok := keys["text"]; ok {
		var screen struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(result, &screen) != nil {
			return "", false
		}
		return screen.Text, true
	}
	return "", false
}

// cleanSessionScreenText cleans terminal screen text for reading by dropping
// lines made only of box/border/block drawing characters, stripping trailing
// whitespace, and collapsing runs of blank lines to one.
func cleanSessionScreenText(text string) string {
	lines := strings.Split(text, "\n")
	cleaned := make([]string, 0, len(lines))
	prevBlank := false
	for _, raw := range lines {
		line := strings.TrimRightFunc(raw, unicode.IsSpace)
		if line == "" {
			if len(cleaned) == 0 || prevBlank {
				continue
			}
			prevBlank = true
			cleaned = append(cleaned, "")
			continue
		}
		borderOnly := true
		for _, r := range line {
			if !unicode.IsSpace(r) && (r < 0x2500 || r > 0x259f) {
				borderOnly = false
				break
			}
		}
		if borderOnly {
			continue
		}
		prevBlank = false
		cleaned = append(cleaned, line)
	}
	for len(cleaned) > 0 && cleaned[len(cleaned)-1] == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}
	return strings.Join(cleaned, "\n")
}

type preparedAttach struct {
	path string
	name string
	size int64
}

// prepareAttachFiles validates --attach values locally before any daemon call.
func prepareAttachFiles(values []string, invalid func(string) error) ([]preparedAttach, error) {
	if len(values) == 0 {
		return nil, nil
	}
	if len(values) > board.MaxAttachments {
		return nil, invalid(fmt.Sprintf("Attach at most %d files", board.MaxAttachments))
	}
	out := make([]preparedAttach, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		if value == "" || !utf8.ValidString(value) || strings.IndexFunc(value, func(r rune) bool {
			return r < 0x20 || r == 0x7f
		}) >= 0 {
			return nil, invalid("Supply a nonempty --attach path without control characters")
		}
		name := filepath.Base(strings.ReplaceAll(value, `\`, "/"))
		if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\`) ||
			strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return nil, invalid("Attachment name must be a plain file name, not . or ..")
		}
		info, err := os.Stat(value)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, invalid("Attachment file not found")
			}
			return nil, invalid("Could not read --attach file")
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return nil, invalid("--attach must be a regular file")
		}
		if info.Size() == 0 {
			return nil, invalid("Attachment file is empty")
		}
		if info.Size() > board.MaxFileBytes {
			return nil, invalid("Attachment file must be at most 8 MiB")
		}
		abs, err := filepath.Abs(value)
		if err != nil {
			return nil, invalid("Could not resolve --attach path")
		}
		if seen[abs] {
			return nil, invalid("Duplicate --attach path")
		}
		seen[abs] = true
		out = append(out, preparedAttach{path: abs, name: name, size: info.Size()})
	}
	return out, nil
}

func importAttachFiles(ctx context.Context, call sessionCaller, files []preparedAttach, invalid func(string) error) ([]board.Attachment, error) {
	if len(files) == 0 {
		return nil, nil
	}
	out := make([]board.Attachment, 0, len(files))
	for _, file := range files {
		var attachment board.Attachment
		err := call(ctx, "board.attachment.import", map[string]any{
			"path": file.path,
			"kind": "file",
			"name": file.name,
		}, &attachment)
		if err != nil {
			var fault *control.Fault
			if errors.As(err, &fault) {
				switch fault.Code {
				case "too_large":
					return nil, invalid("Attachment file must be at most 8 MiB")
				case "empty_file":
					return nil, invalid("Attachment file is empty")
				case "not_found":
					return nil, invalid("Attachment file not found")
				case "permission_denied":
					return nil, invalid("No permission to read this attachment")
				case "invalid_params":
					return nil, invalid("Could not attach file")
				}
			}
			return nil, err
		}
		out = append(out, attachment)
	}
	return out, nil
}

func isTerminalWriter(w io.Writer) bool {
	file, ok := w.(*os.File)
	return ok && file != nil && term.IsTerminal(int(file.Fd()))
}

func startAttachUploadProgress(w io.Writer, isTTY bool, count int, totalBytes int64) func() {
	if !isTTY || w == nil || count <= 0 || totalBytes < 0 {
		return nil
	}
	started := time.Now()
	sizeText := adminBytes(uint64(totalBytes))
	writeLine := func() {
		secs := int(time.Since(started) / time.Second)
		fmt.Fprintf(w, "\r\033[2KUploading %d attachment(s), %s total... %ds", count, sizeText, secs)
	}
	writeLine()
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				writeLine()
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			wg.Wait()
			fmt.Fprint(w, "\r\033[2K")
		})
	}
}

func precheckCloudModel(ctx context.Context, call sessionCaller, agent, model string) error {
	if agent != "claude" && agent != "codex" && agent != "cursor" {
		return nil
	}
	var state setup.NativeModelState
	if err := call(ctx, "model.get", map[string]any{"agent": agent}, &state); err != nil {
		return nil
	}
	seenCurrent := false
	ids := make([]string, 0, len(state.Models))
	for _, m := range state.Models {
		if m.ID == "" {
			continue
		}
		if m.ID == model {
			return nil
		}
		seenCurrent = seenCurrent || m.ID == state.Model
		ids = append(ids, m.ID)
	}
	if agent == "codex" && state.Model != "" && !seenCurrent {
		if state.Model == model {
			return nil
		}
		ids = append(ids, state.Model)
	}
	if agent == "claude" && strings.HasPrefix(model, "claude-") && setup.NativeModelFamily(agent, model) {
		return nil
	}
	if len(ids) == 0 {
		return nil
	}
	return &control.Fault{Code: board.ModelRefused, Message: fmt.Sprintf("%s has no model %q; choose one of: %s", agent, model, strings.Join(ids, ", "))}
}

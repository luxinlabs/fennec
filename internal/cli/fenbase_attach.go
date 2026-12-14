package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agentservice"
	"fennec/internal/fenbaselink"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// Only an explicit context flag selects the experimental attach implementation.
// Environment variables, saved contexts and malformed files never select it.
func fenbaseAttachWanted(_ string, arguments []string) bool {
	for _, argument := range arguments {
		if argument == "--" {
			break
		}
		switch strings.SplitN(argument, "=", 2)[0] {
		case "--context", "-context":
			return true
		}
	}
	return false
}

func fenbaseAttach(arguments []string, input io.Reader, output io.Writer) error {
	flags := flag.NewFlagSet("fen fenbase attach", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	after := flags.Uint64("after", 0, "last applied durable event sequence")
	jsonOutput := flags.Bool("json", false, "emit durable events as JSON")
	insecure := flags.Bool("insecure-loopback", false, "allow a loopback FENBASE_URI without TLS")
	contextName := flags.String("context", "", "Fenbase context for this command")
	positional, err := parseInterspersed(flags, arguments)
	if err != nil || len(positional) != 1 {
		return errors.New("usage: fen fenbase attach [--context NAME] [--after sequence] [--json] <session-id>")
	}
	// Sessions carry Fennec's two-word IDs; older ones are UUIDs.
	session, err := canonicalFenbaseSessionID(positional[0])
	if err != nil {
		return errors.New("invalid Fenbase session ID")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	settings, err := fenbaselink.Resolve(home, *contextName, *insecure)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	native := !*jsonOutput && *after == 0
	// FEN-1395: a session the daemon just launched already has its native
	// attachment open on the daemon's connection; use it before anything
	// that costs a round trip or a new connection.
	if native {
		// FEN-1395: a session on the server is viewed through Fennec's
		// terminal stream on the daemon's connection, like a session on a
		// Fennec cloud computer.
		if plan, handled, err := fenbaseStreamPlan(ctx, fenbasePlanRequest{Context: settings.Context, Session: session}); handled {
			if err != nil {
				return err
			}
			return runFenbaseStream(home, settings.Context, plan, func() {})
		}
		if handled, err := fenbaseDaemonAttach(ctx, home, settings.Context, session, true, input, output); handled {
			return err
		}
	}
	// Local Fenbase sessions use the same persistent terminal core as Fennec.
	// Resolve by both context and session label before falling back to the server.
	localCtx, localCancel := context.WithCancel(context.Background())
	defer localCancel()
	local := &fenbaseControl{home: home, ctx: localCtx}
	terminals, localErr := local.localFenbaseTerminals(localCtx, fenbaseRuntimePrefix+settings.Context)
	if localErr != nil {
		return localErr
	}
	for _, terminal := range terminals {
		// A terminal that ended leaves the session's record on the server.
		if terminal.ID != normalizeFenbaseSessionID(session) || terminal.State != "live" {
			continue
		}
		if *jsonOutput || *after != 0 {
			return errors.New("durable event export is not available for local terminal sessions")
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(localCtx, filepath.Join(filepath.Dir(exe), "hc"), "attach", terminal.Address)
		cmd.Env = append(os.Environ(), "HC_SESSION=fennec")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = input, output, os.Stderr
		return cmd.Run()
	}
	// A session on the server: the daemon opens its native attachment on the
	// connection it already has, which spares this command its own tunnel.
	if native {
		if handled, err := fenbaseDaemonAttach(ctx, home, settings.Context, session, false, input, output); handled {
			return err
		}
	}
	link, err := fenbaselink.New(settings)
	if err != nil {
		return err
	}
	link.Start(ctx)
	defer link.Close()
	if !*jsonOutput && *after != 0 {
		return errors.New("event cursors require --json; native TUI attach restores the session itself")
	}
	if !*jsonOutput {
		return fenbaseNativeAttach(ctx, link, home, settings.Context, session, input, output)
	}
	diagnostics := output
	if *jsonOutput {
		diagnostics = os.Stderr
	}
	go func() {
		defer cancel()
		scanner := bufio.NewScanner(input)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.TrimSpace(line) == "" {
				continue
			}
			if line == "/quit" {
				return
			}
			method, params, err := fenbaseInput(line)
			if err != nil {
				fmt.Fprintln(diagnostics, err)
				continue
			}
			callCtx, stop := context.WithTimeout(ctx, 20*time.Second)
			var response json.RawMessage
			err = link.Call(callCtx, method, session, params, &response)
			if err == nil && method == "session.start" {
				err = link.WaitReady(callCtx, session)
			}
			if err != nil && method == "session.send" && isFenbaseNotRunning(err) {
				err = link.Call(callCtx, "session.start", session, nil, nil)
				if err == nil {
					err = link.WaitReady(callCtx, session)
				}
				if err == nil {
					retryParams := map[string]string{"text": params["text"], "operation_id": uuid.NewString()}
					err = link.Call(callCtx, method, session, retryParams, &response)
				}
			}
			stop()
			if err != nil {
				fmt.Fprintln(diagnostics, err)
			} else if !*jsonOutput && method != "session.send" {
				fmt.Fprintln(output, string(response))
			}
		}
	}()
	var printing sync.Mutex
	displayed := map[string]string{}
	var boundary uint64
	_, err = link.Follow(ctx, fenbaselink.Follow{
		Session: session,
		After:   *after,
		OnAttach: func(attached agentservice.AttachResult) {
			printing.Lock()
			defer printing.Unlock()
			boundary = attached.Cursor
			if *jsonOutput {
				return
			}
			fmt.Fprintf(output, "Attached at sequence %d. /approve <request> <decision>, /interrupt <turn>, /operation <id>, /quit\n", attached.Cursor)
			for _, request := range attached.Pending {
				printFenbaseApproval(output, request)
			}
		},
		OnEvent: func(event agentservice.SessionEvent) error {
			printing.Lock()
			defer printing.Unlock()
			// Pending requests up to the attach cursor were already listed.
			if !*jsonOutput && event.Sequence <= boundary && strings.HasPrefix(event.Kind, "request.") {
				return nil
			}
			return printFenbaseEventAt(output, event, *jsonOutput, displayed, event.Sequence <= boundary)
		},
		OnDetach: func(cursor uint64) {
			if !*jsonOutput {
				fmt.Fprintf(output, "Reconnecting after sequence %d…\n", cursor)
			}
		},
	})
	return err
}

func fenbaseInput(line string) (string, map[string]string, error) {
	parts := strings.Fields(line)
	if len(parts) > 0 {
		switch parts[0] {
		case "/approve":
			if len(parts) != 3 {
				return "", nil, errors.New("usage: /approve <request-id> <reject|allow_once>")
			}
			return "session.respond", map[string]string{"request_id": parts[1], "decision": parts[2]}, nil
		case "/interrupt":
			if len(parts) != 2 {
				return "", nil, errors.New("usage: /interrupt <turn-id> (from /runtime)")
			}
			return "session.interrupt", map[string]string{"turn": parts[1]}, nil
		case "/operation":
			if len(parts) != 2 {
				return "", nil, errors.New("usage: /operation <operation-id>")
			}
			return "session.operation", map[string]string{"operation_id": parts[1]}, nil
		case "/request":
			if len(parts) != 2 {
				return "", nil, errors.New("usage: /request <request-id>")
			}
			return "session.request", map[string]string{"request_id": parts[1]}, nil
		case "/runtime":
			return "session.runtime", nil, nil
		case "/start":
			return "session.start", nil, nil
		}
	}
	return "session.send", map[string]string{"text": line, "operation_id": uuid.NewString()}, nil
}

func isFenbaseNotRunning(err error) bool {
	return err != nil && strings.Contains(err.Error(), "session is not running")
}

func sanitizeFenbaseText(text string) string {
	return strings.Map(func(character rune) rune {
		if unicode.IsControl(character) && character != '\n' && character != '\t' {
			return -1
		}
		return character
	}, text)
}

func printFenbaseApproval(output io.Writer, request agentservice.PendingRequest) {
	fmt.Fprintf(output, "Approval %s (%s): %s\n", request.ID, request.Method, strings.Join(request.Choices, ", "))
}

func printFenbaseEvent(output io.Writer, event agentservice.SessionEvent, jsonOutput bool, displayed map[string]string) error {
	return printFenbaseEventAt(output, event, jsonOutput, displayed, false)
}

func printFenbaseEventAt(output io.Writer, event agentservice.SessionEvent, jsonOutput bool, displayed map[string]string, replaying bool) error {
	if jsonOutput {
		return json.NewEncoder(output).Encode(event)
	}
	switch event.Kind {
	case "turn.started", "turn.completed", "item.updated":
		var value agentservice.TurnItem
		if err := json.Unmarshal(event.Data, &value); err != nil {
			return err
		}
		if event.Kind == "turn.completed" {
			clear(displayed)
			_, err := fmt.Fprintf(output, "\nTurn %s completed\n", value.Turn)
			return err
		}
		if value.Item != nil && value.Item.Text != "" {
			if value.Item.Kind == "user" {
				if !replaying {
					return nil
				}
				key := value.Turn + "/" + value.ItemID
				if displayed[key] == value.Item.Text {
					return nil
				}
				displayed[key] = value.Item.Text
				_, err := fmt.Fprintf(output, "> %s\n", sanitizeFenbaseText(value.Item.Text))
				return err
			}
			key := value.Turn + "/" + value.ItemID
			text := value.Item.Text
			if value.Delta {
				displayed[key] += text
			} else {
				text = strings.TrimPrefix(text, displayed[key])
				displayed[key] = value.Item.Text
			}
			_, err := fmt.Fprint(output, sanitizeFenbaseText(text))
			return err
		}
	case "request.pending":
		var request agentservice.PendingRequest
		if err := json.Unmarshal(event.Data, &request); err != nil {
			return err
		}
		printFenbaseApproval(output, request)
	case "request.resolved", "request.expired":
		var request agentservice.PendingRequest
		if err := json.Unmarshal(event.Data, &request); err != nil {
			return err
		}
		_, err := fmt.Fprintf(output, "Approval %s: %s\n", request.ID, request.State)
		return err
	}
	return nil
}

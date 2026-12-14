package cli

import (
	"context"
	"fennec/internal/control"
	"fennec/internal/fenbaselink"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

// fenbaseServiceContext is the Fenbase context selected as the service for
// new sessions, or "" for Fennec (FEN-1380). It is the one choice the menu
// bar's service switch, Desktop and fen share, read from the shared context
// file each time so a switch applies to the next command without restarting
// a terminal. With the developer switch off it is always "" and only
// settings.json is read.
func fenbaseServiceContext(home string) string {
	if !fenbaseCLIEnabled(home) {
		return ""
	}
	return fenbaselink.ServiceContext(home)
}

var fenbaseAttachSession = fenbaseAttach

// runAgentFenbase starts a terminal command's session on the selected
// Fenbase context instead of the Fennec cloud computer and attaches to it.
// The daemon applies that server's per-agent location: on this Mac the agent
// runs in the directory it was typed in with its arguments; on the server a
// lone prompt becomes the first message.
func runAgentFenbase(home, name, agent, directory string, arguments []string, input io.Reader, output io.Writer) error {
	socket, err := controlSocket()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	loading := startLaunchLoading(os.Stderr, isTerminal(os.Stderr), os.Getenv("TERM") != "dumb" && os.Getenv("NO_COLOR") == "" && os.Getenv("FENNEC_DEBUG") == "")
	defer loading.Clear()
	if err := ensureControl(ctx); err != nil {
		loading.Fail()
		return err
	}
	// FEN-1395: on a server that serves Fennec's terminal stream the session
	// is started and shown with one frame, as on a Fennec cloud computer.
	if plan, handled, err := fenbaseStreamPlan(ctx, fenbasePlanRequest{Context: name, Agent: agent, Directory: directory, Arguments: arguments}); handled {
		if err != nil {
			loading.Fail()
			return fmt.Errorf("start %s on Fenbase context %s: %w", agent, name, err)
		}
		prompt := len(arguments) == 1 && !strings.HasPrefix(arguments[0], "-")
		if len(arguments) > 0 && !prompt {
			loading.Clear()
			fmt.Fprintln(os.Stderr, "This session runs on the Fenbase server with its agent defaults; the command's options were not passed.")
		}
		cancel()
		return runFenbaseStream(home, name, plan, loading.Clear)
	}
	var started struct {
		SessionID string `json:"session_id"`
		Location  string `json:"location"`
	}
	params := map[string]any{
		"backend":             "fenbase",
		"expected_runtime_id": fenbaseRuntimePrefix + name,
		"agent":               agent,
		"directory":           directory,
		"arguments":           arguments,
		// FEN-1388: names this launch, so it makes one session however
		// often the request is delivered.
		"request_id": uuid.NewString(),
	}
	if err := (control.Client{Socket: socket}).Call(ctx, "sessions.start", params, &started); err != nil {
		loading.Fail()
		return fmt.Errorf("start %s on Fenbase context %s: %w", agent, name, err)
	}
	if started.SessionID == "" {
		loading.Fail()
		return fmt.Errorf("start %s on Fenbase context %s: no session was confirmed", agent, name)
	}
	loading.Clear()
	prompt := len(arguments) == 1 && !strings.HasPrefix(arguments[0], "-")
	if started.Location != "local" && len(arguments) > 0 && !prompt {
		fmt.Fprintln(os.Stderr, "This session runs on the Fenbase server with its agent defaults; the command's options were not passed.")
	}
	return fenbaseAttachSession([]string{"--context", name, started.SessionID}, input, output)
}

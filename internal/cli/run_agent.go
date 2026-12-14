package cli

import (
	"context"
	"fennec/internal/hookplugins"
	"fennec/internal/sessionid"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"fennec/internal/launcher"
	"fennec/internal/launchprofile"
	cloudruntime "fennec/internal/runtime"
)

// run-agent keeps stdin attached to the terminal and obtains only an attach
// receipt from the private broker. The CLI never receives the user's API token.
func runAgent(arguments []string) error { return runAgentOriginal(arguments, "") }
func runAgentOriginal(arguments []string, original string) error {
	if len(arguments) == 0 || !launcher.Supported[arguments[0]] {
		return fmt.Errorf("run-agent requires a supported agent")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	directory, args, err := launcher.ResolveLaunchDirectory(arguments[0], cwd, arguments[1:])
	if err != nil {
		return err
	}
	// FEN-1380: with a Fenbase context selected as the service, the session
	// this command would open on the Fennec cloud computer opens there.
	if name := fenbaseServiceContext(home); name != "" {
		return runAgentFenbase(home, name, arguments[0], directory, args, os.Stdin, os.Stdout)
	}
	background := !isTerminal(os.Stdin) || !isTerminal(os.Stdout)
	if !background {
		// First cloud launch of this agent from a terminal: ask before
		// anything is created in the cloud (FEN-1201).
		if err := cloudConsentGate(home, arguments[0], original, arguments[1:]); err != nil {
			return err
		}
	}
	id, err := sessionid.Allocate(home)
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	args, bindings, settings, err := hookplugins.Prepare(home, id, arguments[0], args, hookplugins.CaptureAgent(arguments[0]))
	if err != nil {
		return err
	}
	if original == "" {
		original, err = resolveRunAgentOriginal(arguments[0], home, self)
	}
	if err != nil {
		return err
	}
	intent := launcher.LaunchIntent{RequestID: id, Agent: arguments[0], Directory: directory, Arguments: args, Hooks: bindings, ClaudeSettings: settings, Prepare: true, Cold: os.Getenv("FENNEC_COLD_START") == "1", Background: background, Attempt: takeLaunchAttempt()}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	socket := filepath.Join(home, ".config/fennec/ipc/launch.sock")
	loading := startLaunchLoading(os.Stderr, isTerminal(os.Stderr), os.Getenv("TERM") != "dumb" && os.Getenv("NO_COLOR") == "" && os.Getenv("FENNEC_DEBUG") == "")
	defer loading.Clear()
	if err := brokerReadiness(ctx, intent.Agent); err != nil {
		loading.Fail()
		return err
	}
	var connection *launcher.ColdConnection
	if intent.Cold {
		connection = launcher.StartColdConnection(context.Background(), home, intent)
	}
	defer connection.Close()
	finished := launchprofile.Begin("broker.request")
	plan, err := brokerPlanRequest(ctx, socket, intent)
	finished()
	if err == nil {
		if intent.Cold && !connection.Ready(ctx, plan) {
			connection.Close()
			connection = nil
		}
		if intent.Cold && connection != nil {
			err = launcher.ExecuteColdStream(ctx, plan, intent, home, loading.Clear, connection, residentRecovery(home, loading.Clear))
		} else if plan.StreamPath != "" {
			err = launcher.ExecuteStream(plan, intent, home, loading.Clear, residentRecovery(home, loading.Clear))
		} else {
			err = launcher.ExecutePlan(plan, intent, home, loading.Clear, connection)
		}
	}
	if err != nil {
		loading.Fail()
	} else if intent.Agent == "codex" && len(intent.Arguments) == 0 && isTerminal(os.Stdout) {
		loading.Clear()
		fmt.Fprintf(os.Stderr, "\nTo resume: fen resume %s\n", intent.RequestID)
	}
	return err
}

// resolveRunAgentOriginal finds the local CLI run-agent checks for. The cloud
// computer runs the agent, so only the path matters, not a child environment.
func resolveRunAgentOriginal(agent, home, self string) (string, error) {
	resolved, err := launcher.ResolveOriginalFallback(launcher.CallerRunAgent, agent, home, filepath.Join(home, ".local/share/fennec/shims"), self)
	return resolved.Original, err
}

var brokerPlanRequest = launcher.RequestPlan
var brokerReadiness = waitForAgentBroker

func runAgentWith(ctx context.Context, socket string, intent launcher.LaunchIntent, request func(context.Context, string, launcher.LaunchIntent) (launcher.LaunchReceipt, error), attach func(launcher.LaunchReceipt) error) error {
	if err := intent.Validate(); err != nil {
		return err
	}
	requestDone := launchprofile.Begin("broker.request")
	receipt, err := request(ctx, socket, intent)
	requestDone()
	if err != nil {
		return fmt.Errorf("cloud launch request %s: %w; inspect this request before retrying", intent.RequestID, err)
	}
	if receipt.SessionID != intent.RequestID || receipt.Agent != intent.Agent {
		return fmt.Errorf("cloud launch receipt identity mismatch")
	}
	if err = attach(receipt); err != nil {
		return fmt.Errorf("session %s exists; reconnect instead of relaunching: %w", receipt.SessionID, err)
	}
	return nil
}

// takeLaunchAttempt is the Get started click's attempt ID from the
// environment (FEN-1316), or "" when there is none or it is not a random
// UUID. It is removed from the environment so that only the command the
// click opened carries it, not what that command runs.
func takeLaunchAttempt() string {
	attempt := os.Getenv(cloudruntime.AttemptEnv)
	_ = os.Unsetenv(cloudruntime.AttemptEnv)
	if !cloudruntime.ValidAttempt(attempt) {
		return ""
	}
	return attempt
}

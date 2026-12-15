package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fennec/internal/computer"
	"fennec/internal/control"
	"fennec/internal/hookbridge"
	cloudruntime "fennec/internal/runtime"
	"fennec/internal/sessionid"
	"fennec/internal/updater"
	"fmt"
	"io"
	"os"
	"time"
)

// User-facing commands map to the exact same methods used by the native UI.
func fenControlCommand(arguments []string, output io.Writer) (bool, error) {
	if len(arguments) == 0 {
		return false, nil
	}
	if arguments[0] == "session" {
		return true, fenSessionCommand(arguments[1:], output)
	}
	if arguments[0] == "computer" {
		home, err := os.UserHomeDir()
		if err != nil {
			return true, err
		}
		return true, computer.Command(context.Background(), home, arguments[1:], output)
	}
	args := append([]string{}, arguments...)
	jsonOutput := false
	if len(args) > 1 && args[len(args)-1] == "--json" && args[0] != "launch" && args[0] != "send" {
		jsonOutput = true
		args = args[:len(args)-1]
	}
	if len(args) == 0 {
		return false, nil
	}
	method := ""
	params := map[string]any{}
	switch args[0] {
	case "--version", "version":
		if len(args) != 1 {
			return true, fmt.Errorf("usage: fen --version")
		}
		executable, _ := os.Executable()
		_, err := fmt.Fprintln(output, updater.BundleVersion(updater.BundlePath(executable)))
		return true, err
	case "workspaces", "projects":
		return true, fenProjectsCommand(args[1:], output)
	case "threads":
		return true, fenThreadsCommand(args[1:], output)
	case "thread":
		return true, fenThreadCommand(args[1:], output)
	case "update":
		return true, fenUpdateCommand(args[1:], output)
	case "telemetry":
		return true, fenTelemetryCommand(args[1:], output)
	case "sandbox":
		return true, fenSandboxCommand(args[1:], output)
	case "audit":
		return true, fenAuditCommand(args[1:], output)
	case "cloud":
		return true, fenCloudCommand(args[1:], output)
	case "hooks":
		if len(args) == 1 || len(args) == 2 && args[1] == "list" {
			method = "hooks.config.get"
			break
		}
		if len(args) == 3 && args[1] == "import" {
			raw, err := os.ReadFile(args[2])
			if err != nil {
				return true, err
			}
			cfg, err := hookbridge.ParseConfig(raw)
			if err != nil {
				return true, err
			}
			data, _ := json.Marshal(cfg)
			_ = json.Unmarshal(data, &params)
			method = "hooks.config.set"
			break
		}
		if len(args) == 3 && args[1] == "remove" {
			method = "hooks.config.remove"
			params["name"] = args[2]
			break
		}
		return true, fmt.Errorf("usage: fen hooks [list|import <file>|remove <name>]")
	case "status":
		if len(args) != 1 {
			return true, fmt.Errorf("usage: fen status [--json]")
		}
		return true, fenStatusCommand(jsonOutput, output, os.Stderr)
	case "settings":
		if len(args) == 1 {
			method = "settings.get"
			break
		}
		if len(args) != 3 || (args[1] != "theme" && args[1] != "language" && args[1] != "magpie" && args[1] != "auto-update" && args[1] != "env" && args[1] != "environment" && args[1] != "ssh-nodelay" && args[1] != "fennec-desktop" && args[1] != "fenbase") {
			return true, fmt.Errorf("usage: fen settings [theme|language <value> | magpie on|off | auto-update on|off | env <production|integration|url> | ssh-nodelay on|off | fennec-desktop on|off]")
		}
		method = "settings.set"
		if args[1] == "auto-update" {
			if args[2] != "on" && args[2] != "off" {
				return true, fmt.Errorf("usage: fen settings auto-update on|off")
			}
			params["auto_update"] = args[2] == "on"
			break
		}
		if args[1] == "env" || args[1] == "environment" {
			params["environment"] = args[2]
			break
		}
		if args[1] == "ssh-nodelay" {
			if args[2] != "on" && args[2] != "off" {
				return true, fmt.Errorf("usage: fen settings ssh-nodelay on|off")
			}
			params["ssh_nodelay"] = args[2] == "on"
			break
		}
		if args[1] == "fennec-desktop" {
			if args[2] != "on" && args[2] != "off" {
				return true, fmt.Errorf("usage: fen settings fennec-desktop on|off")
			}
			params["fennec_desktop"] = args[2] == "on"
			break
		}
		if args[1] == "fenbase" {
			if args[2] != "on" && args[2] != "off" {
				return true, fmt.Errorf("usage: fen settings fenbase on|off")
			}
			params["fenbase"] = args[2] == "on"
			break
		}
		params[args[1]] = args[2]
		if args[1] == "magpie" {
			if args[2] != "on" && args[2] != "off" {
				return true, fmt.Errorf("usage: fen settings magpie on|off")
			}
			params[args[1]] = args[2] == "on"
		}
	case "login-item":
		if len(args) != 2 || (args[1] != "status" && args[1] != "on" && args[1] != "off" && args[1] != "settings") {
			return true, fmt.Errorf("usage: fen login-item status|on|off|settings")
		}
		method = "login-item." + args[1]
	case "login":
		return true, fenLoginCommand(args[1:], output)
	case "logout":
		if len(args) != 1 {
			return true, fmt.Errorf("usage: fen logout")
		}
		method = "account.logout"
	case "agents":
		if len(args) != 1 {
			return true, fmt.Errorf("usage: fen agents")
		}
		method = "agents.list"
	case "account":
		if len(args) != 1 {
			return true, fmt.Errorf("usage: fen account")
		}
		method = "account.profile"
	case "billing":
		if len(args) != 1 {
			return true, fmt.Errorf("usage: fen billing")
		}
		method = "account.billing"
	case "metrics":
		if len(args) != 1 {
			return true, fmt.Errorf("usage: fen metrics")
		}
		method = "runtime.metrics"
	case "runtime":
		if len(args) != 2 || (args[1] != "status" && args[1] != "ensure" && args[1] != "retry" && args[1] != "start") {
			return true, fmt.Errorf("usage: fen runtime status|ensure|retry|start")
		}
		if args[1] == "start" {
			method = "runtime.retry"
		} else {
			method = "runtime." + args[1]
		}
	case "chatgpt":
		if len(args) == 2 && args[1] == "open" {
			return true, chatgptOpen(output)
		}
		if len(args) == 1 || len(args) == 2 && args[1] == "status" {
			method = "chatgpt.get"
			break
		}
		if len(args) != 2 || (args[1] != "on" && args[1] != "off") {
			return true, fmt.Errorf("usage: fen chatgpt [status|on|off|open]")
		}
		method = "chatgpt.set"
		params = map[string]any{"enabled": args[1] == "on"}
	case "takeover":
		return true, fenTakeoverCommand(args[1:], jsonOutput, output, os.Stderr)
	case "model":
		if len(args) < 2 || len(args) > 4 {
			return true, fmt.Errorf("usage: fen model <agent> [model|default] [effort]")
		}
		method = "model.get"
		params = map[string]any{"agent": args[1]}
		if len(args) >= 3 {
			method = "model.set"
			model := args[2]
			if model == "default" {
				model = ""
			}
			params["model"] = model
		}
		if len(args) == 4 {
			params["effort"] = args[3]
		}
	case "approvals":
		if len(args) != 1 {
			return true, fmt.Errorf("usage: fen approvals")
		}
		method = "approvals.list"
	case "approve", "deny":
		if len(args) < 2 || len(args) > 3 || len(args) == 3 && (args[0] != "approve" || args[2] != "--always") {
			return true, fmt.Errorf("usage: fen approve <id> [--always] | fen deny <id>")
		}
		method = "approvals.decide"
		params = map[string]any{"id": args[1], "allow": args[0] == "approve", "never_ask": len(args) == 3}
	case "trust":
		if len(args) != 2 || args[1] != "clear" {
			return true, fmt.Errorf("usage: fen trust clear")
		}
		method = "trust.clear"
	case "sessions":
		if len(args) != 1 {
			return true, fmt.Errorf("usage: fen sessions")
		}
		method = "sessions.list"
	case "stop", "read":
		if len(args) != 2 {
			return true, fmt.Errorf("usage: fen %s <session-id>", args[0])
		}
		method = "sessions." + args[0]
		params["session_id"] = args[1]
	case "send":
		if len(args) >= 2 && args[1] == "--enter" {
			if len(args) == 4 && args[3] == "--json" {
				args = args[:3]
			}
			if len(args) != 3 {
				return true, fmt.Errorf("usage: fen send <session-id> <text> | fen send --enter <session-id>")
			}
			method = "sessions.send"
			params = map[string]any{"session_id": args[2], "text": "\r"}
			break
		}
		if len(args) != 3 {
			return true, fmt.Errorf("usage: fen send <session-id> <text> | fen send --enter <session-id>")
		}
		if !cloudruntime.ValidSendInput(args[2]) {
			return true, fmt.Errorf("input must contain 1-16384 bytes without NUL (use a lone newline/CR or --enter to press Enter)")
		}
		method = "sessions.send"
		params = map[string]any{"session_id": args[1], "text": args[2]}
	case "launch":
		if len(args) < 2 {
			return true, fmt.Errorf("usage: fen launch <agent> [-- <agent arguments>]")
		}
		directory, err := os.Getwd()
		if err != nil {
			return true, err
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return true, err
		}
		id, err := sessionid.Allocate(home)
		if err != nil {
			return true, err
		}
		argv := args[2:]
		if len(argv) > 0 && argv[0] == "--" {
			argv = argv[1:]
		}
		method = "sessions.launch"
		params = map[string]any{"session_id": id, "agent": args[1], "directory": directory, "arguments": argv}
	default:
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	if err := ensureControl(ctx); err != nil {
		return true, err
	}
	data, err := json.Marshal(params)
	if err != nil {
		return true, err
	}
	if method == "sessions.launch" {
		return true, launchWhenReady(func() error { return callControl([]string{method}, bytes.NewReader(data), output) }, params["session_id"], time.Now().Add(launchReadyWait), time.Sleep)
	}
	return true, callControl([]string{method}, bytes.NewReader(data), output)
}

func fenLoginCommand(args []string, output io.Writer) error {
	reauth := false
	wait := false
	controllerOnly := false
	timeout := 10 * time.Minute
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--reauth":
			reauth = true
		case "--wait":
			wait = true
		case "--controller-only":
			controllerOnly = true
		case "--json":
		case "--timeout":
			if i+1 >= len(args) {
				return fmt.Errorf("usage: fen login [--reauth] [--wait] [--timeout <duration>] [--controller-only] [--json]")
			}
			i++
			parsed, err := time.ParseDuration(args[i])
			if err != nil || parsed <= 0 {
				return fmt.Errorf("invalid --timeout duration %q", args[i])
			}
			timeout = parsed
		default:
			return fmt.Errorf("usage: fen login [--reauth] [--wait] [--timeout <duration>] [--controller-only] [--json]")
		}
	}
	startCtx, startCancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer startCancel()
	if err := ensureControl(startCtx); err != nil {
		return err
	}
	socket, err := controlSocket()
	if err != nil {
		return err
	}
	client := control.Client{Socket: socket}
	if controllerOnly {
		if err = client.Call(startCtx, "settings.set", map[string]any{"controller_only": true}, nil); err != nil {
			return err
		}
	}
	params := map[string]any{}
	if reauth {
		params["reauthenticate"] = true
	}
	var state map[string]any
	if err = client.Call(startCtx, "account.login", params, &state); err != nil {
		return err
	}
	// Wait only for the device URL, never require a GUI or keep a credential in CLI.
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for state["status"] == "authorizing" && state["verification_url"] == nil {
		select {
		case <-startCtx.Done():
			return startCtx.Err()
		case <-ticker.C:
		}
		if err = client.Call(startCtx, "account.status", nil, &state); err != nil {
			return err
		}
	}
	if err = json.NewEncoder(output).Encode(state); err != nil {
		return err
	}
	if !wait || state["status"] != "authorizing" {
		return nil
	}
	waitCtx, waitCancel := context.WithTimeout(context.Background(), timeout)
	defer waitCancel()
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	for {
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("sign-in timed out before browser approval")
		case <-poll.C:
		}
		callCtx, callCancel := context.WithTimeout(waitCtx, 10*time.Second)
		err = client.Call(callCtx, "account.status", nil, &state)
		callCancel()
		if err != nil {
			return err
		}
		if state["status"] == "authorizing" {
			continue
		}
		if err = json.NewEncoder(output).Encode(state); err != nil {
			return err
		}
		if state["status"] == "authorized" {
			return nil
		}
		if code, _ := state["error"].(string); code != "" {
			return fmt.Errorf("sign-in did not complete: %s", code)
		}
		return fmt.Errorf("sign-in did not complete (status: %v)", state["status"])
	}
}

const fenControlHelp = `Fennec — one daemon, UI and CLI clients

Usage: fen [attach [session-id]]
  fen attach --fenbase [--after sequence] [--json] <session-id>  (FENBASE_URI)
  fen --version
  fen start
  fen install [--check] [--replace] [--destination <app-path>]
  fen uninstall [--dry-run] [--yes] [--purge] [--delete-cloud]  (keeps ~/.config/fennec unless --purge)
  fen update [status | check | auto [on|off]]
  fen telemetry [status|on|off]
  fen daemon start|stop|status|run
  fen login [--reauth] [--wait] [--timeout <duration>] [--controller-only]
  fen status | logout | agents | account | billing
  fen workspaces [--local] | threads <workspace> [--local]
  fen session create|steer|status|output|answer|stop|retry|done [--json]
    Run fen session --help for flags, stdin input and exit codes.
  fen runtime status|ensure|retry|start
  fen cloud status | create | delete <runtime-id> [--confirm-runtime <runtime-id>] | export [--no-sessions] [--output <file>] | import <file> | inspect <file>
  fen cloud byoc status | key | pair <host>[:<port>] --fingerprint <SHA256:...> | deploy <[user@]server> | unpair [<machine-id>]  (a self-hosted cloud computer; run fen cloud byoc deploy for its flags)
  fen takeover [agent on [--dry-run] | agent off | routing]
  fen chatgpt [status|on|off|open]  (run ChatGPT.app's codex app-server in the cloud)
  fen model <agent> [model|default] [effort]  (Cursor: the effort is part of the model id, pass none)
  fen agent login <agent> [session-id] [--json]
  fen agent logout <agent> [local|cloud] [--json]
  fen agent account <agent> [local|cloud]
  fen agent finish|cancel <agent> <session-id>
  fen sessions | launch <agent> [-- <agent arguments>]
  fen stop <session-id> | read <session-id> | send <session-id> <text> | send --enter <session-id>  (lone CR/LF or --enter presses Enter)
  fen approvals | approve <id> [--always] | deny <id> | trust clear
  fen sandbox [status | ask | auto | full]
  fen audit [--blocked | --approved] [--limit <n>] [--clear]
  fen hooks [list|import <file>|remove <name>]
  fen control <method>  (JSON parameters on stdin)
  fen settings [theme|language <value> | magpie on|off | auto-update on|off]
  fen login-item status|on|off|settings
  fen predict-stats [--json] [--all] [--since <24h|date>]  (local predictive echo statistics per agent version)
  fen year [--yes] [--year <yyyy>] [--json | [--no-open] [--html [dir]] [--chrome <path>]] [--agent-line <agent>=<line>]... [--grok-line <line>]  (look back on your year with agents, read from this device only: Claude Code, Codex, Cursor, Grok CLI, Grok Bot, Pi, Kimi Code and Antigravity; asks before reading; --yes skips the question; writes the page to the cache folder and opens it in your browser, --no-open only prints the path, --html writes it to a folder you choose (year-out when none is given), --json prints the numbers instead; PNG cards when a local Chrome is found; --agent-line adds a pasted line of at most 120 characters with no digits to the crew card)

Picker: ↑/↓ j/k select · enter attach · x kill · r refresh · esc quit
Control commands return JSON; --json is accepted explicitly.
Login returns a device authorization URL usable without opening the UI.
Closing the UI does not stop the daemon or remote sessions.
`

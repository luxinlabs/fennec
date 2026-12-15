package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agentcmd"
	"fennec/internal/cloudtarget"
	"fennec/internal/computer"
	"fennec/internal/relayreport"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fennec/internal/agent"
	"fennec/internal/daemon"
	"fennec/internal/launcher"
	"fennec/internal/localssh"
	"fennec/internal/preview"
	"fennec/internal/project"
	"fennec/internal/runta"
	"fennec/internal/setup"
	"fennec/internal/sshcarrier"
	"path/filepath"
)

func Run(arguments []string, output io.Writer) error {
	if len(arguments) == 0 || arguments[0] == "help" || arguments[0] == "--help" {
		fmt.Fprintln(output, "Fennec by Runta\n\nUsage:\n  fennec serve [-addr 127.0.0.1:7420]  Open the local control surface\n  fennec agents                         Discover installed CLI agents\n  fennec prepare-runtime                Prepare shared runtime (token JSON on stdin)\n  fennec connector                      Start local SSH approval service\n\nCloud launches run through Herdr; local SSH execution requires Fennec approval by default.")
		return nil
	}
	switch arguments[0] {
	case "mac-relay-report":
		return relayreport.Command(arguments[1:], output)
	case "prepare-session-update":
		return prepareSessionUpdateCommand(arguments[1:])
	case "computer":
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
		defer cancel()
		return computer.Command(ctx, home, arguments[1:], output)
	case "preview":
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return preview.Command(home, arguments[1:], output)
	case "transfer-ssh":
		return transferSSH(arguments[1:], os.Stdin, output, os.Stderr)
	case "hc":
		return hcCommand(arguments[1:], os.Stdin, output, os.Stderr)
	case "update-relaunch-worker":
		return updateRelaunchWorker(arguments[1:])
	case "app-restart", "app-restart-worker":
		return appRestartCommand(arguments[1:], arguments[0] == "app-restart-worker")
	case "transport-worker":
		if len(arguments) != 2 {
			return errors.New("private transport configuration required")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
		defer cancel()
		return sshcarrier.RunWorker(ctx, home, arguments[1])
	case "uninstall-worker":
		if len(arguments) != 2 {
			return fmt.Errorf("private uninstall work file required")
		}
		return runUninstallWorker(arguments[1])
	case localssh.GitCredentialRelayCommand:
		if home, err := os.UserHomeDir(); err == nil && controllerOnlyFromHome(home) {
			return errControllerOnly
		}
		return localssh.RunGitCredentialRelay(arguments[1:], os.Stdin, output)
	case "describe-control":
		return describeControl(output)
	case "daemon":
		return daemonCommand(arguments[1:], output)
	case "control-daemon":
		return serveControl(arguments[1:])
	case "control":
		var input io.Reader
		if !isTerminal(os.Stdin) {
			input = os.Stdin
		}
		return callControl(arguments[1:], input, output)
	case "fen":
		return fenCommand(arguments[1:], output)
	case "ssh-dial":
		if len(arguments) != 3 {
			return errors.New("usage: ssh-dial <host> <port>")
		}
		home, _ := os.UserHomeDir()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		allow := func(host, port string) bool { return cloudtarget.AllowsDial(home, host, port) }
		return runta.DialAndPassSSHFD(ctx, arguments[1], arguments[2], allow, runta.SSHNoDelayEnabled(home), int(os.Stdout.Fd()))
	case "ssh-proxy":
		if len(arguments) != 3 {
			return errors.New("usage: ssh-proxy <host> <port>")
		}
		// Keep OpenSSH's interactive stderr clean; returned errors still print.
		log.SetOutput(io.Discard)
		home, _ := os.UserHomeDir()
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
		defer cancel()
		allow := func(host, port string) bool { return cloudtarget.AllowsDial(home, host, port) }
		return runta.ProxySSHStdio(ctx, arguments[1], arguments[2], allow, runta.SSHNoDelayEnabled(home), os.Stdin, os.Stdout)
	case "install-entry":
		if len(arguments) != 3 {
			return errors.New("install-entry requires agent and absolute entry path")
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		return launcher.InstallEntry(arguments[2], self, arguments[1])
	case "restore-entry":
		if len(arguments) != 2 {
			return errors.New("restore-entry requires absolute entry path")
		}
		return launcher.RestoreEntry(arguments[1])
	case "dispatch-entry":
		if len(arguments) < 3 || !launcher.Supported[arguments[1]] || !filepath.IsAbs(arguments[2]) {
			return errors.New("invalid entry dispatch")
		}
		if launcher.ShouldPassthrough(arguments[1], arguments[3:]) {
			return syscall.Exec(arguments[2], append([]string{arguments[2]}, arguments[3:]...), os.Environ())
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		if runningAsStable(home) {
			return dispatchStable(home, arguments[1], arguments[2], arguments[3:])
		}
		enabled, err := launcher.EnabledAgents(filepath.Join(home, ".config/fennec/takeover.json"))
		if err != nil {
			return err
		}
		if enabled[arguments[1]] && !launcher.LocalQuery(arguments[3:]) && !launcher.LocalCommand(arguments[1], arguments[3:]) && !launcher.RunLocally() {
			return runAgentOriginal(append([]string{arguments[1]}, arguments[3:]...), arguments[2])
		}
		env, err := launcher.LocalAgentEnvironment(arguments[1])
		if err != nil {
			return err
		}
		recordLocalSession(arguments[1], arguments[3:])
		return syscall.Exec(arguments[2], append([]string{arguments[2]}, arguments[3:]...), env)
	case "shell-init":
		if len(arguments) != 2 {
			return errors.New("shell-init requires sh, bash, zsh or fish")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		script, err := launcher.ShellInit(arguments[1], filepath.Join(home, ".local/share/fennec/shims"))
		if err != nil {
			return err
		}
		_, err = io.WriteString(output, script)
		return err
	case "install-shims":
		if len(arguments) != 1 {
			return errors.New("install-shims takes no arguments")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		directory := filepath.Join(home, ".local/share/fennec/shims")
		if err = launcher.InstallShims(directory, self, agent.ExecutableSearchPath(home)); err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(map[string]string{"directory": directory})
	case "dispatch-agent":
		if len(arguments) < 2 || !launcher.Supported[arguments[1]] {
			return errors.New("supported agent required")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		shims := filepath.Join(home, ".local/share/fennec/shims")
		if launcher.ShouldPassthrough(arguments[1], arguments[2:]) {
			return launcher.ExecPassthrough(arguments[1], arguments[2:], shims)
		}
		if runningAsStable(home) {
			return dispatchStable(home, arguments[1], "", arguments[2:])
		}
		enabled, err := launcher.EnabledAgents(filepath.Join(home, ".config/fennec/takeover.json"))
		if err != nil {
			return err
		}
		cloud := enabled[arguments[1]] && !launcher.RunLocally()
		local := launcher.LocalCommand(arguments[1], arguments[2:])
		if cloud && !local && !launcher.LocalQuery(arguments[2:]) {
			return runAgent(arguments[1:])
		}
		err = launcher.ExecLocal(arguments[1], arguments[2:], filepath.Join(home, ".local/share/fennec/shims"))
		if cloud && !local && errors.Is(err, launcher.ErrNotInstalled) {
			// --version/--help run here only as a shortcut; with no CLI on
			// this Mac they go to the cloud computer like any other run (FEN-27).
			return runAgent(arguments[1:])
		}
		return err
	case "dispatch-stable":
		// Shell functions call the stable dispatcher with the command name.
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		if len(arguments) >= 2 && arguments[1] == agentcmd.CursorAlias {
			if arguments[1], err = cursorAliasCommand(home, arguments[2:]); err != nil {
				return err
			}
		}
		if len(arguments) < 2 || agentForCommand(arguments[1]) == "" {
			return errors.New("supported agent required")
		}
		if !runningAsStable(home) {
			return Run(append([]string{"dispatch-agent", agentForCommand(arguments[1])}, arguments[2:]...), output)
		}
		return dispatchStable(home, agentForCommand(arguments[1]), "", arguments[2:])
	case "cleanup-after-removal":
		return cleanupAfterRemoval()
	case "run-agent":
		return runAgent(arguments[1:])
	case "launch-broker":
		if len(arguments) != 1 {
			return errors.New("launch-broker takes private configuration on stdin")
		}
		return launchBroker(os.Stdin, output)
	case "reconnect":
		if len(arguments) != 2 {
			return errors.New("reconnect requires a Fennec session ID")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		receipt, err := launcher.ReadReceipt(filepath.Join(home, ".config/fennec/launches"), arguments[1])
		if err != nil {
			return err
		}
		return reconnectResident(context.Background(), receipt, home, func() {})
	case "attach":
		if len(arguments) != 4 {
			return errors.New("attach requires runtime ID, terminal address and session ID")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return reconnectResident(context.Background(), launcher.LaunchReceipt{RuntimeID: arguments[1], Address: arguments[2], SessionID: arguments[3]}, home, func() {})
	case "cloud-agent":
		return cloudAgent(arguments[1:])
	case "launch-project":
		if len(arguments) != 1 {
			return errors.New("launch-project takes JSON on stdin")
		}
		return launchProject(os.Stdin, output)
	case "sync":
		return syncCommand(arguments[1:], output)
	case "sync-project":
		if len(arguments) != 1 {
			return errors.New("sync-project takes JSON on stdin")
		}
		return syncProject(os.Stdin, output)
	case "project-manifest":
		if len(arguments) > 2 {
			return errors.New("project-manifest accepts one project directory")
		}
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		if len(arguments) == 2 {
			cwd = arguments[1]
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		manifest, err := project.ManifestGit(ctx, cwd)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(manifest)
	case "attach-session":
		if len(arguments) != 4 {
			return errors.New("attach-session requires runtime ID, Herdr address and session ID")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return reconnectResident(context.Background(), launcher.LaunchReceipt{RuntimeID: arguments[1], Address: arguments[2], SessionID: arguments[3]}, home, func() {})
	case "local-agent":
		if len(arguments) < 2 {
			return errors.New("local-agent requires a supported agent name")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return launcher.ExecLocal(arguments[1], arguments[2:], filepath.Join(home, ".local", "share", "fennec", "shims"))
	case "send-session":
		if len(arguments) != 1 {
			return errors.New("send-session takes JSON on stdin")
		}
		return sessionControlAlias(os.Stdin, output, "send")
	case "read-session":
		if len(arguments) != 1 {
			return errors.New("read-session takes JSON on stdin")
		}
		return sessionControlAlias(os.Stdin, output, "read")
	case "stop-session":
		if len(arguments) != 1 {
			return errors.New("stop-session takes JSON on stdin")
		}
		return stopSessionShared(os.Stdin, output)
	case "list-sessions":
		if len(arguments) != 1 {
			return errors.New("list-sessions takes JSON on stdin")
		}
		return sessionControlAlias(os.Stdin, output, "list")
	case "launch-session":
		if len(arguments) != 1 {
			return errors.New("launch-session takes JSON on stdin")
		}
		return sessionControlAlias(os.Stdin, output, "launch")
	case "link-runtime":
		if len(arguments) != 1 {
			return errors.New("link-runtime takes no arguments")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		if controllerOnlyFromHome(home) {
			return errControllerOnly
		}
		var input struct {
			Token string `json:"token"`
			localssh.LinkConfig
		}
		decoder := json.NewDecoder(os.Stdin)
		if err := decoder.Decode(&input); err != nil {
			return err
		}
		if input.Token == "" {
			return errors.New("token required")
		}
		input.Directory = filepath.Join(home, ".config", "fennec", "ssh")
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		defer cancel()
		go func() { io.Copy(io.Discard, decoder.Buffered()); io.Copy(io.Discard, os.Stdin); cancel() }()
		client := runta.NewClient(home, input.Token)
		return localssh.Link(ctx, client, input.LinkConfig, func(stage, detail string) {
			json.NewEncoder(output).Encode(map[string]string{"type": "connector_status", "stage": stage, "detail": detail})
		})
	case "select-model":
		if len(arguments) != 1 {
			return errors.New("select-model takes JSON on stdin")
		}
		var input struct {
			Token string `json:"token"`
			Agent string `json:"agent"`
			Model string `json:"model"`
		}
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 65536)).Decode(&input); err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		client := runta.NewClient(home, input.Token)
		user, err := client.CurrentUser(ctx)
		if err != nil {
			return err
		}
		if err = setup.SaveModelPreference(filepath.Join(home, ".config", "fennec"), user, input.Agent, input.Model); err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(map[string]string{"status": "saved", "agent": input.Agent})
	case "agent-versions":
		return json.NewEncoder(output).Encode(agent.DetectVersions(context.Background()))
	case "prepare-runtime":
		// Credentials arrive only over the parent-owned pipe, never argv.
		var input struct {
			Token string `json:"token"`
		}
		if len(arguments) != 1 {
			return errors.New("prepare-runtime takes no arguments")
		}
		if err := json.NewDecoder(io.LimitReader(os.Stdin, 65536)).Decode(&input); err != nil {
			return err
		}
		if input.Token == "" {
			return errors.New("token required")
		}
		lifecycle, stopLifecycle := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stopLifecycle()
		ctx, cancel := context.WithTimeout(lifecycle, 12*time.Minute)
		defer cancel()
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		return prepareRuntime(ctx, newRuntaComputer(home, input.Token, false), output)
	case "connector":
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		if controllerOnlyFromHome(home) {
			return errControllerOnly
		}
		flags := flag.NewFlagSet("connector", flag.ContinueOnError)
		requireApproval := flags.Bool("require-approval", true, "require one-shot command approval")
		directory := flags.String("state-dir", filepath.Join(home, ".config", "fennec", "ssh"), "private connector state directory")
		if err := flags.Parse(arguments[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 {
			return errors.New("unexpected connector arguments")
		}
		return localssh.RunWithApproval(context.Background(), *directory, os.Stdin, output, *requireApproval)
	case "agents":
		if len(arguments) != 1 {
			return errors.New("agents takes no arguments")
		}
		return json.NewEncoder(output).Encode(agent.Discover())
	case "serve":
		flags := flag.NewFlagSet("serve", flag.ContinueOnError)
		flags.SetOutput(output)
		address := flags.String("addr", "127.0.0.1:7420", "loopback listen address")
		if err := flags.Parse(arguments[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil
			}
			return err
		}
		if flags.NArg() != 0 || !daemon.Loopback(*address) {
			return errors.New("serve requires a loopback IP address and no positional arguments")
		}
		server := &http.Server{Addr: *address, Handler: daemon.Handler(*address), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, WriteTimeout: 15 * time.Second}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		go func() {
			<-ctx.Done()
			shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			server.Shutdown(shutdown)
		}()
		fmt.Fprintf(output, "Fennec development preview: http://%s\nRead-only preview; manage cloud sessions with fen or the macOS app.\n", *address)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	default:
		return fmt.Errorf("unsupported command %q; run fennec help", arguments[0])
	}
}

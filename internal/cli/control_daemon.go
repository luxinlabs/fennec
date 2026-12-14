package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fennec/internal/control"
	"fennec/internal/controlplane"
	"fennec/internal/installation"
	"fennec/internal/launchprofile"
	"fennec/internal/runta"
	"fennec/internal/setup"
	"fennec/internal/uninstall"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const daemonLabel = "com.runta.fennec.daemon"

func daemonTarget() string { return "gui/" + strconv.Itoa(os.Getuid()) + "/" + daemonLabel }
func daemonPlist(binary, logPath string) []byte {
	escape := func(s string) string { var out bytes.Buffer; xml.EscapeText(&out, []byte(s)); return out.String() }
	return []byte(`<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>Label</key><string>` + daemonLabel + `</string><key>ProgramArguments</key><array><string>` + escape(binary) + `</string><string>control-daemon</string></array><key>RunAtLoad</key><false/><key>KeepAlive</key><dict><key>AfterInitialDemand</key><true/><key>SuccessfulExit</key><false/></dict><key>ThrottleInterval</key><integer>5</integer><key>ExitTimeOut</key><integer>60</integer><key>ProcessType</key><string>Background</string><key>StandardErrorPath</key><string>` + escape(logPath) + `</string></dict></plist>`)
}

// registrationTuning matches LaunchAgent keys that only tune how launchd
// stops or throttles the daemon, never which program it runs.
var registrationTuning = regexp.MustCompile(`<key>(?:ExitTimeOut|ThrottleInterval)</key><integer>[0-9]+</integer>`)

// equivalentRegistration ignores shutdown tuning when deciding whether a
// same-build daemon must be replaced. Long-lived `fen attach` shims from an
// older build compare the plist against their own bytes; if the new build also
// demanded its exact bytes, each side would boot out the daemon and rewrite the
// file in turn, restarting it every few seconds for up to 30 minutes (FEN-863
// on 2026-12-04 14:25, FEN-953 on 2026-12-05 00:53 and 01:04, UTC+8). Now an
// older shim rewrites its bytes once and this build accepts them; a new build
// ID still replaces the daemon and writes the current registration.
func equivalentRegistration(actual, desired []byte) bool {
	return bytes.Equal(registrationTuning.ReplaceAll(actual, nil), registrationTuning.ReplaceAll(desired, nil))
}

func ensureControl(ctx context.Context) error {
	return ensureControlReplacing(ctx, 0)
}

// A restart names the daemon observed before the UI exited. Reconnecting shims
// share this lock; a replacement already running must not be restarted again.
// Zero means ordinary startup, -1 means the old daemon did not answer ping.
func ensureControlReplacing(ctx context.Context, retiringPID int) error {
	defer launchprofile.Begin("daemon.ensure")()
	socket, err := controlSocket()
	if err != nil {
		return err
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if runtime.GOOS == "darwin" && filepath.Base(filepath.Dir(binary)) == "MacOS" {
		location, err := installation.Inspect(binary, home)
		if err != nil {
			return err
		}
		if location.Required {
			return fmt.Errorf("install Fennec in Applications before starting it")
		}
		binary = filepath.Join(location.Application, "Contents/MacOS/fen")
	}
	packaged := runtime.GOOS == "darwin" && (filepath.Base(binary) == "fen" || filepath.Base(binary) == "fennec-daemon") && filepath.Base(filepath.Dir(binary)) == "MacOS" && !strings.HasPrefix(binary, "/tmp/") && !strings.HasPrefix(binary, os.TempDir())
	plist := filepath.Join(home, "Library/LaunchAgents", daemonLabel+".plist")
	desiredRegistration := daemonPlist(binary, filepath.Join(home, ".config/fennec/logs/daemon.log"))
	actualExecutable := ""
	actualPID := 0
	registrationMatches := func() bool {
		data, err := os.ReadFile(plist)
		return err == nil && equivalentRegistration(data, desiredRegistration)
	}
	expected := ""
	if packaged {
		data, readErr := os.ReadFile(filepath.Join(filepath.Dir(binary), "../Resources/control-build-id"))
		if readErr != nil {
			return fmt.Errorf("incomplete Fennec bundle: missing control build identity")
		}
		expected = strings.TrimSpace(string(data))
		if len(expected) != 64 {
			return fmt.Errorf("invalid control build identity")
		}
	}
	ping := func() (string, error) {
		probe, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		var result struct {
			PID        int    `json:"pid"`
			BuildID    string `json:"build_id"`
			Executable string `json:"executable"`
		}
		err := (control.Client{Socket: socket}).Call(probe, "daemon.ping", nil, &result)
		actualExecutable = result.Executable
		actualPID = result.PID
		return result.BuildID, err
	}
	actual, err := ping()
	if err == nil && restartAlreadySatisfied(retiringPID, actualPID) && (expected == "" || reusableDaemon(expected, actual, binary, actualExecutable, registrationMatches())) {
		return nil
	}
	var fault *control.Fault
	if err != nil && (!errors.As(err, &fault) || fault.Code != "daemon_unavailable") {
		return err
	}
	if runtime.GOOS != "darwin" || !packaged {
		return ensureStandaloneControl(ctx, binary, socket, retiringPID, ping)
	}
	if uninstallRunning(home) {
		return fmt.Errorf("Fennec is uninstalling")
	}
	lock, err := acquireControlStartLock(ctx, filepath.Dir(socket))
	if err != nil {
		return err
	}
	defer lock.Close()
	actual, err = ping()
	if err == nil && restartAlreadySatisfied(retiringPID, actualPID) && reusableDaemon(expected, actual, binary, actualExecutable, registrationMatches()) {
		return nil
	}
	if uninstallRunning(home) {
		return fmt.Errorf("Fennec is uninstalling")
	}
	// A live job can still point to an old location, or be crash-looping without
	// answering ping. Replace its registration before bootstrapping the new path.
	if exec.CommandContext(ctx, "/bin/launchctl", "print", daemonTarget()).Run() == nil {
		_ = control.MarkRestarting(socket)
		registered, _ := os.ReadFile(plist)
		if !bytes.Contains(registered, []byte("<key>ExitTimeOut</key><integer>60</integer>")) {
			drainCtx, cancelDrain := context.WithTimeout(ctx, 55*time.Second)
			_ = (control.Client{Socket: socket}).Call(drainCtx, "daemon.drain", nil, nil)
			cancelDrain()
		}
		if exec.CommandContext(ctx, "/bin/launchctl", "bootout", daemonTarget()).Run() != nil {
			return fmt.Errorf("unable to replace the previous Fennec service")
		}
		if err := waitServiceRemoval(ctx, func() bool { return exec.CommandContext(ctx, "/bin/launchctl", "print", daemonTarget()).Run() == nil }); err != nil {
			return err
		}
	}
	directory := filepath.Join(home, "Library/LaunchAgents")
	if err = os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	logs := filepath.Join(home, ".config/fennec/logs")
	if err = os.MkdirAll(logs, 0700); err != nil {
		return err
	}
	data := desiredRegistration
	// The LaunchAgent is per-user and contains paths only, never credentials.
	file, err := os.CreateTemp(directory, ".fennec-agent-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), plist); err != nil {
		return err
	}
	launchctlDone := launchprofile.Begin("daemon.launchctl")
	if err = exec.CommandContext(ctx, "/bin/launchctl", "print", daemonTarget()).Run(); err != nil {
		if err = exec.CommandContext(ctx, "/bin/launchctl", "bootstrap", "gui/"+strconv.Itoa(os.Getuid()), plist).Run(); err != nil {
			if exec.CommandContext(ctx, "/bin/launchctl", "print", daemonTarget()).Run() != nil {
				return fmt.Errorf("unable to register Fennec daemon")
			}
		}
	}
	if err = exec.CommandContext(ctx, "/bin/launchctl", "kickstart", daemonTarget()).Run(); err != nil {
		return fmt.Errorf("unable to start Fennec daemon")
	}
	launchctlDone()
	defer launchprofile.Begin("daemon.wait_ready")()
	return waitControlReady(ctx, expected, func() (string, error) {
		id, err := ping()
		if err == nil && !reusableDaemon(expected, id, binary, actualExecutable, registrationMatches()) {
			return "", fmt.Errorf("waiting for the installed Fennec service")
		}
		return id, err
	},
		func() bool { return exec.CommandContext(ctx, "/bin/launchctl", "print", daemonTarget()).Run() == nil },
		func() error {
			if err := exec.CommandContext(ctx, "/bin/launchctl", "bootstrap", "gui/"+strconv.Itoa(os.Getuid()), plist).Run(); err != nil && exec.CommandContext(ctx, "/bin/launchctl", "print", daemonTarget()).Run() != nil {
				return err
			}
			return exec.CommandContext(ctx, "/bin/launchctl", "kickstart", daemonTarget()).Run()
		})
}

func reusableDaemon(expected, actual, binary, running string, registrationMatches bool) bool {
	if expected == "" || actual != expected || running == "" || !registrationMatches {
		return false
	}
	canonical := func(path string) string {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			return resolved
		}
		return filepath.Clean(path)
	}
	return canonical(binary) == canonical(running)
}

// A concurrent reconnect can kickstart a registration that is still retiring
// during bootout. Its disappearance must trigger registration again while the
// caller still owns the startup lock, rather than stranding every other client.
func waitControlReady(ctx context.Context, expected string, ping func() (string, error), registered func() bool, bootstrap func() error) error {
	timer := time.NewTicker(50 * time.Millisecond)
	defer timer.Stop()
	for {
		actual, err := ping()
		if err == nil && actual == expected {
			return nil
		}
		if ctx.Err() == nil && !registered() {
			if err := bootstrap(); err != nil && !registered() {
				return fmt.Errorf("unable to register Fennec daemon: %w", err)
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("daemon did not become ready: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

// bootout may acknowledge before launchd drops the old job registration. Never
// kickstart that retiring job: it would disappear after the apparent success.
func waitServiceRemoval(ctx context.Context, present func() bool) error {
	for present() {
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("previous service did not unregister: %w", ctx.Err())
		case <-timer.C:
		}
	}
	return ctx.Err()
}
func isTestBinary(binary string) bool {
	base := filepath.Base(binary)
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

func ensureStandaloneControl(ctx context.Context, binary, socket string, retiringPID int, ping func() (string, error)) error {
	if os.Getenv("FENNEC_NO_AUTOSTART") == "1" || isTestBinary(binary) {
		return fmt.Errorf("start fen daemon run first")
	}
	lock, err := acquireControlStartLock(ctx, filepath.Dir(socket))
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err := ping(); err == nil && retiringPID == 0 {
		return nil
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open %s: %w", os.DevNull, err)
	}
	defer devNull.Close()
	cmd := exec.Command(binary, "daemon", "run")
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start background daemon: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := ping(); err == nil {
			return nil
		}
		select {
		case err := <-exited:
			if err != nil {
				return fmt.Errorf("background daemon exited: %w", err)
			}
			return fmt.Errorf("background daemon exited before becoming ready")
		case <-ctx.Done():
			if cmd.Process != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
				select {
				case <-exited:
				case <-time.After(time.Second):
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
					<-exited
				}
			}
			return fmt.Errorf("daemon did not become ready: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func stopStandaloneControl(ctx context.Context, socket string) error {
	var result struct {
		PID int `json:"pid"`
	}
	if err := (control.Client{Socket: socket}).Call(ctx, "daemon.ping", nil, &result); err != nil {
		var fault *control.Fault
		if errors.As(err, &fault) && fault.Code == "daemon_unavailable" {
			return nil
		}
		return err
	}
	if result.PID <= 0 {
		return fmt.Errorf("unable to determine daemon PID")
	}
	if err := syscall.Kill(result.PID, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("unable to stop Fennec daemon: %w", err)
	}
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		probe, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		err := (control.Client{Socket: socket}).Call(probe, "daemon.ping", nil, &result)
		cancel()
		if err != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("daemon did not stop: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func daemonCommand(arguments []string, output io.Writer) error {
	if len(arguments) != 1 {
		return fmt.Errorf("usage: fen daemon start|stop|status|run")
	}
	if arguments[0] == "run" {
		return serveControl(nil)
	}
	timeout := 75 * time.Second
	if arguments[0] == "status" {
		timeout = 15 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	switch arguments[0] {
	case "start":
		return ensureControl(ctx)
	case "stop":
		socket, err := controlSocket()
		if err != nil {
			return err
		}
		binary, _ := os.Executable()
		packaged := runtime.GOOS == "darwin" && (filepath.Base(binary) == "fen" || filepath.Base(binary) == "fennec-daemon") && filepath.Base(filepath.Dir(binary)) == "MacOS" && !strings.HasPrefix(binary, "/tmp/") && !strings.HasPrefix(binary, os.TempDir())
		if runtime.GOOS != "darwin" || !packaged {
			return stopStandaloneControl(ctx, socket)
		}
		lock, err := acquireControlStartLock(ctx, filepath.Dir(socket))
		if err != nil {
			return err
		}
		defer lock.Close()
		if err := exec.CommandContext(ctx, "/bin/launchctl", "bootout", daemonTarget()).Run(); err != nil {
			return fmt.Errorf("unable to stop Fennec daemon")
		}
		return waitServiceRemoval(ctx, func() bool {
			return exec.CommandContext(ctx, "/bin/launchctl", "print", daemonTarget()).Run() == nil
		})
	case "status":
		socket, err := controlSocket()
		if err != nil {
			return err
		}
		var result json.RawMessage
		if err = (control.Client{Socket: socket}).Call(ctx, "daemon.ping", nil, &result); err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(result)
	default:
		return fmt.Errorf("unknown daemon command")
	}
}

func waitForBroker(ctx context.Context) error {
	return waitForAgentBroker(ctx, "")
}

func waitForAgentBroker(ctx context.Context, agent string) error {
	defer launchprofile.Begin("broker.wait_ready")()
	home, _ := os.UserHomeDir()
	if home != "" && uninstall.Pending(home) {
		return fmt.Errorf("Fennec uninstall is pending; finish it before starting a cloud agent")
	}
	if err := ensureControl(ctx); err != nil {
		return err
	}
	socket, err := controlSocket()
	if err != nil {
		return err
	}
	client := control.Client{Socket: socket}
	started := time.Now()
	autoStarted := false
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var state struct {
			Account struct {
				Status string `json:"status"`
			} `json:"account"`
			Runtime struct {
				Stage       string            `json:"stage"`
				Error       string            `json:"error"`
				Preparation map[string]string `json:"preparation"`
				Events      map[string]struct {
					Results string `json:"results"`
				} `json:"events"`
			} `json:"runtime"`
			Services struct {
				Ready  bool     `json:"broker_ready"`
				Active []string `json:"active"`
			} `json:"services"`
		}
		if err := client.Call(ctx, "state.get", nil, &state); err != nil {
			return err
		}
		// A launch now would only fail later on the dead connection.
		if state.Runtime.Stage == "unreachable" {
			if agent != "" && !autoStarted && (state.Runtime.Error == "stopped" || state.Runtime.Error == "paused") {
				autoStarted = true
				if err := client.Call(ctx, "runtime.ensure", nil, nil); err != nil {
					return err
				}
				continue
			}
			return fmt.Errorf("%s", unreachableRuntimeMessage(state.Runtime.Error, home))
		}
		if state.Services.Ready && brokerAgentReady(agent, state.Services.Active) {
			return nil
		}
		if agent != "" && state.Services.Ready && state.Runtime.Stage == "ready" {
			var routes []setup.RouteResult
			_ = json.Unmarshal([]byte(state.Runtime.Events["route_results"].Results), &routes)
			for _, route := range routes {
				if route.Agent == agent {
					switch route.Status {
					case "consent_required":
						return fmt.Errorf("%s cloud provider access needs confirmation; open Fennec > Agents > %s and confirm Run in cloud before retrying", agent, agent)
					case "verification_failed", "configuration_failed":
						return fmt.Errorf("%s cloud model configuration could not be confirmed; open Fennec > Agents > %s and use Sync credentials or choose the model again", agent, agent)
					case "credentials_required", "credentials_unavailable", "model_authentication_required":
						return fmt.Errorf("%s cloud credentials need attention; open Fennec > Agents > %s and use Sync credentials", agent, agent)
					}
				}
			}
			return fmt.Errorf("%s is not configured to run in the cloud", agent)
		}
		if state.Account.Status == "signed_out" && time.Since(started) > 200*time.Millisecond {
			return fmt.Errorf("sign in with fen login first")
		}
		if state.Runtime.Stage == "failed" {
			if state.Runtime.Preparation["status"] == "billing_restricted" {
				if agent != "" && !autoStarted {
					autoStarted = true
					if err := client.Call(ctx, "runtime.ensure", nil, nil); err != nil {
						return err
					}
					continue
				}
				return fmt.Errorf("%s", unreachableRuntimeMessage("billing_restricted", home))
			}
			return fmt.Errorf("runtime preparation failed; inspect fen status and use fen runtime retry")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func unreachableRuntimeMessage(cause, home string) string {
	switch cause {
	case "stopped":
		return "Your cloud computer is stopped; run fen runtime start to start it"
	case "paused":
		return "Your cloud computer is paused; run fen runtime start to resume it"
	case "deleted":
		return "Your cloud computer was deleted and is being recreated; try again shortly"
	case "failed":
		return "Your cloud computer failed; run fen runtime retry (or fen runtime start) to replace it"
	case "billing_restricted":
		return controlplane.BillingRestrictedMessage(runta.ActiveEnvironment(home).Dashboard)
	default:
		return "Fennec can't reach your cloud computer right now; it reconnects automatically, so try again shortly"
	}
}

func brokerAgentReady(agent string, active []string) bool {
	if agent == "" {
		return true
	}
	for _, id := range active {
		if id == agent {
			return true
		}
	}
	return false
}

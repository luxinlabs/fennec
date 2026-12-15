package cli

import (
	"context"
	"fennec/internal/agent"
	"fennec/internal/agentcmd"
	"fennec/internal/launcher"
	"fennec/internal/setup"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// terminalIntegrationReport is what the last reconcile did, for diagnosis
// (fen doctor agents) and the Agents tab. It names files and reasons only.
type terminalIntegrationReport struct {
	At         time.Time            `json:"at"`
	Dispatcher string               `json:"dispatcher"`
	Stable     string               `json:"stable_error,omitempty"`
	Shims      string               `json:"shims_error,omitempty"`
	Shell      launcher.ShellReport `json:"shell"`
	Withdrawn  bool                 `json:"withdrawn,omitempty"`
	Preserved  []string             `json:"preserved,omitempty"`
	Entries    map[string]string    `json:"entries,omitempty"`
}

// launcherDispatcher is what launchers should call: the stable dispatcher once
// it is registered for this executable's application, else the executable.
func launcherDispatcher(home, executable string) string {
	stable := launcher.StableExecutable(home)
	if info, err := os.Stat(stable); err == nil && info.Mode().IsRegular() && launcher.RegisteredExecutable(home) == executable {
		return stable
	}
	return executable
}

func terminalIntegrationPath(home string) string {
	return filepath.Join(home, ".config/fennec/diagnostics/terminal-integration.json")
}

// terminalIntegrationWanted reports whether there is terminal integration to
// reconcile: an agent runs in the cloud, or Fennec's shell integration or
// shims are on disk. With no agent on, the reconcile takes them away.
func terminalIntegrationWanted(home string) bool {
	if enabled, err := launcher.EnabledAgents(filepath.Join(home, ".config/fennec/takeover.json")); err == nil && len(enabled) > 0 {
		return true
	}
	if len(launcher.RecordedShellFiles(home)) > 0 {
		return true
	}
	if entries, err := os.ReadDir(filepath.Join(home, ".local/share/fennec/shims")); err == nil && len(entries) > 0 {
		return true
	}
	return false
}

// terminalIntegrationDue reports whether the broker reconciles the terminal
// integration: once an agent is taken over, to keep an installed one current,
// or to take it away after the last agent was turned off. Preparing a cloud
// computer alone leaves the shell startup files and PATH as they are; turning
// takeover on later reconciles them (reconcileTerminalIntegrationOnSelection).
func terminalIntegrationDue(home string, selection []string) bool {
	return len(selection) > 0 || terminalIntegrationWanted(home)
}

// loginShell is the account's login shell, not the daemon's SHELL: a GUI
// LaunchAgent's environment does not carry the user's shell.
func loginShell(ctx context.Context) string {
	if runtime.GOOS == "darwin" {
		if u, err := user.Current(); err == nil {
			step, cancel := context.WithTimeout(ctx, 5*time.Second)
			out, err := exec.CommandContext(step, "/usr/bin/dscl", ".", "-read", "/Users/"+u.Username, "UserShell").Output()
			cancel()
			if err == nil {
				if _, shell, ok := strings.Cut(strings.TrimSpace(string(out)), "UserShell:"); ok && filepath.IsAbs(strings.TrimSpace(shell)) {
					return strings.TrimSpace(shell)
				}
			}
		}
	}
	if shell := os.Getenv("SHELL"); filepath.IsAbs(shell) {
		return shell
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh"
	}
	return "/bin/bash"
}

var terminalReconcile struct {
	sync.Mutex
	running, again bool
	selection      string
}

// reconcileTerminalIntegrationOnSelection reconciles when the selected agents
// change; selection events repeat with every runtime event. An empty selection
// reconciles only what is installed: there is nothing to take away otherwise.
func reconcileTerminalIntegrationOnSelection(home, executable, selection string) {
	terminalReconcile.Lock()
	changed := terminalReconcile.selection != selection
	terminalReconcile.selection = selection
	terminalReconcile.Unlock()
	if changed && (selection != "" || terminalIntegrationWanted(home)) {
		reconcileTerminalIntegrationSoon(home, executable)
	}
}

// reconcileTerminalIntegrationSoon runs one reconcile in the background,
// coalescing requests made while one runs.
func reconcileTerminalIntegrationSoon(home, executable string) {
	terminalReconcile.Lock()
	if terminalReconcile.running {
		terminalReconcile.again = true
		terminalReconcile.Unlock()
		return
	}
	terminalReconcile.running = true
	terminalReconcile.Unlock()
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			reconcileTerminalIntegration(ctx, home, executable)
			cancel()
			terminalReconcile.Lock()
			if !terminalReconcile.again {
				terminalReconcile.running = false
				terminalReconcile.Unlock()
				return
			}
			terminalReconcile.again = false
			terminalReconcile.Unlock()
		}
	}()
}

// reconcileTerminalIntegration installs the stable dispatcher, the cleanup
// agent and, for the enabled agents only, the shims, the shell functions and
// the entry wrappers. An agent that is off gets its own entry back, and with
// every agent off the whole integration is taken away, which also clears what
// earlier versions installed for all agents at once (FEN-1405). Nothing here
// fails the cloud handoff: every failure is recorded in the report instead.
func reconcileTerminalIntegration(ctx context.Context, home, executable string) terminalIntegrationReport {
	report := terminalIntegrationReport{At: time.Now().UTC(), Dispatcher: executable, Entries: map[string]string{}}
	enabled, err := launcher.EnabledAgents(filepath.Join(home, ".config/fennec/takeover.json"))
	if err != nil {
		// An unreadable selection is not "every agent off": keep what is there.
		report.Shims = "takeover configuration: " + err.Error()
		_ = writePublicJSON(terminalIntegrationPath(home), report)
		return report
	}
	if len(enabled) == 0 {
		report.Withdrawn = true
		report.Shell.Skipped = map[string]string{}
		for _, path := range withdrawTerminalIntegration(ctx, home, agent.ManagedEntryPaths(home), func(line string) { report.Preserved = append(report.Preserved, line) }) {
			report.Shell.Skipped[path] = "block_not_removed"
		}
		_ = writePublicJSON(terminalIntegrationPath(home), report)
		return report
	}
	if app := installedBundleForTrashWatch(executable, home); app != "" {
		stable, err := launcher.RefreshStable(home, filepath.Join(app, "Contents/MacOS/fen"))
		if err != nil {
			report.Stable = err.Error()
		} else {
			report.Dispatcher = stable
			if err := ensureCleanupAgent(ctx, home, stable, app); err != nil {
				report.Stable = "cleanup agent: " + err.Error()
			}
		}
	}
	if err := launcher.SyncShims(filepath.Join(home, ".local/share/fennec/shims"), report.Dispatcher, enabled, agent.ExecutableSearchPath(home)); err != nil {
		report.Shims = err.Error()
	}
	zdot, xdg := setup.LocalShellDirectories(ctx)
	report.Shell = launcher.InstallShellTargets(launcher.ShellTargets{Home: home, Shell: loginShell(ctx), ZDotDir: zdot, XDGConfig: xdg, Dispatcher: report.Dispatcher, Agents: enabled})
	for id := range enabled {
		entry, err := agent.EntryPath(id)
		if err != nil {
			report.Entries[id] = "no_entry"
			continue
		}
		if _, statErr := os.Lstat(entry + ".fennec-original.json"); os.IsNotExist(statErr) {
			if _, _, outside := launcher.OutsideHomeSymlink(entry, home, os.Getenv("PATH")); outside {
				report.Entries[id] = launcher.ErrOutsideHomeSymlink.Error()
				continue
			}
		}
		if err := launcher.ReconcileEntry(entry, report.Dispatcher, id); err != nil {
			report.Entries[id] = err.Error()
			continue
		}
		report.Entries[id] = "wrapped " + entry
	}
	for _, entry := range agent.ManagedEntryPaths(home) {
		for id := range launcher.Supported {
			if filepath.Base(entry) != agentcmd.BinaryName(id) {
				continue
			}
			if enabled[id] {
				_ = launcher.ReconcileEntry(entry, report.Dispatcher, id)
			} else if err := launcher.UninstallEntry(entry); err != nil {
				report.Entries[id] = "restore " + entry + ": " + err.Error()
			} else {
				report.Entries[id] = "restored " + entry
			}
		}
	}
	_ = writePublicJSON(terminalIntegrationPath(home), report)
	return report
}

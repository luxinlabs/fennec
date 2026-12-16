package cli

import (
	"bytes"
	"context"
	"encoding/xml"
	"fennec/internal/agent"
	"fennec/internal/installation"
	"fennec/internal/launcher"
	"fennec/internal/setup"
	"fennec/internal/uninstall"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The cleanup agent restores the user's environment after the application
// is moved to the Trash, whether or not the daemon is running then: it is a
// separate LaunchAgent that runs the stable dispatcher (outside the bundle) at
// each login and whenever the application's location changes.
const cleanupLabel = "com.runta.fennec.cleanup"

func cleanupPlistPath(home string) string {
	return filepath.Join(home, "Library/LaunchAgents", cleanupLabel+".plist")
}

func cleanupTarget() string { return "gui/" + strconv.Itoa(os.Getuid()) + "/" + cleanupLabel }

func cleanupPlist(stable, app, logPath string) []byte {
	escape := func(s string) string { var out bytes.Buffer; xml.EscapeText(&out, []byte(s)); return out.String() }
	return []byte(`<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"><plist version="1.0"><dict><key>Label</key><string>` + cleanupLabel + `</string><key>ProgramArguments</key><array><string>` + escape(stable) + `</string><string>cleanup-after-removal</string></array><key>RunAtLoad</key><true/><key>WatchPaths</key><array><string>` + escape(app) + `</string><string>` + escape(filepath.Dir(app)) + `</string></array><key>ThrottleInterval</key><integer>10</integer><key>ProcessType</key><string>Background</string><key>StandardErrorPath</key><string>` + escape(logPath) + `</string></dict></plist>`)
}

// ensureCleanupAgent registers the cleanup agent for the installed app.
func ensureCleanupAgent(ctx context.Context, home, stable, app string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	logs := filepath.Join(home, "Library/Logs/Fennec")
	if err := os.MkdirAll(logs, 0700); err != nil {
		return err
	}
	desired := cleanupPlist(stable, app, filepath.Join(logs, "cleanup.log"))
	path := cleanupPlistPath(home)
	current, _ := os.ReadFile(path)
	loaded := exec.CommandContext(ctx, "/bin/launchctl", "print", cleanupTarget()).Run() == nil
	if bytes.Equal(current, desired) && loaded {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".fennec-cleanup-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(desired); err == nil {
		err = file.Chmod(0644)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(file.Name(), path); err != nil {
		return err
	}
	if loaded {
		_ = exec.CommandContext(ctx, "/bin/launchctl", "bootout", cleanupTarget()).Run()
	}
	if err = exec.CommandContext(ctx, "/bin/launchctl", "bootstrap", "gui/"+strconv.Itoa(os.Getuid()), path).Run(); err != nil {
		return fmt.Errorf("unable to register the cleanup agent")
	}
	return nil
}

func cleanupLog(home, message string) {
	path := filepath.Join(home, "Library/Logs/Fennec/cleanup.log")
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	if file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
		fmt.Fprintf(file, "%s %s\n", time.Now().UTC().Format(time.RFC3339), message)
		file.Close()
	}
}

// otherInstalledApplication reports a Fennec bundle at a standard location
// other than app: the user moved the application rather than removed it.
func otherInstalledApplication(home, app string) bool {
	for _, candidate := range []string{"/Applications/Fennec.app", filepath.Join(home, "Applications/Fennec.app")} {
		if filepath.Clean(candidate) == filepath.Clean(app) {
			continue
		}
		if id, err := uninstall.BundleID(candidate); err == nil && id == "com.runta.fennec" {
			return true
		}
	}
	return false
}

// cleanupAfterRemoval is the cleanup agent's command. It acts only when the
// recorded application is gone or in a Trash, no update is replacing it, no
// other Fennec is installed, and two observations two seconds apart agree.
func cleanupAfterRemoval() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	executable := launcher.RegisteredExecutable(home)
	if executable == "" {
		return nil
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	removed := func() bool {
		if launcher.ApplicationPresent(home) || otherInstalledApplication(home, app) {
			return false
		}
		return !installation.UpdateInProgress(filepath.Dir(app))
	}
	if !removed() {
		return nil
	}
	time.Sleep(2 * time.Second)
	if !removed() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cleanupLog(home, "application removed: "+app)
	performRemovalCleanup(ctx, home, app, agent.ManagedEntryPaths(home), true, func() {
		_ = exec.CommandContext(ctx, "/bin/launchctl", "bootout", daemonTarget()).Run()
	})
	return nil
}

var (
	codexDesktopLaunchctl = func(ctx context.Context, args ...string) ([]byte, error) {
		if runtime.GOOS != "darwin" {
			return nil, nil
		}
		return exec.CommandContext(ctx, "/bin/launchctl", args...).Output()
	}
	codexDesktopRestart = func(ctx context.Context, url string) (bool, error) {
		if runtime.GOOS != "darwin" {
			return false, nil
		}
		return restartChatGPT(ctx, url)
	}
)

// restoreCodexDesktop returns Codex Desktop to its local app-server: the
// bridge variable leaves launchd, and a ChatGPT.app still started with it is
// quit (gracefully, as Quit does) and reopened without it.
func restoreCodexDesktop(ctx context.Context, home string) {
	out, _ := codexDesktopLaunchctl(ctx, "getenv", chatgptEnvironment)
	if value := strings.TrimSpace(string(out)); strings.HasPrefix(value, "ws://127.0.0.1:") && strings.Contains(value, chatgptPathPrefix) {
		if _, err := codexDesktopLaunchctl(ctx, "unsetenv", chatgptEnvironment); err != nil {
			cleanupLog(home, "launchctl unsetenv failed: "+err.Error())
		}
	}
	if restarted, err := codexDesktopRestart(ctx, ""); err != nil {
		cleanupLog(home, "ChatGPT restart: "+err.Error())
	} else if restarted {
		cleanupLog(home, "ChatGPT reopened without the bridge")
	}
	removeChatGPTStateFiles(home)
}

func removeChatGPTStateFiles(home string) {
	if matches, err := filepath.Glob(filepath.Join(home, ".config/fennec/users/*/chatgpt.json")); err == nil {
		for _, match := range matches {
			_ = os.Remove(match)
		}
	}
	_ = os.Remove(filepath.Join(home, ".config/fennec/chatgpt.json"))
}

// withdrawTerminalIntegration takes Fennec out of the user's terminal: it
// restores the wrapped entries, removes Fennec's block from the shell startup
// files and removes the initializers and the shims. Removing the application
// uses it, and so does turning the last agent off (FEN-1405). Anything that
// is no longer what Fennec wrote is left alone and reported through note. It
// returns the startup files that still carry the block, which stay recorded
// for the next attempt; the block reads nothing once the initializers are
// gone.
func withdrawTerminalIntegration(ctx context.Context, home string, entries []string, note func(string)) []string {
	for _, entry := range entries {
		if err := launcher.UninstallEntry(entry); err != nil {
			note("entry " + entry + ": " + err.Error())
		}
	}
	shellCandidates := map[string]bool{}
	for _, name := range []string{".zshenv", ".zshrc", ".bashrc", ".bash_profile", ".bash_login", ".profile", ".config/fish/conf.d/fennec.fish"} {
		shellCandidates[filepath.Join(home, name)] = true
	}
	if realHome, err := os.UserHomeDir(); err == nil && filepath.Clean(realHome) == filepath.Clean(home) {
		zdot, xdg := setup.LocalShellDirectories(ctx)
		if filepath.IsAbs(zdot) && filepath.Clean(zdot) != filepath.Clean(home) {
			shellCandidates[filepath.Join(zdot, ".zshenv")] = true
			shellCandidates[filepath.Join(zdot, ".zshrc")] = true
		}
		if filepath.IsAbs(xdg) {
			shellCandidates[filepath.Join(xdg, "fish/conf.d/fennec.fish")] = true
		}
	}
	for _, recorded := range launcher.RecordedShellFiles(home) {
		shellCandidates[recorded] = true
	}
	var failed []string
	for path := range shellCandidates {
		if err := launcher.UninstallShellFile(path); err != nil {
			note("shell " + path + ": " + err.Error())
			failed = append(failed, path)
		}
	}
	sort.Strings(failed)
	launcher.RemoveCreatedEmptyShellFiles(home)
	launcher.RemoveShims(filepath.Join(home, ".local/share/fennec/shims"))
	for _, name := range []string{"shell-init.sh", "env-init.sh"} {
		_ = os.Remove(filepath.Join(home, ".local/share/fennec", name))
	}
	launcher.KeepShellFiles(home, failed)
	return failed
}

var removalBootout = func(ctx context.Context, target string) {
	if runtime.GOOS == "darwin" {
		_ = exec.CommandContext(ctx, "/bin/launchctl", "bootout", target).Run()
	}
}

func rolloverTarget() string { return "gui/" + strconv.Itoa(os.Getuid()) + "/" + rolloverLabel }

// performRemovalCleanup restores the user's environment, in reverse order of
// installation. Each step leaves alone anything that is no longer what Fennec
// wrote. removeSelf also removes the stable dispatcher and the cleanup agent.
// bootoutDaemon stops a daemon whose registration was removed; it runs after
// every file step. When callerIsDaemon is true (the daemon's own Trash watcher),
// rollover and cleanup are booted out before bootoutDaemon so a synchronous
// self-bootout cannot truncate them.
func performRemovalCleanup(ctx context.Context, home, app string, entries []string, removeSelf bool, bootoutDaemon func(), callerIsDaemon ...bool) {
	restoreCodexDesktop(ctx, home)
	_ = os.Remove(filepath.Join(home, ".config/fennec/takeover.json"))
	// What the last preparation recorded about the cloud computer. A reinstall
	// prepares it again from scratch instead of trusting a computer that may
	// have been deleted or recreated meanwhile (FEN-25: the card said "Cloud
	// computer ready" while Runta was still creating a new one). The cloud
	// computer itself is kept.
	for _, path := range []string{checkpointPath(home), installationCheckpointPath(home)} {
		_ = os.Remove(path)
	}
	// cloud-consent.json too: after a reinstall each agent's first cloud
	// launch asks again (FEN-1201).
	for _, name := range []string{"preparation.json", "preparation-cache-status.json", "route-results.json", "cloud-consent.json"} {
		_ = os.Remove(filepath.Join(home, ".config/fennec", name))
	}
	withdrawTerminalIntegration(ctx, home, entries, func(line string) { cleanupLog(home, line) })
	launcher.KeepShellFiles(home, nil)
	plist := filepath.Join(home, "Library/LaunchAgents", daemonLabel+".plist")
	expectedDaemon := filepath.Join(app, "Contents/MacOS/fen")
	var escapedDaemon bytes.Buffer
	_ = xml.EscapeText(&escapedDaemon, []byte(expectedDaemon))
	daemonRemoved := false
	if data, err := os.ReadFile(plist); err == nil {
		if bytes.Contains(data, []byte("<string>"+escapedDaemon.String()+"</string>")) {
			_ = os.Remove(plist)
			daemonRemoved = true
		}
	} else if os.IsNotExist(err) && !otherInstalledApplication(home, app) {
		daemonRemoved = true
	}
	// Previous bundles kept by updates, auto-update staging, and interrupted installs.
	for _, dir := range installation.PruneStagingForRemoval(filepath.Dir(app)) {
		cleanupLog(home, "removed "+dir)
	}
	if removeSelf {
		// FEN-29: removing the application removes its configuration too
		// (account, settings, caches), so a reinstall starts fresh, e.g. in
		// the system language. Logs, the Keychain item and the cloud computer
		// are kept.
		if runtime.GOOS == "darwin" {
			_ = exec.CommandContext(ctx, "/usr/bin/defaults", "delete", "com.runta.fennec").Run()
		}
		if err := uninstall.RemoveConfiguration(home); err != nil {
			cleanupLog(home, "configuration: "+err.Error())
		}
		_ = os.RemoveAll(launcher.StableDir(home))
		_ = os.Remove(cleanupPlistPath(home))
		cleanupLog(home, "cleanup complete")
	}
	selfIsDaemon := len(callerIsDaemon) > 0 && callerIsDaemon[0]
	if removeSelf {
		removalBootout(ctx, rolloverTarget())
		if selfIsDaemon {
			removalBootout(ctx, cleanupTarget())
		}
	}
	if daemonRemoved && bootoutDaemon != nil {
		bootoutDaemon()
	}
	if removeSelf && !selfIsDaemon {
		// Last: this may end the running cleanup process itself.
		removalBootout(ctx, cleanupTarget())
	}
}

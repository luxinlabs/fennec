package cli

import (
	"bytes"
	"context"
	"fennec/internal/agent"
	"fennec/internal/installation"
	"fennec/internal/uninstall"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func bundlePathFromExecutable(exe string) string {
	cleaned := filepath.Clean(exe)
	if !filepath.IsAbs(cleaned) || filepath.Base(filepath.Dir(cleaned)) != "MacOS" {
		return ""
	}
	if app := filepath.Dir(filepath.Dir(filepath.Dir(cleaned))); strings.EqualFold(filepath.Ext(app), ".app") {
		return app
	}
	return ""
}

// installedBundleForTrashWatch returns the canonical .app bundle path only when
// control-daemon was launched from a real installed macOS bundle (never /tmp,
// Trash, or a repository build/ staging bundle).
func installedBundleForTrashWatch(arg0, home string) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	app := bundlePathFromExecutable(arg0)
	if app == "" {
		return ""
	}
	if installation.RequiresInstallation(app, os.TempDir(), false) {
		return ""
	}
	if filepath.Base(filepath.Dir(app)) == "build" {
		if mod, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(app)), "go.mod")); err == nil && bytes.HasPrefix(mod, []byte("module fennec\n")) {
			return ""
		}
	}
	if id, err := uninstall.BundleID(app); err != nil || id != "com.runta.fennec" {
		return ""
	}
	if home != "" && strings.HasPrefix(filepath.Base(filepath.Dir(app)), ".fennec-update-") {
		return ""
	}
	return app
}

func pathHasTrashSegment(path string) bool {
	for _, part := range strings.Split(filepath.Clean(path), string(filepath.Separator)) {
		if part == ".Trash" || part == ".Trashes" {
			return true
		}
	}
	return false
}

func bundleRemovedOrTrashed(app string, currentExecutable func() string) bool {
	if currentExecutable != nil {
		if exe := currentExecutable(); exe != "" {
			if pathHasTrashSegment(exe) {
				return true
			}
			if resolved, err := filepath.EvalSymlinks(exe); err == nil && pathHasTrashSegment(resolved) {
				return true
			}
		}
	}
	parent := filepath.Dir(app)
	if installation.UpdateInProgress(parent) {
		return false
	}
	daemon := filepath.Join(app, "Contents/MacOS/fen")
	if info, err := os.Stat(daemon); err != nil || !info.Mode().IsRegular() {
		return true
	}
	if id, err := uninstall.BundleID(app); err != nil || id != "com.runta.fennec" {
		return true
	}
	return false
}

func bundleInstalledAt(app string) bool {
	info, err := os.Stat(filepath.Join(app, "Contents/MacOS/fen"))
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	id, err := uninstall.BundleID(app)
	return err == nil && id == "com.runta.fennec"
}

func cleanupLocalAfterTrash(home, app string, entries []string, bootout func()) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	performRemovalCleanup(ctx, home, app, entries, true, bootout, true)
}

func watchInstalledApplication(ctx context.Context, interval time.Duration, home, app string, currentExecutable func() string, entries func(string) []string, bootout func(), onRemoved func()) {
	if app == "" {
		return
	}
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	misses := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if uninstallRunning(home) || uninstall.Pending(home) {
				misses = 0
				continue
			}
			if !bundleRemovedOrTrashed(app, currentExecutable) {
				misses = 0
				continue
			}
			misses++
			if misses < 2 {
				continue
			}
			// A Fennec bundle back at app (replaced in Finder) or at another
			// standard location means a reinstall or move: stop, keep the setup.
			if !bundleInstalledAt(app) && !otherInstalledApplication(home, app) {
				var managed []string
				if entries != nil {
					managed = entries(home)
				}
				cleanupLocalAfterTrash(home, app, managed, bootout)
			}
			if onRemoved != nil {
				onRemoved()
			}
			return
		}
	}
}

func stopIfStartedInTrash(home, arg0, liveExe string, entries func(string) []string, bootout func(), onRemoved func()) bool {
	if !pathHasTrashSegment(arg0) && !pathHasTrashSegment(liveExe) {
		return false
	}
	app := bundlePathFromExecutable(arg0)
	if app == "" {
		app = bundlePathFromExecutable(liveExe)
	}
	if app != "" && !otherInstalledApplication(home, app) {
		var managed []string
		if entries != nil {
			managed = entries(home)
		}
		cleanupLocalAfterTrash(home, app, managed, bootout)
	}
	if onRemoved != nil {
		onRemoved()
	}
	return true
}

func startTrashWatcher(ctx context.Context, cancel context.CancelFunc, home, arg0 string) {
	bootout := func() {
		if runtime.GOOS == "darwin" {
			step, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			_ = exec.CommandContext(step, "/bin/launchctl", "bootout", daemonTarget()).Run()
		}
	}
	app := installedBundleForTrashWatch(arg0, home)
	if app == "" {
		if liveExe := liveExecutablePath(); runtime.GOOS == "darwin" && (pathHasTrashSegment(arg0) || pathHasTrashSegment(liveExe)) {
			go stopIfStartedInTrash(home, arg0, liveExe, agent.ManagedEntryPaths, bootout, cancel)
		}
		return
	}
	go watchInstalledApplication(ctx, 2*time.Second, home, app, liveExecutablePath, agent.ManagedEntryPaths, bootout, cancel)
}

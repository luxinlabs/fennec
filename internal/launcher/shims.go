package launcher

import (
	"encoding/json"
	"errors"
	agents "fennec/internal/agentcmd"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// InstallShims writes a shim for every supported agent. Development tools and
// tests use it; the installed application uses SyncShims.
func InstallShims(directory, executable string, searchPath ...string) error {
	return installShims(directory, executable, Supported, false, searchPath...)
}

// SyncShims keeps a shim for fen and for each enabled agent, and removes the
// shims Fennec wrote for the others, so an agent that is off resolves to its
// own CLI again (FEN-1405).
func SyncShims(directory, executable string, enabled map[string]bool, searchPath ...string) error {
	return installShims(directory, executable, enabled, true, searchPath...)
}

const shimMarker = "# Fennec managed launcher v1\n"

// RemoveShims removes the shims Fennec wrote and then the directory when
// nothing else is left in it. Files of any other origin are preserved.
func RemoveShims(directory string) {
	removeShimsExcept(directory, nil)
	_ = os.Remove(directory)
}

func removeShimsExcept(directory string, keep map[string]bool) {
	items, err := os.ReadDir(directory)
	if err != nil {
		return
	}
	for _, item := range items {
		if keep[item.Name()] || !item.Type().IsRegular() {
			continue
		}
		full := filepath.Join(directory, item.Name())
		if data, err := os.ReadFile(full); err == nil && strings.HasPrefix(string(data), "#!/bin/sh\n"+shimMarker) {
			_ = os.Remove(full)
		}
	}
}

// installShims creates only Fennec-owned wrappers. It never rewrites the original
// CLI or shell configuration. Unknown files in the destination are preserved.
func installShims(directory, executable string, wanted map[string]bool, prune bool, searchPath ...string) error {
	if !filepath.IsAbs(directory) || !filepath.IsAbs(executable) || strings.ContainsAny(executable, "\x00\r\n") {
		return fmt.Errorf("absolute shim directory and executable required")
	}
	info, err := os.Stat(executable)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return fmt.Errorf("executable unavailable")
	}
	if err = os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	marker := shimMarker
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	commands := make(map[string]string, len(wanted)+1)
	keep := map[string]bool{"fen": true}
	for agent, on := range wanted {
		if on && Supported[agent] {
			commands[agent] = " dispatch-agent " + quote(agent)
			keep[agents.BinaryName(agent)] = true
		}
	}
	commands["fen"] = " fen"
	paths := os.Getenv("PATH")
	if len(searchPath) > 0 {
		paths = searchPath[0]
	}
	var failures []error
	for agent, dispatch := range commands {
		err := func() error {
			path := filepath.Join(directory, agents.BinaryName(agent))
			if info, err := os.Lstat(path); err == nil {
				if !info.Mode().IsRegular() {
					return fmt.Errorf("refusing to replace unmanaged shim")
				}
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				if !strings.HasPrefix(string(data), "#!/bin/sh\n"+marker) {
					return fmt.Errorf("refusing to replace unmanaged shim")
				}
			} else if !os.IsNotExist(err) {
				return err
			}
			original := ""
			if Supported[agent] {
				original, _ = ResolveOriginal(agent, paths, directory, executable)
			}
			removedFallback := removedShimFallback(executable, original, directory, agents.BinaryName(agent))
			script := "#!/bin/sh\n" + marker + passthroughFallback(original) + removedFallback + "exec " + quote(executable) + dispatch + " \"$@\"\n"
			file, err := os.CreateTemp(directory, ".shim-")
			if err != nil {
				return err
			}
			_, err = file.WriteString(script)
			if err == nil {
				err = file.Chmod(0700)
			}
			closeErr := file.Close()
			if err == nil {
				err = closeErr
			}
			if err == nil {
				err = os.Rename(file.Name(), path)
			}
			os.Remove(file.Name())
			if err != nil {
				return err
			}
			return nil
		}()
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", agent, err))
		}
	}
	if prune {
		removeShimsExcept(directory, keep)
	}
	return errors.Join(failures...)
}

// removedShimFallback runs the baked-in original when Fennec is gone, or falls
// back to scanning the caller's PATH (excluding shimDir and stale Fennec shims)
// so a working native CLI installed later or outside the daemon's search path
// is never blocked with exit 127.
func removedShimFallback(daemon, target, shimDir, binaryName string) string {
	return removedPathFallback(daemon, target, shimDir, binaryName, false)
}

func removedPathFallback(daemon, target, shimDir, binaryName string, skipEntries bool) string {
	quote := func(value string) string {
		return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
	}
	script := "if [ ! -e " + quote(daemon) + " ]; then\n"
	if target != "" {
		script += " if [ -x " + quote(target) + " ]; then\n  printf '%s\\n' 'Fennec is no longer installed here. Running locally.' >&2\n  unset FENNEC_LAUNCH_MODE\n  exec " + quote(target) + " \"$@\"\n fi\n"
	}
	if binaryName != "" {
		skipDir := ""
		if shimDir != "" {
			skipDir = "  [ \"$fennec_dir\" = " + quote(shimDir) + " ] && continue\n"
		}
		skipCase := "    *'# Fennec managed launcher v1'*) continue ;;\n"
		if skipEntries {
			skipCase = "    *'# Fennec managed launcher v1'*|*'# Fennec managed entry v1'*) continue ;;\n"
		}
		script += " fennec_rest=${PATH-}\n" +
			" while [ -n \"$fennec_rest\" ]; do\n" +
			"  case \"$fennec_rest\" in\n" +
			"   *:*) fennec_dir=${fennec_rest%%:*}; fennec_rest=${fennec_rest#*:} ;;\n" +
			"   *) fennec_dir=$fennec_rest; fennec_rest='' ;;\n" +
			"  esac\n" +
			"  case \"$fennec_dir\" in\n" +
			"   /*) ;;\n" +
			"   *) continue ;;\n" +
			"  esac\n" +
			skipDir +
			"  fennec_cand=\"$fennec_dir/\"" + quote(binaryName) + "\n" +
			"  if [ -f \"$fennec_cand\" ] && [ -x \"$fennec_cand\" ]; then\n" +
			"   fennec_hdr=$(LC_ALL=C /bin/dd bs=64 count=1 < \"$fennec_cand\" 2>/dev/null || LC_ALL=C dd bs=64 count=1 < \"$fennec_cand\" 2>/dev/null || true)\n" +
			"   case \"$fennec_hdr\" in\n" +
			skipCase +
			"   esac\n" +
			"   printf '%s\\n' 'Fennec is no longer installed here. Running locally.' >&2\n" +
			"   unset FENNEC_LAUNCH_MODE\n" +
			"   exec \"$fennec_cand\" \"$@\"\n" +
			"  fi\n" +
			" done\n"
	}
	missing := "Fennec is no longer installed here."
	if binaryName != "" {
		missing = "Fennec is no longer installed here. " + binaryName + ": command not found."
	}
	return script +
		" printf '%s\\n' " + quote(missing) + " >&2\n" +
		" exit 127\n" +
		"fi\n"
}

// EnabledAgents is configuration, not a readiness claim. An enabled agent with
// an unavailable broker must fail rather than silently execute on this machine.
func EnabledAgents(path string) (map[string]bool, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	var value struct {
		Agents []string `json:"agents"`
	}
	if len(data) > 8192 || json.Unmarshal(data, &value) != nil {
		return nil, fmt.Errorf("invalid takeover configuration")
	}
	result := map[string]bool{}
	for _, id := range value.Agents {
		if !Supported[id] {
			return nil, fmt.Errorf("unsupported takeover agent")
		}
		result[id] = true
	}
	return result, nil
}

// PublishEnabled writes only routing preferences, never login credentials.
func PublishEnabled(path string, agents []string) error {
	for _, id := range agents {
		if !Supported[id] {
			return fmt.Errorf("unsupported takeover agent")
		}
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("absolute takeover configuration required")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		Agents []string `json:"agents"`
	}{agents})
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".takeover-")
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
	return os.Rename(file.Name(), path)
}

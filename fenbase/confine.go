package fenbase

import (
	"os/exec"
	"path/filepath"
)

// ConfinedCommand runs a harness in the central sandbox with the same shell
// subset as a Fenbase session (benchmarks). agentSocket may be empty.
func ConfinedCommand(command []string, work, home string, readOnly, environment, network, sidecar []string, agentSocket string) (*exec.Cmd, func(), error) {
	profile := sandboxProfile{DiagnosticLog: filepath.Join(home, "fenbase-diagnostics.log"), Command: command, Directory: work, ReadOnly: append([]string{}, readOnly...), Writable: []string{home, work}, Environment: environment, NetworkAllow: network, Sidecar: sidecar, SidecarReady: "127.0.0.1:29999"}
	centralShell(&profile, home, agentSocket)
	return sandboxCommand(profile)
}

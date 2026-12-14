package fenbase

import (
	"errors"
	"os/exec"
)

type sandboxProfile struct {
	Root            string
	Command         []string
	Directory       string
	ReadOnly        []string
	Writable        []string
	Environment     []string
	NetworkAllow    []string
	ProxyExecutable string
	DiagnosticLog   string
	Sidecar         []string
	SidecarReady    string
	Binds           map[string]string
	Files           map[string]string
	Links           map[string]string
}

func SandboxMain() bool      { return false }
func NetworkProxyMain() bool { return false }
func sandboxCommand(profile sandboxProfile) (*exec.Cmd, func(), error) {
	return nil, nil, errors.New("central harness hosting requires Linux; macOS can run an execution worker")
}

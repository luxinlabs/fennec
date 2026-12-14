package fenbase

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"fennec/internal/agentservice"
	"fennec/internal/setup"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

// A server terminal is a process on a pseudo-terminal that the workspace
// owner's client reads and types into over the control connection. It carries
// an agent's own sign-in, which needs a terminal but no session.
type serverTerminal struct {
	mu      sync.Mutex
	file    *os.File
	command *exec.Cmd
	output  []byte
	base    int64
	exited  bool
	code    int
	changed chan struct{}
	agent   string
}

const (
	terminalBacklog = 1 << 20
	terminalWait    = 20 * time.Second
)

// LoginMain runs one agent's own sign-in for the workspace home in HOME. The
// server starts it on a pseudo-terminal; it is not a public command.
func LoginMain() bool {
	if len(os.Args) != 4 || os.Args[1] != "_login" {
		return false
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	err := setup.RunNativeLogin(ctx, os.Getenv("HOME"), setup.NativeLogin{Agent: os.Args[2], ID: os.Args[3]}, os.Stdin, os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Fprintln(os.Stdout, "Signed in. You can close this page.")
	os.Exit(0)
	return true
}

func (server *Server) terminal(service agentservice.Service, id string) *serverTerminal {
	value, _ := server.terminals.Load(service.Scope.Key() + "/" + id)
	terminal, _ := value.(*serverTerminal)
	return terminal
}

func (server *Server) startLoginTerminal(service agentservice.Service, plan setup.NativeLogin, completed func()) (*serverTerminal, error) {
	key := service.Scope.Key() + "/" + plan.ID
	if existing := server.terminal(service, plan.ID); existing != nil {
		if existing.agent != plan.Agent {
			return nil, errors.New("login identity is already in use")
		}
		return existing, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	home := service.Scope.Home
	command := exec.Command(executable, "_login", plan.Agent, plan.ID)
	command.Dir = home
	// Only the workspace home and its own agents; never the operator's
	// environment, keys or sign-ins.
	command.Env = setup.SystemCertificateEnvironment([]string{"HOME=" + home, "PATH=" + strings.Join([]string{filepath.Join(home, ".local/fennec/node/bin"), filepath.Join(home, ".local/fennec/agents/bin"), filepath.Join(home, ".local/bin"), "/usr/local/bin", "/usr/bin", "/bin"}, ":"), "TERM=xterm-256color", "LANG=C.UTF-8"})
	file, err := pty.StartWithSize(command, &pty.Winsize{Cols: 120, Rows: 40})
	if err != nil {
		return nil, errors.New("sign-in could not be opened")
	}
	terminal := &serverTerminal{file: file, command: command, changed: make(chan struct{}), agent: plan.Agent}
	server.terminals.Store(key, terminal)
	go func() {
		buffer := make([]byte, 16384)
		for {
			count, err := file.Read(buffer)
			if count > 0 {
				terminal.mu.Lock()
				terminal.output = append(terminal.output, buffer[:count]...)
				if extra := len(terminal.output) - terminalBacklog; extra > 0 {
					terminal.output = append([]byte{}, terminal.output[extra:]...)
					terminal.base += int64(extra)
				}
				close(terminal.changed)
				terminal.changed = make(chan struct{})
				terminal.mu.Unlock()
			}
			if err != nil {
				break
			}
		}
		code := 0
		if err := command.Wait(); err != nil {
			code = 1
		}
		file.Close()
		if code == 0 {
			completed()
		}
		terminal.mu.Lock()
		terminal.exited, terminal.code = true, code
		close(terminal.changed)
		terminal.changed = make(chan struct{})
		terminal.mu.Unlock()
		// The outcome stays readable for a while, then the record goes.
		time.AfterFunc(30*time.Minute, func() { server.terminals.CompareAndDelete(key, terminal) })
	}()
	return terminal, nil
}

func (terminal *serverTerminal) running() bool {
	terminal.mu.Lock()
	defer terminal.mu.Unlock()
	return !terminal.exited
}

func (terminal *serverTerminal) stop() {
	terminal.mu.Lock()
	exited := terminal.exited
	terminal.mu.Unlock()
	if exited || terminal.command.Process == nil {
		return
	}
	terminal.command.Process.Signal(syscall.SIGHUP)
	deadline := time.Now().Add(3 * time.Second)
	for terminal.running() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if terminal.running() {
		terminal.command.Process.Kill()
		for deadline = time.Now().Add(2 * time.Second); terminal.running() && time.Now().Before(deadline); {
			time.Sleep(50 * time.Millisecond)
		}
	}
}

// terminalOperation is the terminal protocol: read output after a byte
// offset (waiting for more), write input, and resize.
func (server *Server) terminalOperation(service agentservice.Service, message Message) (any, error) {
	var input terminalInput
	if json.Unmarshal(message.Data, &input) != nil || input.ID == "" {
		return nil, errors.New("invalid terminal request")
	}
	terminal := server.terminal(service, input.ID)
	if terminal == nil {
		return nil, errors.New("terminal not found")
	}
	return terminal.operate(message.Type, input)
}

type terminalInput struct {
	ID     string `json:"id"`
	After  int64  `json:"after"`
	WaitMS int    `json:"wait_ms"`
	Data   []byte `json:"data"`
	Cols   int    `json:"cols"`
	Rows   int    `json:"rows"`
}

func (terminal *serverTerminal) operate(operation string, input terminalInput) (any, error) {
	switch operation {
	case "terminal.write":
		if len(input.Data) == 0 || len(input.Data) > 65536 {
			return nil, errors.New("terminal input must contain 1-65536 bytes")
		}
		if !terminal.running() {
			return nil, errors.New("terminal has exited")
		}
		_, err := terminal.file.Write(input.Data)
		return map[string]bool{"ok": err == nil}, err
	case "terminal.resize":
		if input.Cols < 1 || input.Cols > 500 || input.Rows < 1 || input.Rows > 300 {
			return nil, errors.New("invalid terminal size")
		}
		if !terminal.running() {
			return map[string]bool{"ok": false}, nil
		}
		err := pty.Setsize(terminal.file, &pty.Winsize{Cols: uint16(input.Cols), Rows: uint16(input.Rows)})
		return map[string]bool{"ok": err == nil}, err
	}
	wait := min(time.Duration(max(input.WaitMS, 0))*time.Millisecond, terminalWait)
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		terminal.mu.Lock()
		after := max(input.After, terminal.base)
		end := terminal.base + int64(len(terminal.output))
		if after < end || terminal.exited {
			data := append([]byte{}, terminal.output[min(after, end)-terminal.base:]...)
			if len(data) > 65536 {
				data = data[:65536]
			}
			result := map[string]any{"data": data, "after": after, "next": after + int64(len(data)), "exited": terminal.exited && after+int64(len(data)) >= end, "code": terminal.code}
			terminal.mu.Unlock()
			return result, nil
		}
		changed := terminal.changed
		terminal.mu.Unlock()
		select {
		case <-changed:
		case <-deadline.C:
			return map[string]any{"data": []byte{}, "after": after, "next": after, "exited": false, "code": 0}, nil
		}
	}
}

// agentLoginOperation signs an agent in to its own provider on the server:
// start opens the agent's sign-in on a server terminal, finish reports and
// applies the result, cancel stops it and discards what it wrote.
func (server *Server) agentLoginOperation(ctx context.Context, connection *peer, workspace Workspace, service agentservice.Service, message Message) (any, error) {
	var input struct {
		Agent string `json:"agent"`
		ID    string `json:"session_id"`
	}
	if json.Unmarshal(message.Data, &input) != nil {
		return nil, errors.New("invalid login request")
	}
	plan := setup.NativeLogin{ID: input.ID, Agent: agent.ConfigID(input.Agent)}
	if err := plan.Validate(); err != nil {
		return nil, errors.New("invalid login request")
	}
	lock := server.workspaceLock("login/" + service.Scope.Key())
	lock.Lock()
	defer lock.Unlock()
	if _, err := server.authorize(connection, workspace.ID); err != nil {
		return nil, err
	}
	home := service.Scope.Home
	signedIn := func() bool {
		root, selected, err := setup.NativeAccountRoot(home, plan.Agent)
		return err == nil && selected && filepath.Base(root) == plan.ID
	}
	switch message.Type {
	case "agent.login.start":
		if installedBinary(home, plan.Agent) == "" {
			return nil, errors.New("install this agent on the server first")
		}
		if err := service.PrepareLogin(ctx, plan); err != nil {
			return nil, err
		}
		user := connection.user.ID
		if _, err := server.startLoginTerminal(service, plan, func() { server.acceptLogin(service, user, workspace.ID, plan) }); err != nil {
			return nil, err
		}
		return map[string]string{"session_id": plan.ID, "terminal": plan.ID, "agent": plan.Agent, "runtime_id": "fenbase"}, nil
	case "agent.login.cancel":
		if err := setup.CancelNativeLogin(ctx, home, plan); err != nil {
			if signedIn() {
				return map[string]bool{"signed_in": true}, nil
			}
			return nil, err
		}
		if terminal := server.terminal(service, plan.ID); terminal != nil {
			terminal.stop()
			if terminal.running() {
				return nil, errors.New("sign-in could not be stopped")
			}
		}
		if err := service.DiscardLogin(ctx, plan); err != nil {
			return nil, err
		}
		return map[string]bool{"canceled": true}, nil
	}
	terminal := server.terminal(service, plan.ID)
	if terminal == nil {
		return nil, errors.New("login session is unavailable")
	}
	state := map[string]any{"signed_in": signedIn(), "running": terminal.running(), "agent": plan.Agent, "session_id": plan.ID}
	if state["signed_in"] == true {
		if err := server.acceptLogin(service, connection.user.ID, workspace.ID, plan); err != nil {
			return nil, err
		}
	}
	return state, nil
}

// acceptLogin makes a completed sign-in the agent's own account for sessions
// started from now on. Running sessions of the previous account stop.
func (server *Server) acceptLogin(service agentservice.Service, user, workspace string, plan setup.NativeLogin) error {
	root, selected, err := setup.NativeAccountRoot(service.Scope.Home, plan.Agent)
	if err != nil || !selected || filepath.Base(root) != plan.ID {
		return err
	}
	lock := server.workspaceLock("services/" + service.Scope.Key())
	lock.Lock()
	previous, err := service.Profile(plan.Agent)
	changed := err == nil && (previous.Mode == "disabled" || previous.Revision == 0)
	if changed {
		_, err = service.Configure(agentservice.Profile{Agent: plan.Agent, Mode: "native", Revision: previous.Revision})
	}
	lock.Unlock()
	if err == nil {
		server.stopAccountHosts(user, workspace, plan.Agent)
	}
	return err
}

package fenbase

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"
)

// terminalCore uses hc's resident public JSON-RPC connection, just like the
// Fennec local core. Calls are serialized and uncertain mutations never retry.
type terminalCore struct {
	mu       sync.Mutex
	program  string
	process  *exec.Cmd
	input    io.WriteCloser
	replies  chan json.RawMessage
	sequence uint64
}

// terminalCoreSession names this server's terminal core. A second server on
// one machine, such as a test instance, sets FENBASE_HC_SESSION to keep its
// terminals apart.
func terminalCoreSession() string {
	if name := os.Getenv("FENBASE_HC_SESSION"); name != "" {
		return name
	}
	return "fenbase"
}

func (core *terminalCore) command(args ...string) *exec.Cmd {
	command := exec.Command(core.program, args...)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "HC_TERMINAL_ID=") && !strings.HasPrefix(entry, "HC_SESSION=") {
			command.Env = append(command.Env, entry)
		}
	}
	command.Env = append(command.Env, "HC_SESSION="+terminalCoreSession())
	return command
}
func (core *terminalCore) closeLocked() {
	if core.process != nil {
		core.input.Close()
		core.process.Process.Kill()
		core.process = nil
	}
}
func (core *terminalCore) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	core.mu.Lock()
	defer core.mu.Unlock()
	if core.program == "" {
		executable, err := os.Executable()
		if err != nil {
			return nil, err
		}
		core.program = filepath.Join(filepath.Dir(executable), "hc")
		if _, err := os.Stat(core.program); err != nil {
			return nil, errors.New("Fenbase requires hc beside the server executable for native terminal agents")
		}
	}
	if core.process == nil {
		command := core.command("connect")
		input, err := command.StdinPipe()
		if err != nil {
			return nil, err
		}
		output, err := command.StdoutPipe()
		if err != nil {
			input.Close()
			return nil, err
		}
		if err := command.Start(); err != nil {
			input.Close()
			return nil, err
		}
		core.process, core.input = command, input
		core.replies = make(chan json.RawMessage, 1)
		replies := core.replies
		go func() {
			defer close(replies)
			defer command.Wait()
			scan := bufio.NewScanner(output)
			scan.Buffer(make([]byte, 4096), 4<<20)
			for scan.Scan() {
				select {
				case replies <- append(json.RawMessage(nil), scan.Bytes()...):
				default:
					return
				}
			}
		}()
	}
	core.sequence++
	if err := json.NewEncoder(core.input).Encode(map[string]any{"jsonrpc": "2.0", "id": core.sequence, "method": method, "params": params}); err != nil {
		core.closeLocked()
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		core.closeLocked()
		return nil, ctx.Err()
	case raw, ok := <-core.replies:
		var reply struct {
			ID     uint64          `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  json.RawMessage `json:"error"`
		}
		if !ok || json.Unmarshal(raw, &reply) != nil || reply.ID != core.sequence {
			core.closeLocked()
			return nil, errors.New("terminal operation outcome is unknown")
		}
		if len(reply.Error) > 0 && string(reply.Error) != "null" {
			return nil, fmt.Errorf("terminal operation refused: %s", reply.Error)
		}
		return reply.Result, nil
	}
}

// startCollected marks a helper process to start with the garbage collector
// off (FEN-1395): the program's package initialization allocates enough to
// run two collections, 7 to 9 ms of every start in a session's launch chain.
// A helper that keeps running turns it back on with resumeCollection.
const startCollected = "GOGC=off"

func resumeCollection() {
	if os.Getenv("GOGC") == "off" {
		os.Unsetenv("GOGC")
		debug.SetGCPercent(100)
	}
}

// TerminalMain is hc's persistent child. It launches exactly the prepared
// sandbox; neither hc nor its attachment gets an unconfined agent command.
func TerminalMain() bool {
	if len(os.Args) != 3 || os.Args[1] != "_terminal" {
		return false
	}
	resumeCollection()
	data, err := os.ReadFile(os.Args[2])
	if err == nil {
		err = os.Remove(os.Args[2])
	}
	var profile sandboxProfile
	if err == nil {
		err = json.Unmarshal(data, &profile)
	}
	if err == nil {
		command, cleanup, startErr := sandboxCommand(profile)
		err = startErr
		if err == nil {
			// Stay in hc's foreground process group so the agent can read
			// its controlling terminal and receive resizes. The wrapper must
			// not die on the agent's first Ctrl-C.
			command.SysProcAttr.Setpgid = false
			interrupts := make(chan os.Signal, 8)
			signal.Notify(interrupts, os.Interrupt, syscall.SIGQUIT, syscall.SIGTSTP)
			command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
			err = command.Run()
			signal.Stop(interrupts)
			cleanup()
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Fenbase terminal could not run:", err)
		os.Exit(1)
	}
	os.Exit(0)
	return true
}

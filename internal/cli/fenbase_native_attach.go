package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agentcmd"
	"fennec/internal/fenbaselink"
	"fennec/internal/launcher"
	"fennec/internal/terminalstate"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// The UI runs locally; its app-server protocol travels over the existing
// authenticated Fenbase connection. Closing the UI closes only its attachment.
func fenbaseNativeAttach(ctx context.Context, link *fenbaselink.Link, home, contextName, session string, input io.Reader, output io.Writer) error {
	var runtime struct {
		Loaded bool `json:"loaded"`
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err := link.Call(callCtx, "session.tui.prepare", session, nil, nil)
	if err == nil {
		err = link.Call(callCtx, "session.runtime", session, nil, &runtime)
	}
	if err == nil && !runtime.Loaded {
		err = link.Call(callCtx, "session.start", session, nil, nil)
	}
	if err == nil {
		err = link.WaitReady(callCtx, session)
	}
	cancel()
	if err != nil {
		return err
	}
	// Freeze the authenticated transport for this attachment. An uncertain
	// native write is never replayed on a replacement connection.
	client, err := link.Wait(ctx)
	if err != nil {
		return err
	}
	var opened struct {
		Attachment string `json:"attachment"`
		Thread     string `json:"thread_id"`
		Agent      string `json:"agent"`
		UI         string `json:"ui"`
	}
	callCtx, cancel = context.WithTimeout(ctx, 30*time.Second)
	err = client.Call(callCtx, "session.tui.open", session, nil, &opened)
	cancel()
	if err != nil {
		return fmt.Errorf("native TUI attach: %w", err)
	}
	defer func() {
		closeCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		client.Call(closeCtx, "session.tui.close", session, map[string]string{"attachment": opened.Attachment}, nil)
	}()
	if opened.UI == "terminal" {
		return fenbaseTerminalAttach(ctx, client, session, opened.Attachment, input, output)
	}
	if opened.Agent != "codex" && opened.Agent != "codex-desktop" {
		return errors.New("this agent has no local native app-server UI adapter")
	}
	resolved, err := resolveFenbaseCodex(home)
	if err != nil {
		return err
	}
	directory, err := os.MkdirTemp("", "fenbase-ui-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(directory)
	socket := filepath.Join(directory, "ui.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer listener.Close()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var once sync.Once
	failures := make(chan error, 1)
	fail := func(err error) { once.Do(func() { failures <- err; stop() }) }
	var clients sync.WaitGroup
	var accepted sync.Once
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second}
	server.Handler = http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		allow := false
		accepted.Do(func() { allow = true })
		if !allow {
			http.Error(writer, "already attached", http.StatusConflict)
			return
		}
		upgrader := websocket.Upgrader{}
		frontend, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			fail(err)
			return
		}
		clients.Add(1)
		defer clients.Done()
		defer frontend.Close()
		frontend.SetReadLimit(1 << 20)
		go func() { <-ctx.Done(); frontend.Close() }()
		var write sync.Mutex
		send := func(data []byte) error {
			write.Lock()
			defer write.Unlock()
			frontend.SetWriteDeadline(time.Now().Add(10 * time.Second))
			return frontend.WriteMessage(websocket.TextMessage, data)
		}
		go func() {
			for {
				var response struct {
					Message json.RawMessage `json:"message"`
				}
				err := client.Call(ctx, "session.tui.read", session, map[string]string{"attachment": opened.Attachment}, &response)
				if err != nil {
					if ctx.Err() == nil {
						fail(err)
					}
					return
				}
				if len(response.Message) > 0 {
					if err := send(response.Message); err != nil {
						return
					}
				}
			}
		}()
		for {
			_, data, err := frontend.ReadMessage()
			if err != nil {
				return
			}
			callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err = client.Call(callCtx, "session.tui.write", session, map[string]any{"attachment": opened.Attachment, "message": json.RawMessage(data)}, nil)
			cancel()
			if err != nil {
				var message struct {
					ID json.RawMessage `json:"id"`
				}
				json.Unmarshal(data, &message)
				if len(message.ID) > 0 {
					response, _ := json.Marshal(map[string]any{"id": message.ID, "error": map[string]any{"code": -32000, "message": err.Error()}})
					if send(response) != nil {
						return
					}
				} else {
					fail(err)
					return
				}
			}
		}
	})
	go server.Serve(listener)
	defer func() { stop(); server.Close(); clients.Wait() }()
	args := append(agentcmd.NoUpdateArguments("codex"), "--remote", "unix://"+socket, "resume", opened.Thread)
	command := fenbaseCodexCommand(ctx, resolved, args)
	reconnect := fenbaseReconnectCommand(contextName, session)
	err = runFenbaseCodexCommand(ctx, command, input, output, socket, opened.Thread, reconnect)
	select {
	case failure := <-failures:
		return fmt.Errorf("native attachment disconnected (the cloud session is retained): %w", failure)
	default:
		return err
	}
}

func resolveFenbaseCodex(home string) (launcher.Resolved, error) {
	self, err := os.Executable()
	if err != nil {
		return launcher.Resolved{}, err
	}
	resolved, err := launcher.ResolveOriginalFallback(launcher.CallerExecLocal, "codex", home, filepath.Join(home, ".local/share/fennec/shims"), self)
	if err != nil {
		return launcher.Resolved{}, fmt.Errorf("local Codex is required for its native TUI: %w", err)
	}
	return resolved, nil
}

// fenbaseCodexCommand runs the local Codex UI. An npm installation's entry is
// a Node script whose only work is to find the native executable of its
// platform package and replace itself with it; starting Node for that takes
// about 90 ms on the user's Mac (FEN-1395). The executable is started directly
// with the environment the script would give it; any other installation, or
// one this cannot read, runs through its own entry as before.
func fenbaseCodexCommand(ctx context.Context, resolved launcher.Resolved, args []string) *exec.Cmd {
	environment := resolved.Env(os.Environ())
	binary, root := codexNativeExecutable(resolved.Original)
	if binary == "" {
		command := exec.CommandContext(ctx, resolved.Original, args...)
		command.Env = environment
		return command
	}
	kept := environment[:0:0]
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "CODEX_MANAGED_PACKAGE_ROOT", "CODEX_MANAGED_BY_NPM", "CODEX_MANAGED_BY_BUN", "CODEX_MANAGED_BY_PNPM", "CODEX_MANAGED_BY_VITE_PLUS":
		default:
			kept = append(kept, entry)
		}
	}
	command := exec.CommandContext(ctx, binary, args...)
	command.Env = append(kept, "CODEX_MANAGED_PACKAGE_ROOT="+root, "CODEX_MANAGED_BY_NPM=1")
	return command
}

// codexNativeExecutable returns the native executable behind an npm Codex
// entry and the package root, or "" when the entry is not one or the
// executable is not found exactly once.
func codexNativeExecutable(entry string) (string, string) {
	path, err := filepath.EvalSymlinks(entry)
	if err != nil || filepath.Base(path) != "codex.js" || filepath.Base(filepath.Dir(path)) != "bin" {
		return "", ""
	}
	root := filepath.Dir(filepath.Dir(path))
	// npm under Node's own prefix only: Bun, pnpm and Vite+ tell Codex so
	// through another variable, which the script works out from its location.
	if filepath.Base(root) != "codex" || filepath.Base(filepath.Dir(root)) != "@openai" || filepath.Base(filepath.Dir(filepath.Dir(root))) != "node_modules" ||
		strings.Contains(root, ".bun") || strings.Contains(root, "pnpm") || strings.Contains(root, "vite-plus") {
		return "", ""
	}
	platform := map[string]string{"darwin/arm64": "aarch64-apple-darwin", "darwin/amd64": "x86_64-apple-darwin", "linux/arm64": "aarch64-unknown-linux-musl", "linux/amd64": "x86_64-unknown-linux-musl"}[runtime.GOOS+"/"+runtime.GOARCH]
	if platform == "" {
		return "", ""
	}
	var found []string
	for _, pattern := range []string{
		filepath.Join(root, "node_modules", "@openai", "codex-*", "vendor", platform, "bin", "codex"),
		filepath.Join(filepath.Dir(root), "codex-*", "vendor", platform, "bin", "codex"),
		filepath.Join(root, "vendor", platform, "bin", "codex"),
	} {
		matches, _ := filepath.Glob(pattern)
		for _, match := range matches {
			if info, err := os.Stat(match); err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0 {
				found = append(found, match)
			}
		}
		if len(found) > 0 {
			break
		}
	}
	if len(found) != 1 {
		return "", ""
	}
	return found[0], root
}

// runFenbaseCodexUI runs the local Codex UI against a bridge socket the
// daemon serves for this session (FEN-1395). The daemon closes the
// attachment when the UI disconnects.
func runFenbaseCodexUI(ctx context.Context, home, contextName, session, socket, thread string, input io.Reader, output io.Writer) error {
	resolved, err := resolveFenbaseCodex(home)
	if err != nil {
		return err
	}
	args := append(agentcmd.NoUpdateArguments("codex"), "--remote", "unix://"+socket, "resume", thread)
	command := fenbaseCodexCommand(ctx, resolved, args)
	return runFenbaseCodexCommand(ctx, command, input, output, socket, thread, fenbaseReconnectCommand(contextName, session))
}

func fenbaseReconnectCommand(contextName, session string) string {
	if contextName != "" {
		return fmt.Sprintf("fen fenbase attach --context %s %s", contextName, session)
	}
	return fmt.Sprintf("fen fenbase attach %s", session)
}

func runFenbaseCodexCommand(ctx context.Context, command *exec.Cmd, input io.Reader, output io.Writer, socket, thread, reconnect string) error {
	outReplacer := codexReconnectReplacer(output, socket, thread, reconnect)
	if terminalInput, ok := input.(*os.File); ok && term.IsTerminal(int(terminalInput.Fd())) {
		return runFenbaseCodexPTY(ctx, command, terminalInput, output, outReplacer)
	}
	errReplacer := codexReconnectReplacer(os.Stderr, socket, thread, reconnect)
	command.Stdin = input
	command.Stdout = outReplacer
	command.Stderr = errReplacer
	err := command.Run()
	_ = outReplacer.Flush()
	_ = errReplacer.Flush()
	return err
}

func runFenbaseCodexPTY(ctx context.Context, command *exec.Cmd, input *os.File, output io.Writer, filtered *streamReplacer) error {
	state, err := term.MakeRaw(int(input.Fd()))
	if err != nil {
		return err
	}
	defer terminalstate.Restore(input, output, state)
	size, err := pty.GetsizeFull(input)
	if err != nil {
		size = &pty.Winsize{Rows: 40, Cols: 120}
	}
	master, err := pty.StartWithSize(command, size)
	if err != nil {
		return err
	}
	defer master.Close()
	local, cancel := context.WithCancel(ctx)
	defer cancel()
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	defer signal.Stop(resized)

	done := make(chan struct{})
	go func() {
		defer close(done)
		buffer := make([]byte, 16384)
		for local.Err() == nil {
			select {
			case <-resized:
				if nextSize, e := pty.GetsizeFull(input); e == nil {
					_ = pty.Setsize(master, nextSize)
				}
			default:
			}
			events := []unix.PollFd{{Fd: int32(input.Fd()), Events: unix.POLLIN}}
			_, err := unix.Poll(events, 100)
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			if err != nil {
				return
			}
			if events[0].Revents == 0 {
				continue
			}
			n, err := unix.Read(int(input.Fd()), buffer)
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			if n <= 0 || err != nil {
				if command.Process != nil {
					_ = command.Process.Signal(syscall.SIGTERM)
				}
				return
			}
			if _, err := master.Write(buffer[:n]); err != nil {
				return
			}
		}
	}()

	_, copyErr := io.Copy(filtered, master)
	flushErr := filtered.Flush()
	cancel()
	<-done
	waitErr := command.Wait()
	if waitErr != nil {
		return waitErr
	}
	if copyErr != nil && !errors.Is(copyErr, syscall.EIO) && !errors.Is(copyErr, os.ErrClosed) {
		return copyErr
	}
	return flushErr
}

type streamReplacement struct {
	old []byte
	new []byte
}

type streamReplacer struct {
	target  io.Writer
	rules   []streamReplacement
	pending []byte
}

func codexReconnectReplacer(output io.Writer, socket, thread, replacement string) *streamReplacer {
	remote := "unix://" + socket
	return newStreamReplacer(output,
		streamReplacement{old: []byte("codex --remote " + remote + " resume " + thread), new: []byte(replacement)},
		streamReplacement{old: []byte("codex --remote '" + remote + "' resume " + thread), new: []byte(replacement)},
		streamReplacement{old: []byte(`codex --remote "` + remote + `" resume ` + thread), new: []byte(replacement)},
		streamReplacement{old: []byte("codex --remote " + remote + " resume '" + thread + "'"), new: []byte(replacement)},
		streamReplacement{old: []byte(`codex --remote ` + remote + ` resume "` + thread + `"`), new: []byte(replacement)},
	)
}

func newStreamReplacer(target io.Writer, rules ...streamReplacement) *streamReplacer {
	filtered := make([]streamReplacement, 0, len(rules))
	for _, rule := range rules {
		if len(rule.old) > 0 {
			filtered = append(filtered, rule)
		}
	}
	return &streamReplacer{target: target, rules: filtered}
}

func (r *streamReplacer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(r.rules) == 0 {
		return r.target.Write(p)
	}
	// Fast path: nothing buffered and no rule can start in this chunk.
	if len(r.pending) == 0 && !r.containsRuleStart(p) {
		return r.target.Write(p)
	}
	data := append(r.pending, p...)
	r.pending = nil
	var out []byte
	i := 0
	for i < len(data) {
		matched := false
		for _, rule := range r.rules {
			if bytes.HasPrefix(data[i:], rule.old) {
				out = append(out, rule.new...)
				i += len(rule.old)
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		if r.isRulePrefix(data[i:]) {
			r.pending = append(r.pending[:0], data[i:]...)
			break
		}
		out = append(out, data[i])
		i++
	}
	if len(out) > 0 {
		if _, err := r.target.Write(out); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (r *streamReplacer) Flush() error {
	if len(r.pending) == 0 {
		return nil
	}
	pending := r.pending
	r.pending = nil
	_, err := r.target.Write(pending)
	return err
}

func (r *streamReplacer) containsRuleStart(p []byte) bool {
	for _, rule := range r.rules {
		if bytes.IndexByte(p, rule.old[0]) >= 0 {
			return true
		}
	}
	return false
}

func (r *streamReplacer) isRulePrefix(suffix []byte) bool {
	for _, rule := range r.rules {
		if len(suffix) < len(rule.old) && bytes.HasPrefix(rule.old, suffix) {
			return true
		}
	}
	return false
}

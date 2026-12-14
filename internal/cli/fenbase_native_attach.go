package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agentcmd"
	"fennec/internal/fenbaselink"
	"fennec/internal/launcher"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// The UI runs locally; its app-server protocol travels over the existing
// authenticated Fenbase connection. Closing the UI closes only its attachment.
func fenbaseNativeAttach(ctx context.Context, link *fenbaselink.Link, home, session string, input io.Reader, output io.Writer) error {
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
	self, err := os.Executable()
	if err != nil {
		return err
	}
	resolved, err := launcher.ResolveOriginalFallback(launcher.CallerExecLocal, "codex", home, filepath.Join(home, ".local/share/fennec/shims"), self)
	if err != nil {
		return fmt.Errorf("local Codex is required for its native TUI: %w", err)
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
	command := exec.CommandContext(ctx, resolved.Original, args...)
	command.Env = resolved.Env(os.Environ())
	command.Stdin, command.Stdout, command.Stderr = input, output, os.Stderr
	err = command.Run()
	select {
	case failure := <-failures:
		return fmt.Errorf("native attachment disconnected (the cloud session is retained): %w", failure)
	default:
		return err
	}
}

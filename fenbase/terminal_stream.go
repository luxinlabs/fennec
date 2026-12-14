package fenbase

import (
	"context"
	"errors"
	"fennec/internal/agent"
	cloudruntime "fennec/internal/runtime"
	"fennec/internal/sessionid"
	"fennec/internal/terminalstream"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Sessions people work in are started, viewed and stopped through Fennec's
// terminal stream (internal/terminalstream), the same server a Fennec cloud
// computer runs as `fennec-terminal serve`, and the same viewer on the Mac
// (FEN-1395). Fenbase adds what a shared server needs and a single-user cloud
// computer does not: the stream travels as binary messages of the connection
// that already authenticated its user and workspace, and the agent is started
// inside that session's sandbox with that workspace's credentials.

// linkStream carries a byte stream as binary messages beside the link's JSON
// messages. Either end reads what the other wrote, in order.
type linkStream struct {
	conn   *websocket.Conn
	write  *sync.Mutex
	reader *io.PipeReader
	feed   *io.PipeWriter
}

func newLinkStream(conn *websocket.Conn, write *sync.Mutex) *linkStream {
	reader, feed := io.Pipe()
	return &linkStream{conn: conn, write: write, reader: reader, feed: feed}
}

func (stream *linkStream) Read(data []byte) (int, error) { return stream.reader.Read(data) }

func (stream *linkStream) Write(data []byte) (int, error) {
	stream.write.Lock()
	defer stream.write.Unlock()
	stream.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	// Terminal output is already packed by the stream; compressing it again
	// only costs time.
	stream.conn.EnableWriteCompression(false)
	err := stream.conn.WriteMessage(websocket.BinaryMessage, data)
	stream.conn.EnableWriteCompression(true)
	if err != nil {
		return 0, err
	}
	return len(data), nil
}

// Close ends the stream for both directions; the connection stays.
func (stream *linkStream) Close() error {
	stream.feed.Close()
	return stream.reader.Close()
}

// readLinkMessage reads one message of the link and says whether it is a
// binary one, which belongs to the terminal stream.
func readLinkMessage(conn *websocket.Conn) (bool, []byte, error) {
	kind, reader, err := conn.NextReader()
	if err != nil {
		return false, nil, err
	}
	limited := &io.LimitedReader{R: reader, N: linkMessageLimit + 1}
	data, err := io.ReadAll(limited)
	if err != nil {
		return false, nil, err
	}
	if limited.N <= 0 {
		return false, nil, websocket.ErrReadLimit
	}
	return kind == websocket.BinaryMessage, data, nil
}

// terminalInput hands a binary message to the connection's terminal stream
// server, which starts with the first one and lives as long as the connection.
func (server *Server) terminalInput(connection *peer, data []byte) error {
	connection.mu.Lock()
	stream := connection.terminals
	if stream == nil {
		stream = newLinkStream(connection.conn, &connection.write)
		connection.terminals = stream
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			select {
			case <-connection.done:
			case <-ctx.Done():
			}
			cancel()
			stream.Close()
		}()
		go func() {
			defer cancel()
			server.serveTerminals(ctx, connection, stream)
			// A stream server that ended cannot be told from one that is
			// slow; the client opens a new connection.
			connection.conn.Close()
		}()
	}
	connection.mu.Unlock()
	if len(data) == 0 {
		return nil
	}
	_, err := stream.feed.Write(data)
	return err
}

func (server *Server) serveTerminals(ctx context.Context, connection *peer, stream *linkStream) {
	call := func(operation, session string, input any) (any, error) {
		return server.dispatch(connection, Message{Version: 1, ID: "terminal-stream", Type: operation, Session: session, Workspace: connection.workspace, Data: payload(input)})
	}
	// The session's terminal, started when it is not running: a session that
	// was stopped resumes its conversation, as attaching to it always did.
	running := func(id string) (cloudruntime.LocalTerminal, *exec.Cmd, error) {
		address := func() string {
			server.mu.Lock()
			defer server.mu.Unlock()
			if host := server.hosts[id]; host != nil && host.terminal != nil {
				return host.terminal.address
			}
			return ""
		}
		found := address()
		if found == "" {
			session, exists := server.Store.Snapshot().Sessions[id]
			if !exists || session.Workspace != connection.workspace {
				return cloudruntime.LocalTerminal{}, nil, cloudruntime.SessionReferenceError{Code: "session_unavailable", Message: "This session is no longer available."}
			}
			if err := server.prepareTerminalUI(connection, session); err != nil {
				return cloudruntime.LocalTerminal{}, nil, err
			}
			if _, err := call("session.start", id, nil); err != nil {
				return cloudruntime.LocalTerminal{}, nil, err
			}
			if found = address(); found == "" {
				return cloudruntime.LocalTerminal{}, nil, errors.New("this session has no terminal")
			}
		}
		session := server.Store.Snapshot().Sessions[id]
		command, err := terminalAttachCommand(found, id)
		return cloudruntime.LocalTerminal{ID: id, Agent: session.Harness, Address: found, State: "live"}, command, err
	}
	start := func(_ context.Context, launch cloudruntime.LocalLaunch) (cloudruntime.LocalTerminal, *exec.Cmd, error) {
		if err := launch.Validate(); err != nil {
			return cloudruntime.LocalTerminal{}, nil, err
		}
		created, err := call("session.create", "", map[string]any{"harness": launch.Agent, "native_ui": true, "terminal_ui": true, "request_id": launch.ID, "wanted_id": launch.ID})
		if err != nil {
			return cloudruntime.LocalTerminal{}, nil, err
		}
		session, ok := created.(Session)
		if !ok || session.ID != launch.ID {
			return cloudruntime.LocalTerminal{}, nil, errors.New("session identity belongs to another launch")
		}
		terminal, command, err := running(session.ID)
		if err == nil && launch.Prompt != "" {
			_, err = call("session.send", session.ID, map[string]string{"text": launch.Prompt, "operation_id": launch.ID})
		}
		return terminal, command, err
	}
	attach := func(_ context.Context, reference cloudruntime.LocalTerminal) (cloudruntime.LocalTerminal, *exec.Cmd, error) {
		if !sessionid.Valid(reference.ID) {
			return cloudruntime.LocalTerminal{}, nil, errors.New("invalid terminal identity")
		}
		return running(reference.ID)
	}
	stop := func(_ context.Context, reference cloudruntime.LocalTerminal) (cloudruntime.LocalTerminal, error) {
		if !sessionid.Valid(reference.ID) {
			return cloudruntime.LocalTerminal{}, errors.New("invalid terminal identity")
		}
		if _, err := call("session.stop", reference.ID, nil); err != nil {
			return cloudruntime.LocalTerminal{}, err
		}
		reference.State = "finished"
		return reference, nil
	}
	terminalstream.ServeWithOperations(ctx, stream, stream, start, attach, stop, nil)
}

// prepareTerminalUI makes a session one whose agent runs its own terminal UI.
// A session started without one (a headless run, or Codex behind its
// app-server) is stopped first, unless a turn is running in it; its
// conversation resumes in the terminal.
func (server *Server) prepareTerminalUI(connection *peer, session Session) error {
	if session.NativeUI && (session.TerminalUI || agent.ConfigID(session.Harness) != "codex") {
		return nil
	}
	lock := server.workspaceLock("native-ui/" + session.ID)
	lock.Lock()
	defer lock.Unlock()
	server.mu.Lock()
	host := server.hosts[session.ID]
	server.mu.Unlock()
	if host != nil && host.currentTurn() != "" {
		return errors.New("this session is finishing a turn; attach again when it completes")
	}
	if err := server.Store.Update(func(state *State) error {
		item := state.Sessions[session.ID]
		item.NativeUI, item.TerminalUI = true, true
		state.Sessions[session.ID] = item
		return nil
	}); err != nil {
		return err
	}
	if host != nil {
		host.Stop()
		timer := time.NewTimer(30 * time.Second)
		defer timer.Stop()
		select {
		case <-host.done:
		case <-connection.done:
			return io.EOF
		case <-timer.C:
			return errors.New("waiting for the previous runtime to stop; attach again")
		}
	}
	return nil
}

// terminalCoreHome is a home folder whose only content is where Fennec's
// runtime looks for the terminal core: .local/bin/herdr-core, here a link to
// the hc beside the server.
func terminalCoreHome() (string, string, error) {
	executable, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	home := filepath.Join(filepath.Dir(executable), "terminal-core")
	link := filepath.Join(home, ".local", "bin", "herdr-core")
	if target, err := os.Readlink(link); err == nil && target == filepath.Join(filepath.Dir(executable), "hc") {
		return home, executable, nil
	}
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		return "", "", err
	}
	os.Remove(link)
	if err := os.Symlink(filepath.Join(filepath.Dir(executable), "hc"), link); err != nil && !os.IsExist(err) {
		return "", "", err
	}
	return home, executable, nil
}

// terminalAttachCommand is the viewer of one terminal: Fennec's attach, which
// follows the terminal across a core restart and replays one that finished.
func terminalAttachCommand(address, id string) (*exec.Cmd, error) {
	_, executable, err := terminalCoreHome()
	if err != nil {
		return nil, err
	}
	command := exec.Command(executable, "_attach", address, id)
	command.Env = append(os.Environ(), "FENNEC_STREAM_MANAGED=1")
	return command, nil
}

// AttachMain runs `fenbase _attach ADDRESS SESSION` for the stream server.
func AttachMain() bool {
	if len(os.Args) != 4 || os.Args[1] != "_attach" {
		return false
	}
	home, _, err := terminalCoreHome()
	if err != nil {
		fmt.Fprintln(os.Stderr, "fenbase:", err)
		os.Exit(1)
	}
	os.Unsetenv("HC_TERMINAL_ID")
	os.Setenv("HC_SESSION", terminalCoreSession())
	code, err := cloudruntime.NewLocalRuntime(home).Attach(context.Background(), os.Args[2], os.Args[3], os.Stdin, os.Stdout, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fenbase:", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
	return true
}

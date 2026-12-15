package fenbase

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"fennec/internal/cloudops"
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
	// Launch/resume may start a process. Attaching to an existing native
	// terminal must never do so: Desktop retries an ended viewer before its
	// next listing arrives, including after the agent's own /exit.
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
		var stages map[string]float64
		if found == "" {
			began := time.Now()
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
			// Where the start went, for whoever measures a launch.
			stages = map[string]float64{"start": float64(time.Since(began).Microseconds()) / 1000}
			server.mu.Lock()
			if host := server.hosts[id]; host != nil {
				for stage, value := range host.startStages {
					stages[stage] = value
				}
			}
			server.mu.Unlock()
		}
		session := server.Store.Snapshot().Sessions[id]
		command, err := terminalAttachCommand(found, id)
		return cloudruntime.LocalTerminal{ID: id, Agent: session.Harness, Address: found, State: "live", Timings: stages}, command, err
	}
	start := func(_ context.Context, launch cloudruntime.LocalLaunch) (cloudruntime.LocalTerminal, *exec.Cmd, error) {
		if err := launch.Validate(); err != nil {
			return cloudruntime.LocalTerminal{}, nil, err
		}
		began := time.Now()
		created, err := call("session.create", "", map[string]any{"harness": launch.Agent, "native_ui": true, "terminal_ui": true, "request_id": launch.ID, "wanted_id": launch.ID})
		if err != nil {
			return cloudruntime.LocalTerminal{}, nil, err
		}
		createdIn := float64(time.Since(began).Microseconds()) / 1000
		session, ok := created.(Session)
		if !ok || session.ID != launch.ID {
			return cloudruntime.LocalTerminal{}, nil, errors.New("session identity belongs to another launch")
		}
		terminal, command, err := running(session.ID)
		if terminal.Timings != nil {
			terminal.Timings["create"] = createdIn
		}
		if err == nil && launch.Prompt != "" {
			_, err = call("session.send", session.ID, map[string]string{"text": launch.Prompt, "operation_id": launch.ID})
		}
		return terminal, command, err
	}
	// A launch operation creates and starts a session without a viewer, as
	// the launch operation of a Fennec cloud computer does. The viewer's
	// attach frame is usually on its way already (FEN-1395): it waits for
	// the launch on this connection instead of finding no session.
	var launchMu sync.Mutex
	launching := map[string]chan struct{}{}
	launchFailed := map[string]error{}
	operate := func(ctx context.Context, operation cloudops.Operation) (json.RawMessage, error) {
		if operation.Kind != "launch" || operation.Launch == nil {
			return nil, errors.New("this server does not run that operation")
		}
		id := operation.Launch.ID
		done := make(chan struct{})
		launchMu.Lock()
		launching[id] = done
		launchMu.Unlock()
		terminal, _, err := start(ctx, *operation.Launch)
		launchMu.Lock()
		delete(launching, id)
		if err != nil {
			launchFailed[id] = err
		}
		launchMu.Unlock()
		close(done)
		if err != nil {
			return nil, err
		}
		return json.Marshal(terminal)
	}
	attach := func(ctx context.Context, reference cloudruntime.LocalTerminal) (cloudruntime.LocalTerminal, *exec.Cmd, error) {
		if !sessionid.Valid(reference.ID) {
			return cloudruntime.LocalTerminal{}, nil, errors.New("invalid terminal identity")
		}
		if reference.Labels[terminalLaunchLabel] != "" {
			// The launch was sent first on this ordered stream; allow for
			// its handler not having begun.
			deadline := time.Now().Add(2 * time.Second)
			for {
				launchMu.Lock()
				wait, failed := launching[reference.ID], launchFailed[reference.ID]
				launchMu.Unlock()
				if failed != nil {
					return cloudruntime.LocalTerminal{}, nil, failed
				}
				if wait != nil {
					select {
					case <-wait:
					case <-ctx.Done():
						return cloudruntime.LocalTerminal{}, nil, ctx.Err()
					}
					continue
				}
				if _, exists := server.Store.Snapshot().Sessions[reference.ID]; exists || time.Now().After(deadline) {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		session, exists := server.Store.Snapshot().Sessions[reference.ID]
		if !exists || session.Workspace != connection.workspace {
			return cloudruntime.LocalTerminal{}, nil, cloudruntime.SessionReferenceError{Code: "session_unavailable", Message: "This session is no longer available."}
		}
		if _, err := server.authorize(connection, session.Workspace); err != nil {
			return cloudruntime.LocalTerminal{}, nil, err
		}
		if !session.TerminalUI {
			// Migrate an old protocol-only session to its native terminal.
			return running(reference.ID)
		}
		terminal, err := server.sessionTerminal(ctx, session)
		if err != nil {
			return cloudruntime.LocalTerminal{}, nil, err
		}
		command, err := terminalAttachCommand(terminal.Address, session.ID)
		return terminal, command, err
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
	terminalstream.ServeWithOperations(ctx, stream, stream, start, attach, stop, operate)
}

// sessionTerminal resolves the most recent native instance, including one
// that finished. LocalRuntime.Attach then replays it exactly as on Fennec;
// session.start remains the explicit way to resume the saved conversation.
func (server *Server) sessionTerminal(ctx context.Context, session Session) (cloudruntime.LocalTerminal, error) {
	server.mu.Lock()
	host := server.hosts[session.ID]
	address := ""
	if host != nil && host.terminal != nil {
		address = host.terminal.address
	}
	server.mu.Unlock()
	if address != "" {
		raw, err := server.terminalCore.call(ctx, "terminal.get", map[string]any{"terminal": address})
		if err != nil {
			return cloudruntime.LocalTerminal{}, err
		}
		var terminal cloudruntime.LocalTerminal
		if err := json.Unmarshal(raw, &terminal); err != nil {
			return terminal, err
		}
		if terminal.Labels["fennec.session"] != session.ID || terminal.Labels["fennec.workspace"] != session.Workspace {
			return terminal, errors.New("terminal identity does not match the session")
		}
		terminal.ID, terminal.Agent = session.ID, session.Harness
		return terminal, nil
	}
	raw, err := server.terminalCore.call(ctx, "terminal.list", map[string]any{"all": true})
	if err != nil {
		return cloudruntime.LocalTerminal{}, err
	}
	var listing struct {
		Terminals []struct {
			cloudruntime.LocalTerminal
			CreatedMS int64 `json:"created_ms"`
		} `json:"terminals"`
	}
	if err := json.Unmarshal(raw, &listing); err != nil {
		return cloudruntime.LocalTerminal{}, err
	}
	var terminal cloudruntime.LocalTerminal
	var newest int64
	for _, row := range listing.Terminals {
		if row.Labels["fennec.session"] == session.ID && row.Labels["fennec.workspace"] == session.Workspace && row.CreatedMS >= newest {
			terminal, newest = row.LocalTerminal, row.CreatedMS
		}
	}
	if terminal.Address == "" {
		return terminal, cloudruntime.SessionReferenceError{Code: "session_unavailable", Message: "This session's terminal is no longer available. Its saved conversation can be resumed."}
	}
	terminal.ID, terminal.Agent = session.ID, session.Harness
	return terminal, nil
}

// terminalLaunchLabel marks an attach to a session whose launch operation the
// same client sent just before it.
const terminalLaunchLabel = "fenbase.launch"

// terminalLaunchCapability says the stream server runs launch operations.
const terminalLaunchCapability = "terminal_launch_v1"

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
	command.Env = append(os.Environ(), "FENNEC_STREAM_MANAGED=1", startCollected)
	return command, nil
}

// AttachMain runs `fenbase _attach ADDRESS SESSION` for the stream server.
func AttachMain() bool {
	if len(os.Args) != 4 || os.Args[1] != "_attach" {
		return false
	}
	resumeCollection()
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

package fenbase

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/gorilla/websocket"
)

// nativeSocketStream adapts the supervisor's existing newline JSON transport
// to app-server WebSockets. The supervisor keeps observing the same thread.
type nativeSocketStream struct {
	conn    *websocket.Conn
	pending *bytes.Reader
}

func dialNativeSocket(path string, pid int, wait time.Duration) (*nativeSocketStream, error) {
	deadline := time.Now().Add(wait)
	dialer := websocket.Dialer{HandshakeTimeout: time.Second, NetDial: func(_, _ string) (net.Conn, error) {
		return net.DialTimeout("unix", nativeSocketPath(path, pid), time.Second)
	}}
	for {
		conn, _, err := dialer.Dial("ws://localhost/", nil)
		if err == nil {
			conn.SetReadLimit(8 << 20)
			return &nativeSocketStream{conn: conn}, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("native app-server socket is unavailable")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Codex advertises a symlink into its fixed /tmp/codex-daemon-0 directory.
// That directory is inside this process's private mount namespace, not the
// server's /tmp. Resolve only this reserved alias through the live sandbox
// process; do not expose host temporary files or share socket directories.
func nativeSocketPath(path string, pid int) string {
	target, err := os.Readlink(path)
	if err == nil && pid > 0 && filepath.Dir(target) == "/tmp/codex-daemon-0" {
		return filepath.Join("/proc", strconv.Itoa(pid), "root", target)
	}
	return path
}
func (stream *nativeSocketStream) Read(data []byte) (int, error) {
	if stream.pending == nil || stream.pending.Len() == 0 {
		_, message, err := stream.conn.ReadMessage()
		if err != nil {
			return 0, err
		}
		stream.pending = bytes.NewReader(append(message, '\n'))
	}
	return stream.pending.Read(data)
}
func (stream *nativeSocketStream) Write(data []byte) (int, error) {
	stream.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := stream.conn.WriteMessage(websocket.TextMessage, bytes.TrimSpace(data)); err != nil {
		return 0, err
	}
	return len(data), nil
}
func (stream *nativeSocketStream) Close() error { return stream.conn.Close() }

// ensureReady starts the session's runtime when it is not loaded and waits
// until it can accept a native client.
func (server *Server) ensureReady(connection *peer, session Session, wait time.Duration) (*Host, error) {
	if session.Location == "local" {
		return nil, errors.New("local_session: this session runs on " + session.Host + "; use it from that computer")
	}
	deadline := time.Now().Add(wait)
	started := false
	for {
		server.mu.Lock()
		host := server.hosts[session.ID]
		server.mu.Unlock()
		if host == nil {
			if started {
				return nil, errors.New("session runtime stopped before becoming ready")
			}
			if _, err := server.startHost(connection, session); err != nil && err.Error() != "session already running" {
				return nil, err
			}
			started = true
			continue
		}
		host.mu.Lock()
		ready := host.ready
		host.mu.Unlock()
		if ready {
			return host, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("session runtime did not become ready in time")
		}
		timer := time.NewTimer(5 * time.Millisecond)
		select {
		case <-host.done:
			timer.Stop()
			return nil, errors.New("session runtime stopped before becoming ready")
		case <-connection.done:
			timer.Stop()
			return nil, io.EOF
		case <-timer.C:
		}
	}
}

// app-server fans a resolved request out to all thread subscribers. Retire
// the supervisor's durable approval when a native UI supplies the answer.
func (host *Host) observeNativeResolution(message map[string]any) {
	if host.protocol != "codex" || message["method"] != "serverRequest/resolved" {
		return
	}
	params, _ := message["params"].(map[string]any)
	id := string(payload(params["requestId"]))
	host.mu.Lock()
	defer host.mu.Unlock()
	for key, approval := range host.approvals {
		if string(payload(approval.NativeID)) != id || approval.Request.State != "pending" {
			continue
		}
		approval.Request.State = "resolved"
		approval.Request.Decision = "native_ui"
		if _, err := host.server.Store.AppendEvent(host.session, "request.resolved", approval.Request); err == nil {
			host.approvals[key] = approval
		}
	}
}

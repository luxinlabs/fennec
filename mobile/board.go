package fennecmobile

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"time"

	"fennec/internal/board"
	"fennec/internal/boardwire"
	"fennec/internal/pasteimage"
	"fennec/internal/terminalstream"

	"golang.org/x/crypto/ssh"
)

// boardPath is what a board API path may contain: /v1/ and then ids,
// numbers and query characters. It goes into a shell command, so nothing
// that a shell would read specially is let through.
var boardPath = regexp.MustCompile(`^/v1/[A-Za-z0-9/_.?=&%-]*$`)

// requestList is a workspace's whole request list, a few hundred KB. It is read
// on its own SSH channel: the resident server paces bulk output for terminals
// that share the link, which took the list 2.3 s instead of 1.1 s (FEN-248).
var requestList = regexp.MustCompile(`^/v1/(?:workspaces|projects)/[A-Za-z0-9_-]+/requests(?:\?[A-Za-z0-9_=&%-]+)?$`)

// legacyBoardPath is a /v1/workspaces path under the name every cloud
// computer serves: /v1/projects. A fennec-terminal from before FEN-1133 has
// no /v1/workspaces routes.
func legacyBoardPath(path string) string {
	if path == "/v1/workspaces" || strings.HasPrefix(path, "/v1/workspaces/") || strings.HasPrefix(path, "/v1/workspaces?") {
		return "/v1/projects" + strings.TrimPrefix(path, "/v1/workspaces")
	}
	return path
}

// routeMissing reports a board-call the cloud computer had no route for: its
// 404 carries no message, while a workspace or request that is not there
// answers "404 not found". No handler ran, so the call can be made again.
func routeMissing(err error) bool {
	return err != nil && strings.HasSuffix(strings.TrimSpace(err.Error()), "board-call: 404")
}

// boardScript runs one board API call on the cloud computer, the way the
// desktop app does there (`fennec-terminal board-call`); the body, if any,
// goes on standard input.
func boardScript(method, path string) (string, error) {
	switch method {
	case "GET", "POST", "PATCH", "DELETE":
	default:
		return "", fmt.Errorf("board: unsupported method %q", method)
	}
	if !boardPath.MatchString(path) || strings.Contains(path, "..") {
		return "", fmt.Errorf("board: invalid path %q", path)
	}
	return "exec \"$HOME/.local/fennec/bin/fennec-terminal\" board-call " + method + " '" + path + "'\n", nil
}

func boardReadScript(path string) (string, error) {
	command, err := boardScript("GET", path)
	if err != nil {
		return "", err
	}
	command = "FENNEC_BOARD_WIRE=br1 " + strings.TrimSpace(command) + " | gzip -c"
	return "bash -o pipefail -c '" + strings.ReplaceAll(command, "'", "'\\''") + "'", nil
}

// Board makes one call to the board on the cloud computer and returns
// its JSON reply: workspaces, requests, threads
// (internal/board http.go has the API). Reads retry over a dropped link; changes never
// repeat a call whose outcome is unknown.
//
// The app asks for /v1/workspaces. A cloud computer whose fennec-terminal is
// from before FEN-1133 only has /v1/projects: the first call it has no route
// for is made again under that name, and so is every call after it.
func (s *Sessions) Board(method, path, body string) (out0 string, err error) {
	defer func() { err = boardError(classify(err)) }()
	if s.legacyBoard.Load() {
		return s.board(method, legacyBoardPath(path), body)
	}
	out, err := s.board(method, path, body)
	if legacy := legacyBoardPath(path); legacy != path && routeMissing(err) {
		s.legacyBoard.Store(true)
		return s.board(method, legacy, body)
	}
	return out, err
}

func (s *Sessions) board(method, path, body string) (string, error) {
	script := func(string) (string, error) { return boardScript(method, path) }
	if method == "GET" {
		var raw []byte
		var err error
		compressedScript := func(string) (string, error) { return boardReadScript(path) }
		if path != "/v1/workspaces" && path != "/v1/projects" && !requestList.MatchString(path) {
			raw, _, err = s.runRead(compressedScript)
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			raw, _, err = s.runOnContext(ctx, compressedScript, nil, true)
		}
		if err != nil {
			return "", err
		}
		reader, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return "", err
		}
		defer reader.Close()
		decoded, err := io.ReadAll(reader)
		if err != nil {
			return "", err
		}
		decoded, err = boardwire.Decode(decoded)
		return string(decoded), err
	}
	var input []byte
	if body != "" {
		input = []byte(body)
	}
	raw, _, err := s.runInput(script, input)
	return string(raw), err
}

// boardError drops the command's "board-call: 409" prefix, leaving the
// board's own message for the app to show.
func boardError(err error) error {
	if err == nil {
		return nil
	}
	message := strings.TrimPrefix(err.Error(), "board-call: ")
	if len(message) > 4 && message[3] == ' ' && strings.Trim(message[:3], "0123456789") == "" {
		message = message[4:]
	}
	if message == err.Error() {
		return err
	}
	return errors.New(message)
}

// UploadImage compresses a pasted image to WebP for a request or a
// reply and returns its board.Attachment as JSON, to send along with the
// message. Images are content-addressed, so uploading one twice is harmless.
func (s *Sessions) UploadImage(data []byte) (out0 string, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, _, err := s.connect(ctx)
	if err != nil {
		return "", err
	}
	transport, err := s.resident(ctx, client)
	if err != nil {
		return "", err
	}
	if transport.Supports(terminalstream.CapabilityBoardWebP) {
		data, err = pasteimage.Compress(data)
		if err != nil {
			return "", err
		}
	}
	attachment, err := board.NewAttachment(data)
	if err != nil {
		return "", errors.New("image")
	}
	wireAttachment := attachment
	wireAttachment.Thumbnail = ""
	for offset := int64(0); offset < attachment.Size; offset += board.AttachmentChunkBytes {
		end := min(offset+board.AttachmentChunkBytes, attachment.Size)
		chunk, err := json.Marshal(board.AttachmentChunk{Attachment: wireAttachment, Offset: offset, Data: data[offset:end]})
		if err != nil {
			return "", err
		}
		if _, err = s.Board("POST", "/v1/attachments/"+attachment.ID, string(chunk)); err != nil {
			return "", err
		}
	}
	out, err := json.Marshal(attachment)
	return string(out), err
}

// ImageData reads a stored image in full (for the full-screen viewer).
func (s *Sessions) ImageData(id string, size int64) ([]byte, error) {
	if size <= 0 || size > board.MaxImageBytes {
		return nil, errors.New("image")
	}
	data := make([]byte, 0, size)
	for int64(len(data)) < size {
		raw, err := s.Board("GET", fmt.Sprintf("/v1/attachments/%s/%d", id, len(data)), "")
		if err != nil {
			return nil, err
		}
		var chunk struct {
			Data string `json:"data"`
		}
		if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
			return nil, err
		}
		part, err := base64.StdEncoding.DecodeString(chunk.Data)
		if err != nil || len(part) == 0 || int64(len(data)+len(part)) > size {
			return nil, errors.New("image")
		}
		data = append(data, part...)
	}
	return data, nil
}

// BoardEvents receives what `fennec-terminal board-watch` pushes (FEN-60):
// one JSON event per call (internal/board watch.go has the kinds). Event
// may run on any goroutine; Closed is called once when the stream ends,
// with "" when it was closed on purpose.
type BoardEvents interface {
	Event(json string)
	Closed(message string)
}

// BoardWatch is an open board-watch stream on the cloud computer.
type BoardWatch struct {
	session *ssh.Session
	stdin   io.WriteCloser
	mu      sync.Mutex
	once    sync.Once
	closed  bool

	// The request list kept from earlier streams (FEN-248): lists and token
	// are the Sessions' cache and its account; workspace is the one followed
	// and listed whether the app has its whole list from this stream yet.
	lists     *boardLists
	token     string
	workspace string
	thread    int
	listed    bool
}

// WatchBoard opens a board-watch stream: the board pushes changes to the
// open workspace (and thread) instead of the app reading the board again and
// again. Say what to watch with Follow. A cloud computer whose
// fennec-terminal is older fails at once (Closed with a message); keep
// polling then.
func (s *Sessions) WatchBoard(out BoardEvents) (out0 *BoardWatch, err error) {
	defer func() { err = classify(err) }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, _, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	token := s.token
	s.mu.Unlock()
	session, err := client.NewSession()
	if err != nil {
		s.drop(client)
		if client, _, err = s.connect(ctx); err != nil {
			return nil, err
		}
		if session, err = client.NewSession(); err != nil {
			return nil, err
		}
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		session.Close()
		return nil, err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		session.Close()
		return nil, err
	}
	var stderr strings.Builder
	session.Stderr = &stderr
	if err := session.Start(`exec "$HOME/.local/fennec/bin/fennec-terminal" board-watch`); err != nil {
		session.Close()
		return nil, err
	}
	watch := &BoardWatch{session: session, stdin: stdin, lists: &s.lists, token: token}
	go func() {
		reader := bufio.NewReaderSize(stdout, 64<<10)
		for {
			line, err := reader.ReadBytes('\n')
			if line = bytes.TrimSpace(line); len(line) > 0 {
				out.Event(string(watch.received(line)))
			}
			if err != nil {
				break
			}
		}
		waitErr := session.Wait()
		watch.mu.Lock()
		closed := watch.closed
		watch.mu.Unlock()
		message := ""
		if !closed {
			if text := strings.TrimSpace(stderr.String()); text != "" {
				message = text
			} else if waitErr != nil {
				message = classify(waitErr).Error()
			} else {
				message = "board watch ended"
			}
		}
		out.Closed(message)
	}()
	return watch, nil
}

// Follow says what to watch: a workspace, and a thread in it (0 for none).
// board-watch names the workspace "project" on the wire.
func (w *BoardWatch) Follow(workspace string, thread int) error {
	sub := map[string]any{"project": workspace, "thread": thread}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errors.New("board watch closed")
	}
	w.thread = thread
	if workspace != w.workspace {
		// A new workspace on this stream: what the phone kept of it, so the
		// cloud sends only the changes (FEN-248).
		w.workspace, w.listed = workspace, false
		if have := w.lists.have(w.token, workspace); have != nil {
			sub["have"] = have
		}
	}
	return w.subscribe(sub)
}

// subscribe writes one subscription line; w.mu is held.
func (w *BoardWatch) subscribe(sub map[string]any) error {
	line, err := json.Marshal(sub)
	if err != nil {
		return err
	}
	_, err = w.stdin.Write(append(line, '\n'))
	return err
}

// received keeps the followed workspace's list up to date and returns the event
// for the app: a delta the app has no list for yet comes out as the whole
// list (boardLists.apply).
func (w *BoardWatch) received(line []byte) []byte {
	if !bytes.Contains(line, []byte(`"requests"`)) {
		return line
	}
	var event requestsEvent
	if json.Unmarshal(line, &event) != nil || event.Type != "requests" {
		return line
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if event.id() != w.workspace {
		return line // for a workspace followed before; the app drops it
	}
	whole, ok := w.lists.apply(w.token, event, !w.listed && !event.Reset)
	if !ok {
		// Not what was kept after all: ask for the whole list again and
		// let the app wait for it.
		if !w.closed {
			w.subscribe(map[string]any{"project": w.workspace, "thread": w.thread, "reset": true})
		}
		return []byte(`{"type":"ping"}`)
	}
	w.listed = true
	if whole != nil {
		return whole
	}
	return line
}

// Close ends the stream.
func (w *BoardWatch) Close() {
	w.once.Do(func() {
		w.mu.Lock()
		w.closed = true
		w.mu.Unlock()
		w.stdin.Close()
		w.session.Close()
	})
}

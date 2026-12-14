// Package fenbasetui carries a local native Codex UI's app-server protocol
// over an authenticated Fenbase connection (FEN-1384), and keeps the UI's
// startup from paying one network round trip per request (FEN-1395).
package fenbasetui

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/fenbase"
	"fennec/internal/launchprofile"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Caller is one authenticated Fenbase connection. A bridge never moves to
// another connection: an uncertain native write is not replayed.
type Caller interface {
	Call(ctx context.Context, operation, session string, input, output any) error
}

// Opened is the server's answer to opening a native attachment.
type Opened struct {
	Attachment string `json:"attachment"`
	Thread     string `json:"thread_id"`
	Agent      string `json:"agent"`
	UI         string `json:"ui"`
	// Ensured is set by a server that started the runtime itself and that
	// accepts batched reads and writes.
	Ensured       bool              `json:"ensured"`
	Preflight     []json.RawMessage `json:"preflight"`
	PreflightDone int               `json:"preflight_done"`
}

const (
	// unclaimedFor is how long a bridge opened ahead of its UI waits for it.
	unclaimedFor = 45 * time.Second
	// recordedFor is the part of a UI's life treated as its startup.
	recordedFor = 3 * time.Second
	writeBatch  = 64
)

// Bridge is one native attachment served to one local UI on a private Unix
// socket. It ends when the UI disconnects, the connection fails or Close runs.
type Bridge struct {
	Session string
	Thread  string
	Agent   string
	Socket  string

	caller    Caller
	directory string
	listener  net.Listener
	server    *http.Server
	ctx       context.Context
	cancel    context.CancelFunc
	batch     bool
	record    func(Startup)
	closed    sync.Once
	done      chan struct{}
	accepted  sync.Once
	connected chan struct{}

	mu         sync.Mutex
	attachment string
	replay     *replay
	failure    error

	// While the UI has not resumed its thread, what the app-server sends by
	// itself is held back: the server already ran the predicted startup, so
	// those messages are ahead of where the UI is.
	holdMu  sync.Mutex
	holding bool
	held    []json.RawMessage
}

// Serve starts a bridge for an attachment the server already opened. sent is
// the startup the server was asked to run ahead (the zero value when none);
// record receives the startup the UI really performed.
func Serve(parent context.Context, caller Caller, session string, opened Opened, sent Startup, record func(Startup)) (*Bridge, error) {
	if opened.Attachment == "" || opened.Thread == "" {
		return nil, errors.New("native attachment is incomplete")
	}
	directory, err := os.MkdirTemp("", "fenbase-ui-")
	if err != nil {
		return nil, err
	}
	socket := filepath.Join(directory, "ui.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		os.RemoveAll(directory)
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	bridge := &Bridge{
		Session: session, Thread: opened.Thread, Agent: opened.Agent, Socket: socket,
		caller: caller, directory: directory, listener: listener, ctx: ctx, cancel: cancel,
		batch: opened.Ensured, record: record, done: make(chan struct{}), connected: make(chan struct{}),
		attachment: opened.Attachment,
		replay:     newReplay(sent, opened),
	}
	bridge.holding = bridge.replay != nil && bridge.replay.predicts("thread/resume")
	bridge.server = &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(bridge.serve)}
	go bridge.server.Serve(listener)
	go func() {
		timer := time.NewTimer(unclaimedFor)
		defer timer.Stop()
		select {
		case <-ctx.Done():
		case <-bridge.connected:
			<-ctx.Done()
		case <-timer.C:
		}
		bridge.Close()
	}()
	return bridge, nil
}

// Done is closed once the bridge has ended and released its attachment.
func (bridge *Bridge) Done() <-chan struct{} { return bridge.done }

// Failure is the transport error that ended the bridge, if one did.
func (bridge *Bridge) Failure() error {
	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	return bridge.failure
}

// Close ends the bridge and closes its attachment on the server. The cloud
// session keeps running.
func (bridge *Bridge) Close() {
	bridge.closed.Do(func() {
		bridge.cancel()
		bridge.server.Close()
		bridge.listener.Close()
		bridge.mu.Lock()
		attachment := bridge.attachment
		bridge.mu.Unlock()
		ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		bridge.caller.Call(ctx, "session.tui.close", bridge.Session, map[string]string{"attachment": attachment}, nil)
		stop()
		os.RemoveAll(bridge.directory)
		close(bridge.done)
	})
}

func (bridge *Bridge) fail(err error) {
	bridge.mu.Lock()
	if bridge.failure == nil && bridge.ctx.Err() == nil {
		bridge.failure = err
	}
	bridge.mu.Unlock()
	bridge.cancel()
}

func (bridge *Bridge) currentAttachment() string {
	bridge.mu.Lock()
	defer bridge.mu.Unlock()
	return bridge.attachment
}

type outbound struct {
	data []byte
	id   json.RawMessage
}

func (bridge *Bridge) serve(writer http.ResponseWriter, request *http.Request) {
	allow := false
	bridge.accepted.Do(func() { allow = true })
	if !allow {
		http.Error(writer, "already attached", http.StatusConflict)
		return
	}
	upgrader := websocket.Upgrader{}
	frontend, err := upgrader.Upgrade(writer, request, nil)
	if err != nil {
		bridge.fail(err)
		return
	}
	close(bridge.connected)
	started := time.Now()
	defer bridge.cancel()
	defer frontend.Close()
	frontend.SetReadLimit(1 << 20)
	go func() { <-bridge.ctx.Done(); frontend.Close() }()
	var write sync.Mutex
	send := func(data []byte) error {
		write.Lock()
		defer write.Unlock()
		frontend.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return frontend.WriteMessage(websocket.TextMessage, data)
	}
	go bridge.pump(send)
	queue := make(chan outbound, 256)
	go bridge.forward(queue, send)

	recorder := &recorder{}
	finish := func() {
		startup, complete, local, live := recorder.finish()
		if complete {
			launchprofile.Record(fmt.Sprintf("fenbase.tui.startup local=%d live=%d", local, live), started, time.Since(started))
			if bridge.record != nil {
				bridge.record(startup)
			}
		}
	}
	timer := time.AfterFunc(recordedFor, finish)
	defer timer.Stop()
	defer finish()
	for {
		_, data, err := frontend.ReadMessage()
		if err != nil {
			return
		}
		request, isRequest := fenbase.ParseNativeStartupRequest(data, bridge.Thread)
		local := false
		if isRequest {
			bridge.mu.Lock()
			active := bridge.replay
			bridge.mu.Unlock()
			if active != nil {
				answers, outcome := active.take(request)
				switch outcome {
				case replayAnswered:
					local = true
					for _, answer := range answers {
						if send(answer) != nil {
							return
						}
					}
				case replayReset:
					// The UI starts differently from the prediction the
					// server already ran on this attachment. Take a clean one.
					if err := bridge.reset(); err != nil {
						bridge.fail(err)
						return
					}
				}
			}
		}
		recorder.add(request, isRequest, local)
		if isRequest && request.Method == "thread/resume" {
			if bridge.release(send) != nil {
				return
			}
		}
		if local {
			continue
		}
		select {
		case queue <- outbound{data: data, id: messageID(data)}:
		case <-bridge.ctx.Done():
			return
		}
	}
}

func messageID(data []byte) json.RawMessage {
	var message struct {
		ID json.RawMessage `json:"id"`
	}
	json.Unmarshal(data, &message)
	if string(message.ID) == "null" {
		return nil
	}
	return message.ID
}

// release delivers what was held back and stops holding.
func (bridge *Bridge) release(send func([]byte) error) error {
	bridge.holdMu.Lock()
	defer bridge.holdMu.Unlock()
	bridge.holding = false
	held := bridge.held
	bridge.held = nil
	for _, message := range held {
		if err := send(message); err != nil {
			return err
		}
	}
	return nil
}

// reset replaces the attachment with one nothing has run on.
func (bridge *Bridge) reset() error {
	bridge.mu.Lock()
	previous := bridge.attachment
	bridge.replay = nil
	bridge.mu.Unlock()
	bridge.holdMu.Lock()
	bridge.holding, bridge.held = false, nil
	bridge.holdMu.Unlock()
	ctx, stop := context.WithTimeout(bridge.ctx, 30*time.Second)
	defer stop()
	var opened Opened
	if err := bridge.caller.Call(ctx, "session.tui.open", bridge.Session, map[string]any{"only": "app-server"}, &opened); err != nil {
		return err
	}
	if opened.Attachment == "" {
		return errors.New("native attachment is incomplete")
	}
	bridge.mu.Lock()
	bridge.attachment = opened.Attachment
	bridge.mu.Unlock()
	bridge.caller.Call(ctx, "session.tui.close", bridge.Session, map[string]string{"attachment": previous}, nil)
	return nil
}

// pump delivers the app-server's messages to the UI.
func (bridge *Bridge) pump(send func([]byte) error) {
	for bridge.ctx.Err() == nil {
		attachment := bridge.currentAttachment()
		var response struct {
			Message  json.RawMessage   `json:"message"`
			Messages []json.RawMessage `json:"messages"`
		}
		err := bridge.caller.Call(bridge.ctx, "session.tui.read", bridge.Session, map[string]any{"attachment": attachment, "batch": bridge.batch}, &response)
		if err != nil {
			if bridge.currentAttachment() != attachment {
				continue
			}
			bridge.fail(err)
			return
		}
		if len(response.Message) > 0 {
			response.Messages = append([]json.RawMessage{response.Message}, response.Messages...)
		}
		for _, message := range response.Messages {
			if len(message) == 0 || string(message) == "null" {
				continue
			}
			bridge.holdMu.Lock()
			if bridge.holding && bridge.currentAttachment() == attachment {
				bridge.held = append(bridge.held, message)
				bridge.holdMu.Unlock()
				continue
			}
			err := send(message)
			bridge.holdMu.Unlock()
			if err != nil {
				return
			}
		}
	}
}

// forward sends the UI's messages to the app-server in the order written.
// What is already waiting travels in one request.
func (bridge *Bridge) forward(queue <-chan outbound, send func([]byte) error) {
	refuse := func(item outbound, reason string) bool {
		if len(item.id) == 0 {
			bridge.fail(errors.New(reason))
			return false
		}
		response, _ := json.Marshal(map[string]any{"id": item.id, "error": map[string]any{"code": -32000, "message": reason}})
		return send(response) == nil
	}
	for {
		var items []outbound
		select {
		case <-bridge.ctx.Done():
			return
		case item := <-queue:
			items = append(items, item)
		}
		for bridge.batch && len(items) < writeBatch {
			select {
			case item := <-queue:
				items = append(items, item)
				continue
			default:
			}
			break
		}
		ctx, cancel := context.WithTimeout(bridge.ctx, 30*time.Second)
		attachment := bridge.currentAttachment()
		if !bridge.batch {
			err := bridge.caller.Call(ctx, "session.tui.write", bridge.Session, map[string]any{"attachment": attachment, "message": json.RawMessage(items[0].data)}, nil)
			cancel()
			if err != nil && !refuse(items[0], err.Error()) {
				return
			}
			continue
		}
		messages := make([]json.RawMessage, len(items))
		for index, item := range items {
			messages[index] = item.data
		}
		var result struct {
			Errors []string `json:"errors"`
		}
		err := bridge.caller.Call(ctx, "session.tui.write", bridge.Session, map[string]any{"attachment": attachment, "messages": messages}, &result)
		cancel()
		for index, item := range items {
			reason := ""
			if err != nil {
				reason = err.Error()
			} else if index < len(result.Errors) {
				reason = result.Errors[index]
			}
			if reason != "" && !refuse(item, reason) {
				return
			}
		}
	}
}

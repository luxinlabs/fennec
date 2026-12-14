package fenbase

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fennec/internal/agentservice"
	"fennec/internal/control"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

type Client struct {
	conn       *websocket.Conn
	Workspace  string
	write      sync.Mutex
	mu         sync.Mutex
	pending    map[string]chan Message
	events     chan Message
	eventQueue chan Message
	eventBytes atomic.Int64
	done       chan struct{}
	next       atomic.Uint64
	// heard is when the server was last heard, in Unix nanoseconds.
	heard atomic.Int64
	// terminals is the connection's terminal stream, once asked for.
	terminals *linkStream
}

// TerminalStream is the byte stream of Fennec's terminal protocol on this
// connection: what is written reaches the server's stream server, what it
// answers is read. It is one stream per connection and ends with it.
func (client *Client) TerminalStream() (io.WriteCloser, io.ReadCloser) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.terminals == nil {
		client.terminals = newLinkStream(client.conn, &client.write)
		stream := client.terminals
		go func() {
			<-client.done
			stream.Close()
		}()
		// The server starts its stream server, which speaks first, with the
		// first message of the stream; an empty one asks for it.
		go stream.Write(nil)
	}
	return client.terminals, client.terminals
}

var ErrAuthentication = errors.New("authentication failed")

func Dial(ctx context.Context, uri ConnectionURI) (*Client, error) {
	if uri.SSH != nil {
		return nil, errors.New("SSH gateway connection requires an SSH dialer")
	}
	return DialWithDialer(ctx, uri, nil)
}

// linkMessageLimit bounds one message of the link, on the wire and decoded.
const linkMessageLimit = 12 << 20

// readLinkJSON reads one message. The connection's read limit counts the
// bytes on the wire; with compression a small frame can decode to far more,
// so the decoded size is bounded here as well.
func readLinkJSON(conn *websocket.Conn, value any) error {
	_, reader, err := conn.NextReader()
	if err != nil {
		return err
	}
	limited := &io.LimitedReader{R: reader, N: linkMessageLimit + 1}
	err = json.NewDecoder(limited).Decode(value)
	if limited.N <= 0 {
		return websocket.ErrReadLimit
	}
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return err
}

func DialWithDialer(ctx context.Context, uri ConnectionURI, netDial func(ctx context.Context, network, addr string) (net.Conn, error)) (*Client, error) {
	// Messages are compressed when the server agrees (FEN-1395): a session
	// launch answers with about 60 KB of JSON, and on a connection that was
	// idle TCP delivers that in three flights. Over the SSH gateway that is
	// two extra round trips, about 450 ms; compressed it fits in the first.
	dialer := &websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 45 * time.Second, EnableCompression: true}
	if netDial != nil {
		dialer = &websocket.Dialer{
			NetDialContext:    netDial,
			HandshakeTimeout:  20 * time.Second,
			EnableCompression: true,
		}
	}
	conn, _, err := dialer.DialContext(ctx, uri.Endpoint, nil)
	if err != nil {
		return nil, errors.New("connection failed")
	}
	conn.SetReadLimit(linkMessageLimit)
	conn.SetReadDeadline(time.Now().Add(20 * time.Second))
	first := "n=" + strings.ReplaceAll(strings.ReplaceAll(uri.Username, "=", "=3D"), ",", "=2C") + ",r=" + randomToken()
	if err = conn.WriteJSON(Message{Version: 1, Type: "auth.begin", Data: payload(map[string]string{"username": uri.Username, "workspace": uri.Workspace, "first": first, "protocol": "control/1"})}); err != nil {
		conn.Close()
		return nil, err
	}
	var response Message
	if err = readLinkJSON(conn, &response); err != nil {
		conn.Close()
		return nil, err
	}
	if response.Type != "auth.challenge" {
		conn.Close()
		return nil, ErrAuthentication
	}
	var challenge struct {
		Server string `json:"server"`
	}
	if json.Unmarshal(response.Data, &challenge) != nil {
		conn.Close()
		return nil, errors.New("invalid challenge")
	}
	final, expected, err := clientProof(uri.Password, first, challenge.Server)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("invalid challenge: %w", err)
	}
	if err = conn.WriteJSON(Message{Version: 1, Type: "auth.final", Data: payload(map[string]string{"final": final})}); err != nil {
		conn.Close()
		return nil, err
	}
	if err = readLinkJSON(conn, &response); err != nil {
		conn.Close()
		return nil, err
	}
	if response.Type != "auth.ok" {
		conn.Close()
		return nil, ErrAuthentication
	}
	var signature struct {
		Server   string `json:"server"`
		Protocol string `json:"protocol"`
	}
	json.Unmarshal(response.Data, &signature)
	if subtle.ConstantTimeCompare([]byte(signature.Server), []byte(expected)) != 1 {
		conn.Close()
		return nil, fmt.Errorf("server %w", ErrAuthentication)
	}
	if signature.Protocol != "control/1" {
		conn.Close()
		return nil, errors.New("server does not support the required control/1 session protocol")
	}
	// A link whose network path died without a reset used to stay
	// "connected" until TCP gave up, minutes later, while every call timed
	// out (FEN-1395). The server answers a ping on its own, so silence for
	// linkSilence means the path is gone and the link closes to reconnect.
	// keepAlive also watches the silence itself: a connection through the
	// SSH gateway ignores deadlines, so the read deadline alone never fires
	// there.
	conn.SetReadDeadline(time.Now().Add(linkSilence))
	client := &Client{conn: conn, Workspace: response.Workspace, pending: map[string]chan Message{}, events: make(chan Message), eventQueue: make(chan Message, 128), done: make(chan struct{})}
	client.heard.Store(time.Now().UnixNano())
	conn.SetPongHandler(func(string) error {
		client.heard.Store(time.Now().UnixNano())
		return conn.SetReadDeadline(time.Now().Add(linkSilence))
	})
	go client.publishEvents()
	go client.read()
	go client.keepAlive()
	return client, nil
}

// linkPing and linkSilence are variables so a test can shorten them.
var (
	linkPing    = 5 * time.Second
	linkSilence = 20 * time.Second
)

func (client *Client) keepAlive() {
	ticker := time.NewTicker(linkPing)
	defer ticker.Stop()
	for {
		select {
		case <-client.done:
			return
		case <-ticker.C:
			if time.Since(time.Unix(0, client.heard.Load())) > linkSilence || client.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(linkPing)) != nil {
				client.conn.Close()
				return
			}
		}
	}
}

func (client *Client) read() {
	defer close(client.done)
	defer client.conn.Close()
	for {
		binary, data, err := readLinkMessage(client.conn)
		if err != nil {
			return
		}
		client.heard.Store(time.Now().UnixNano())
		if binary {
			client.mu.Lock()
			stream := client.terminals
			client.mu.Unlock()
			if stream == nil {
				continue
			}
			if _, err := stream.feed.Write(data); err != nil {
				return
			}
			continue
		}
		raw := json.RawMessage(data)
		var header struct {
			Version int `json:"v"`
		}
		if json.Unmarshal(raw, &header) != nil {
			return
		}
		var message Message
		if header.Version == 0 {
			var notification control.Request
			if json.Unmarshal(raw, &notification) != nil {
				return
			}
			if notification.Method != "" {
				if notification.Version != control.Version || notification.Method != "sessions.event" || notification.ID != "" {
					return
				}
				var value agentservice.SessionNotification
				if json.Unmarshal(notification.Params, &value) != nil {
					return
				}
				message = Message{Version: 1, Type: "session.output", Session: value.SessionID, Workspace: value.Workspace, Data: payload(value.Event)}
			} else {
				var response control.Response
				if json.Unmarshal(raw, &response) != nil || response.Version != control.Version {
					return
				}
				message = Message{Version: 1, ID: response.ID, Type: "result", Data: response.Result}
				if response.Error != nil {
					message.Type, message.Error = "error", response.Error.Message
					message.fault = response.Error
				}
			}
		} else if json.Unmarshal(raw, &message) != nil {
			return
		}
		if message.ID != "" {
			client.mu.Lock()
			reply := client.pending[message.ID]
			client.mu.Unlock()
			if reply != nil {
				select {
				case reply <- message:
				default:
					client.conn.Close()
					return
				}
			}
		} else {
			if client.eventBytes.Add(int64(len(message.Data))) > 24<<20 {
				return
			}
			select {
			case client.eventQueue <- message:
			default:
				client.conn.Close()
				return
			}
		}
	}
}

func (client *Client) publishEvents() {
	defer close(client.events)
	for {
		select {
		case <-client.done:
			return
		case message := <-client.eventQueue:
			select {
			case <-client.done:
				return
			case client.events <- message:
				client.eventBytes.Add(-int64(len(message.Data)))
			}
		}
	}
}

func (client *Client) Close() error           { return client.conn.Close() }
func (client *Client) Events() <-chan Message { return client.events }
func (client *Client) Call(ctx context.Context, operation, session string, input, output any) error {
	params := map[string]json.RawMessage{}
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if string(data) != "null" {
		if err := json.Unmarshal(data, &params); err != nil {
			return err
		}
	}
	params["session_id"] = payload(session)
	operationID := ""
	if operation == "session.input" || operation == "session.send" || operation == "sessions.send" {
		json.Unmarshal(params["operation_id"], &operationID)
		if operationID == "" {
			operationID = randomToken()
			params["operation_id"] = payload(operationID)
		}
	}
	id := fmt.Sprint(client.next.Add(1))
	reply := make(chan Message, 1)
	client.mu.Lock()
	client.pending[id] = reply
	client.mu.Unlock()
	defer func() { client.mu.Lock(); delete(client.pending, id); client.mu.Unlock() }()
	client.write.Lock()
	client.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err = client.conn.WriteJSON(control.Request{Version: control.Version, ID: id, Method: operation, Params: payload(params)})
	client.write.Unlock()
	if err != nil {
		return uncertainOperation(operationID, err)
	}
	select {
	case message := <-reply:
		if message.Error != "" {
			if message.fault != nil {
				if message.fault.Code == "operation_uncertain" {
					return uncertainOperation(operationID, message.fault)
				}
				return message.fault
			}
			return errors.New(message.Error)
		}
		if output != nil {
			return json.Unmarshal(message.Data, output)
		}
		return nil
	case <-ctx.Done():
		return uncertainOperation(operationID, ctx.Err())
	case <-client.done:
		return uncertainOperation(operationID, errors.New("connection closed; mutation outcome may be unknown"))
	}
}

func uncertainOperation(id string, err error) error {
	if id == "" {
		return err
	}
	return fmt.Errorf("operation %s: outcome uncertain; query session.operation before retrying: %w", id, err)
}

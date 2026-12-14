package fenbase

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/websocket"
)

func TestLinkCompressesAndBoundsDecodedMessages(t *testing.T) {
	big := strings.Repeat("a", 4<<20)
	upgrader := websocket.Upgrader{EnableCompression: true}
	sent := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !strings.Contains(request.Header.Get("Sec-WebSocket-Extensions"), "permessage-deflate") {
			t.Error("the client did not offer compression")
		}
		conn, err := upgrader.Upgrade(writer, request, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		conn.WriteJSON(map[string]string{"data": "small"})
		// Sixteen megabytes that travel as a few kilobytes.
		sent <- conn.WriteJSON([]string{big, big, big, big})
		conn.ReadMessage()
	}))
	defer server.Close()
	dialer := websocket.Dialer{EnableCompression: true}
	conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadLimit(linkMessageLimit)
	var small map[string]string
	if err := readLinkJSON(conn, &small); err != nil || small["data"] != "small" {
		t.Fatalf("small message: %v %v", small, err)
	}
	var large []string
	if err := readLinkJSON(conn, &large); !errors.Is(err, websocket.ErrReadLimit) {
		t.Fatalf("a message decoding past the limit was read: %v", err)
	}
	if err := <-sent; err != nil {
		t.Fatal(err)
	}
}

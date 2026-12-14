package board

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestMainClientIDConcurrentReplay(t *testing.T) {
	store := testStore(t)
	const attempts = 12
	results := make(chan MainMessage, attempts)
	errors := make(chan error, attempts)
	var workers sync.WaitGroup
	for range attempts {
		workers.Go(func() {
			message, err := store.PostMainWithClientID("p1", "person", "hello", false, nil, 0, "same-send")
			results <- message
			errors <- err
		})
	}
	workers.Wait()
	close(results)
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	var first MainMessage
	for message := range results {
		if first.ID == 0 {
			first = message
		}
		if !reflect.DeepEqual(first, message) {
			t.Fatalf("replay changed the message: %+v, %+v", first, message)
		}
	}
	channel, err := store.Main("p1")
	if err != nil || len(channel.Messages) != 1 || channel.Next != 2 {
		t.Fatalf("concurrent retry appended messages: %+v, %v", channel, err)
	}
	if pending, err := store.TakeMain("p1"); err != nil || len(pending) != 1 {
		t.Fatalf("owner received duplicate work: %+v, %v", pending, err)
	}
	if _, err := store.PostMainWithClientID("p1", "renamed person", "changed retry body", false, nil, 9999, "same-send"); err != nil {
		t.Fatal(err)
	}
	channel, err = store.Main("p1")
	if err != nil || len(channel.MainPending()) != 0 || channel.Next != 2 {
		t.Fatalf("replay woke owner again: %+v, %v", channel, err)
	}
}

func TestMainClientIDSurvivesRestartAndArchive(t *testing.T) {
	store := testStore(t)
	first, err := store.PostMainWithClientID("p1", "person", "hello", false, nil, 0, "durable-send")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.changeMain("p1", func(channel *MainChannel) error {
		channel.Messages = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	restarted := Store{Home: store.Home}
	replay, err := restarted.PostMainWithClientID("p1", "person", "hello", false, []Attachment{{ID: "missing-on-retry"}}, 0, "durable-send")
	if err != nil || !reflect.DeepEqual(first, replay) {
		t.Fatalf("archived replay = %+v, %v; want %+v", replay, err, first)
	}
	channel, err := restarted.Main("p1")
	if err != nil || channel.Next != 2 || len(channel.Messages) != 0 {
		t.Fatalf("archived replay changed channel: %+v, %v", channel, err)
	}
}

func TestMainClientIDScopeAndLegacy(t *testing.T) {
	store := testStore(t)
	for _, send := range []struct {
		project, key string
		wantID       int
	}{
		{"p1", "first", 1}, {"p1", "first", 1}, {"p1", "second", 2},
		{"p1", "", 3}, {"p1", "", 4}, {"p2", "first", 1},
	} {
		message, err := store.PostMainWithClientID(send.project, "person", "identical text", false, nil, 0, send.key)
		if err != nil || message.ID != send.wantID || message.ClientMessageID != send.key {
			t.Fatalf("send %+v: %+v, %v", send, message, err)
		}
	}
}

func TestMainClientIDHTTP(t *testing.T) {
	store := testStore(t)
	project, err := store.CreateProject(Project{Name: "Idempotency", Key: "IDEM"})
	if err != nil {
		t.Fatal(err)
	}
	handler := store.Handler()
	for _, attempt := range []struct {
		body, header string
		status, id   int
	}{
		{`{"body":"hello","client_message_id":"send-1"}`, "", http.StatusOK, 1},
		{`{"body":"hello"}`, "send-1", http.StatusOK, 1},
		{`{"body":"hello","client_message_id":"send-1"}`, "send-1", http.StatusOK, 1},
		{`{"client_message_id":"send-1"}`, "", http.StatusOK, 1},
		{`{"body":"hello","client_message_id":"send-1"}`, "different", http.StatusBadRequest, 0},
		{`{"body":"hello"}`, "", http.StatusOK, 2},
		{`{"body":"hello"}`, "", http.StatusOK, 3},
	} {
		request := httptest.NewRequest(http.MethodPost, "/v1/projects/"+project.ID+"/main/messages", strings.NewReader(attempt.body))
		request.Host = "board.fennec"
		request.Header.Set("Idempotency-Key", attempt.header)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != attempt.status {
			t.Fatalf("status = %d, want %d: %s", response.Code, attempt.status, response.Body)
		}
		if attempt.id != 0 {
			var message MainMessage
			if err := json.Unmarshal(response.Body.Bytes(), &message); err != nil || message.ID != attempt.id {
				t.Fatalf("message = %+v, %v", message, err)
			}
		}
	}
}

package board

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestHistoricalRoadmapCardsAreHidden(t *testing.T) {
	store := testStore(t)
	project, err := store.CreateProject(Project{Name: "Historical cards"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.changeMain(project.ID, func(channel *MainChannel) error {
		for index, kind := range []string{"week", "align", "cycle", "metrics"} {
			channel.Messages = append(channel.Messages, MainMessage{
				ID: index + 1, At: store.now(), Agent: true,
				Proposal: &WatcherProposal{Action: ProposeAgenda, State: ProposalPending,
					Watcher: Watcher{Title: kind}, Agenda: &AgendaWeek{Kind: kind, Plan: []string{"Historical plan"}}},
			})
		}
		channel.Messages = append(channel.Messages, MainMessage{ID: 5, At: store.now(), Author: "person", Body: "Normal message"})
		channel.Next = 6
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	channel, err := store.Main(project.ID)
	if err != nil || len(channel.Messages) != 1 || channel.Messages[0].ID != 5 || channel.Next != 6 {
		t.Fatalf("channel: %+v, %v", channel, err)
	}
	for id := 1; id <= 4; id++ {
		if _, err := store.DecideWatcher(project.ID, id, DecideApprove, "person", ""); err == nil {
			t.Fatal("historical card accepted a decision")
		}
	}
	history, err := store.MainHistory(project.ID, dayOf(MainMessage{At: store.now()}))
	if err != nil || !reflect.DeepEqual(history, channel.Messages) {
		t.Fatalf("history differs from live channel: %+v, %v", history, err)
	}
	stored, err := store.readMain(project.ID)
	if err != nil || len(stored.Messages) != 5 || stored.Messages[0].Proposal == nil {
		t.Fatalf("read projection changed stored history: %+v, %v", stored, err)
	}
}

func TestAgendaEndpointReturnsNotFound(t *testing.T) {
	store := testStore(t)
	project, err := store.CreateProject(Project{Name: "No roadmap"})
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	store.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "http://board.fennec/v1/projects/"+project.ID+"/agenda", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("GET /agenda = %d %s, want 404", recorder.Code, recorder.Body.String())
	}
}

func TestAgendaEditsDoNotPostMainEvents(t *testing.T) {
	store := testStore(t)
	project, err := store.CreateProject(Project{Name: "Quiet agenda"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureFixedKnowledge(project.ID); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{"# Agenda\n- [ ] First", "# Agenda\n- [x] First", "# Agenda\n- [ ] Second"} {
		if err := os.WriteFile(filepath.Join(store.KnowledgePath(project.ID), "AGENDA.md"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		for retry := 0; retry < 2; retry++ {
			if count, err := store.NoteMainEvents(project.ID); err != nil || count != 0 {
				t.Fatalf("events = %d, %v", count, err)
			}
		}
		channel, err := store.Main(project.ID)
		if err != nil || len(channel.Messages) != 0 || channel.Next != 1 {
			t.Fatalf("channel = %+v, %v", channel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(store.MainDir(project.ID), "agenda")); !os.IsNotExist(err) {
		t.Fatalf("event snapshots still written: %v", err)
	}
}

func TestAgendaHistoryIsHiddenWithoutChangingMessageIDs(t *testing.T) {
	store := testStore(t)
	project, err := store.CreateProject(Project{Name: "Historical agenda"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.changeMain(project.ID, func(channel *MainChannel) error {
		channel.Messages = []MainMessage{
			{ID: 1, Author: "agenda", System: true, Body: "Agenda updated"},
			{ID: 2, Author: MainEventAuthor, System: true, Body: "Agenda updated", Event: &MainEvent{}},
			{ID: 3, Author: MainEventAuthor, System: true, Body: "Agenda updated", Event: &MainEvent{State: "agenda_updated"}},
			{ID: 4, Author: "person", Body: "Agenda updated"},
			{ID: 5, Author: MainEventAuthor, System: true, Body: "Thread ended", Event: &MainEvent{Number: 494, Title: "Actual thread", Status: Review}},
			{ID: 6, Author: MainEventAuthor, System: true, Body: "Other event", Event: &MainEvent{}},
			{ID: 7, Author: "agenda", System: true, Body: "Agenda updated"},
		}
		for index := range channel.Messages {
			channel.Messages[index].At = store.now()
		}
		channel.Next, channel.Handled = 8, 3
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	assertIDs := func(messages []MainMessage, want []int) {
		t.Helper()
		ids := make([]int, 0, len(messages))
		for _, message := range messages {
			ids = append(ids, message.ID)
		}
		if !reflect.DeepEqual(ids, want) {
			t.Fatalf("IDs = %v, want %v", ids, want)
		}
	}
	channel, err := store.Main(project.ID)
	if err != nil {
		t.Fatal(err)
	}
	assertIDs(channel.Messages, []int{4, 5, 6})
	if channel.Next != 8 || channel.Handled != 3 {
		t.Fatalf("cursors changed: %+v", channel)
	}
	history, err := store.MainHistory(project.ID, dayOf(MainMessage{At: store.now()}))
	if err != nil {
		t.Fatal(err)
	}
	assertIDs(history, []int{4, 5, 6})
	for _, route := range []struct {
		path string
		ids  []int
	}{
		{"", []int{4, 5, 6}}, {"/bare", []int{4, 5, 6}},
		{"/bare/last/2", []int{5, 6}}, {"/bare/before/5/last/2", []int{4}},
		{"/bare/after/4", []int{5, 6}}, {"/bare/wait/old/after/4", []int{5, 6}},
	} {
		recorder := httptest.NewRecorder()
		store.Handler().ServeHTTP(recorder, httptest.NewRequest("GET", "http://board.fennec/v1/projects/"+project.ID+"/main"+route.path, nil))
		if recorder.Code != 200 {
			t.Fatalf("%s: %d %s", route.path, recorder.Code, recorder.Body.String())
		}
		var read MainChannel
		if err := json.Unmarshal(recorder.Body.Bytes(), &read); err != nil {
			t.Fatal(err)
		}
		assertIDs(read.Messages, route.ids)
		if read.Next != 8 {
			t.Fatalf("%s lost cursor: %+v", route.path, read)
		}
	}
}

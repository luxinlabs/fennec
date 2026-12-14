package owner

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
)

// FEN-1040: filing a thread and answering about it take one model call: the
// post names the new thread as {{created}}.
func TestPostNamesThreadFiledInItsBatch(t *testing.T) {
	for _, test := range []struct {
		name  string
		tools [][2]string
		calls int
		want  string // in the channel's reply; "" for no reply
	}{
		{"created", [][2]string{
			{"thread", `{"action":"create","title":"Sidebar scroll","body":"Keep the sidebar's scroll position."}`},
			{"post", `{"text":"Filed {{created}}."}`}, {"finish", `{}`}}, 1, "Filed %s-1."},
		{"second", [][2]string{
			{"thread", `{"action":"create","title":"One","body":"First."}`},
			{"thread", `{"action":"create","title":"Two","body":"Second."}`},
			{"post", `{"text":"{{created}} and {{ created:2 }}"}`}, {"finish", `{}`}}, 1, ""},
		{"no thread", [][2]string{{"post", `{"text":"Filed {{created}}."}`}, {"finish", `{}`}}, 2, ""},
		{"failed before", [][2]string{
			{"thread", `{"action":"create","title":"","body":""}`},
			{"post", `{"text":"Done."}`}, {"finish", `{}`}}, 2, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, project := setup(t)
			gateway := newFakeMagpie(t)
			gateway.answer = func(_ *http.Request, _ fakeRequest) map[string]any {
				if len(gateway.calls()) == 1 {
					return toolAnswer(test.tools...)
				}
				return textAnswer("Recovered")
			}
			active := &run{magpie: gateway.magpie(), model: ClaudeModel, now: time.Now,
				tools:    Tools{Store: store, Project: project.ID, Author: "test"},
				messages: []chatMessage{{Role: "user", Content: "File it"}}}
			if result := active.turn(context.Background(), nil); result.err != nil {
				t.Fatal(result.err)
			}
			if len(gateway.calls()) != test.calls {
				t.Fatalf("calls=%d, want %d", len(gateway.calls()), test.calls)
			}
			c, err := store.Main(project.ID)
			if err != nil {
				t.Fatal(err)
			}
			var replies []string
			for _, m := range c.Messages {
				if m.Agent {
					replies = append(replies, m.Body)
				}
			}
			switch {
			case test.want != "":
				if want := fmt.Sprintf(test.want, project.Key); len(replies) != 1 || replies[0] != want {
					t.Fatalf("replies=%q, want %q", replies, want)
				}
			case test.name == "second":
				if want := fmt.Sprintf("%s-1 and %s-2", project.Key, project.Key); len(replies) != 1 || replies[0] != want {
					t.Fatalf("replies=%q, want %q", replies, want)
				}
			default:
				if len(replies) != 0 {
					t.Fatalf("post was sent: %q", replies)
				}
				results := gateway.calls()[1].toolResults()
				if !strings.Contains(strings.Join(results, "\n"), "not posted") {
					t.Fatalf("no refusal in %q", results)
				}
			}
		})
	}
}

// FEN-1040: consecutive lookups run at once, and their results keep the
// calls' order.
func TestConsecutiveLookupsKeepOrder(t *testing.T) {
	store, project := setup(t)
	gateway := newFakeMagpie(t)
	gateway.answer = func(_ *http.Request, _ fakeRequest) map[string]any {
		if len(gateway.calls()) == 1 {
			return toolAnswer(
				[2]string{"thread_list", `{}`},
				[2]string{"thread_read", `{"ref":"NOPE-1"}`},
				[2]string{"thread_search", `{"query":"sidebar"}`},
				[2]string{"thread", `{"action":"create","title":"Sidebar","body":"Keep scroll."}`},
				[2]string{"thread_search", `{"query":"sidebar"}`},
			)
		}
		return textAnswer("Done")
	}
	active := &run{magpie: gateway.magpie(), model: ClaudeModel, now: time.Now,
		tools:    Tools{Store: store, Project: project.ID, Author: "test"},
		messages: []chatMessage{{Role: "user", Content: "Look"}}}
	if result := active.turn(context.Background(), nil); result.err != nil {
		t.Fatal(result.err)
	}
	results := gateway.calls()[1].toolResults()
	if len(results) != 5 {
		t.Fatalf("results=%q", results)
	}
	if !strings.HasPrefix(results[1], "Error:") || strings.HasPrefix(results[0], "Error:") || strings.HasPrefix(results[2], "Error:") {
		t.Fatalf("results out of order: %q", results)
	}
	if strings.Contains(results[2], "Sidebar") || !strings.Contains(results[4], "Sidebar") {
		t.Fatalf("a lookup after the create ran before it: %q", results)
	}
}

// FEN-1100: knowledge and activity calls in the same batch as thread(create)
// can reference the new thread with {{created}} / {{created:N}}, and are
// refused when an earlier call in the batch failed or no thread was filed.
func TestKnowledgeAndActivityUseCreatedInBatch(t *testing.T) {
	t.Run("same batch", func(t *testing.T) {
		store, project := setup(t)
		gateway := newFakeMagpie(t)
		gateway.answer = func(_ *http.Request, _ fakeRequest) map[string]any {
			if len(gateway.calls()) == 1 {
				return toolAnswer(
					[2]string{"thread", `{"action":"create","title":"Sidebar scroll","body":"Keep scroll position."}`},
					[2]string{"knowledge", `{"action":"append","id":"TASTE","section":"Design","text":"- Fix scroll ({{created}})","why":"filed {{created}}"}`},
					[2]string{"activity", `{"action":"add","summary":"Filed {{created}}","detail":"Tracking {{created}}","threads":["{{created}}"]}`},
					[2]string{"post", `{"text":"Filed {{created}}."}`},
					[2]string{"finish", `{}`},
				)
			}
			return textAnswer("Unexpected second round")
		}
		active := &run{magpie: gateway.magpie(), model: ClaudeModel, now: time.Now,
			tools:    Tools{Store: store, Project: project.ID, Author: "test"},
			messages: []chatMessage{{Role: "user", Content: "File and track it"}}}
		if result := active.turn(context.Background(), nil); result.err != nil {
			t.Fatal(result.err)
		}
		if len(gateway.calls()) != 1 {
			t.Fatalf("calls=%d, want 1", len(gateway.calls()))
		}
		ref := fmt.Sprintf("%s-1", project.Key)
		if _, text, err := store.KnowledgeDoc(project.ID, board.TasteDoc); err != nil || !strings.Contains(text, "- Fix scroll ("+ref+")") {
			t.Fatalf("taste=%q, err=%v", text, err)
		}
		entries := board.ReadActivities(store.MainDir(project.ID), time.Now().UTC().Add(-time.Hour))
		if len(entries) != 1 || entries[0].Summary != "Filed "+ref || entries[0].Detail != "Tracking "+ref || len(entries[0].Threads) != 1 || entries[0].Threads[0].Ref != ref {
			t.Fatalf("activities=%#v", entries)
		}
		c, err := store.Main(project.ID)
		if err != nil {
			t.Fatal(err)
		}
		var replies []string
		for _, m := range c.Messages {
			if m.Agent {
				replies = append(replies, m.Body)
			}
		}
		if want := "Filed " + ref + "."; len(replies) != 1 || replies[0] != want {
			t.Fatalf("replies=%q, want %q", replies, want)
		}
	})

	t.Run("second", func(t *testing.T) {
		store, project := setup(t)
		gateway := newFakeMagpie(t)
		gateway.answer = func(_ *http.Request, _ fakeRequest) map[string]any {
			if len(gateway.calls()) == 1 {
				return toolAnswer(
					[2]string{"thread", `{"action":"create","title":"One","body":"First."}`},
					[2]string{"thread", `{"action":"create","title":"Two","body":"Second."}`},
					[2]string{"knowledge", `{"action":"append","id":"TASTE","section":"Design","text":"- {{created}} and {{ created:2 }}","why":"filed {{created:2}}"}`},
					[2]string{"activity", `{"action":"add","summary":"{{created}} and {{ created:2 }}","threads":["{{created}}","{{ created:2 }}"]}`},
					[2]string{"finish", `{}`},
				)
			}
			return textAnswer("Unexpected second round")
		}
		active := &run{magpie: gateway.magpie(), model: ClaudeModel, now: time.Now,
			tools:    Tools{Store: store, Project: project.ID, Author: "test"},
			messages: []chatMessage{{Role: "user", Content: "File two"}}}
		if result := active.turn(context.Background(), nil); result.err != nil {
			t.Fatal(result.err)
		}
		if len(gateway.calls()) != 1 {
			t.Fatalf("calls=%d, want 1", len(gateway.calls()))
		}
		ref1, ref2 := fmt.Sprintf("%s-1", project.Key), fmt.Sprintf("%s-2", project.Key)
		if _, text, err := store.KnowledgeDoc(project.ID, board.TasteDoc); err != nil || !strings.Contains(text, "- "+ref1+" and "+ref2) {
			t.Fatalf("taste=%q, err=%v", text, err)
		}
		entries := board.ReadActivities(store.MainDir(project.ID), time.Now().UTC().Add(-time.Hour))
		if len(entries) != 1 || entries[0].Summary != ref1+" and "+ref2 || len(entries[0].Threads) != 2 || entries[0].Threads[0].Ref != ref1 || entries[0].Threads[1].Ref != ref2 {
			t.Fatalf("activities=%#v", entries)
		}
	})

	t.Run("no thread", func(t *testing.T) {
		store, project := setup(t)
		gateway := newFakeMagpie(t)
		gateway.answer = func(_ *http.Request, _ fakeRequest) map[string]any {
			if len(gateway.calls()) == 1 {
				return toolAnswer(
					[2]string{"knowledge", `{"action":"append","id":"TASTE","section":"Design","text":"- {{created}}","why":"filed {{created}}"}`},
					[2]string{"activity", `{"action":"add","summary":"Filed {{created}}"}`},
					[2]string{"finish", `{}`},
				)
			}
			return textAnswer("Recovered")
		}
		active := &run{magpie: gateway.magpie(), model: ClaudeModel, now: time.Now,
			tools:    Tools{Store: store, Project: project.ID, Author: "test"},
			messages: []chatMessage{{Role: "user", Content: "Update without thread"}}}
		if result := active.turn(context.Background(), nil); result.err != nil {
			t.Fatal(result.err)
		}
		if len(gateway.calls()) != 2 {
			t.Fatalf("calls=%d, want 2", len(gateway.calls()))
		}
		if _, text, err := store.KnowledgeDoc(project.ID, board.TasteDoc); err == nil && strings.Contains(text, "{{created}}") {
			t.Fatalf("taste was written with unresolved ref: %q", text)
		}
		if entries := board.ReadActivities(store.MainDir(project.ID), time.Now().UTC().Add(-time.Hour)); len(entries) != 0 {
			t.Fatalf("activity was recorded: %#v", entries)
		}
		joined := strings.Join(gateway.calls()[1].toolResults(), "\n")
		if !strings.Contains(joined, "knowledge not updated") || !strings.Contains(joined, "activity not recorded") {
			t.Fatalf("missing refusals in %q", joined)
		}
	})

	t.Run("failed before", func(t *testing.T) {
		store, project := setup(t)
		gateway := newFakeMagpie(t)
		gateway.answer = func(_ *http.Request, _ fakeRequest) map[string]any {
			if len(gateway.calls()) == 1 {
				return toolAnswer(
					[2]string{"thread", `{"action":"create","title":"","body":""}`},
					[2]string{"knowledge", `{"action":"append","id":"TASTE","section":"Design","text":"- Tracked","why":"filed"}`},
					[2]string{"activity", `{"action":"add","summary":"Tracked"}`},
					[2]string{"post", `{"text":"Done."}`},
					[2]string{"finish", `{}`},
				)
			}
			return textAnswer("Recovered")
		}
		active := &run{magpie: gateway.magpie(), model: ClaudeModel, now: time.Now,
			tools:    Tools{Store: store, Project: project.ID, Author: "test"},
			messages: []chatMessage{{Role: "user", Content: "File it"}}}
		if result := active.turn(context.Background(), nil); result.err != nil {
			t.Fatal(result.err)
		}
		if len(gateway.calls()) != 2 {
			t.Fatalf("calls=%d, want 2", len(gateway.calls()))
		}
		if _, text, err := store.KnowledgeDoc(project.ID, board.TasteDoc); err == nil && strings.Contains(text, "Tracked") {
			t.Fatalf("taste was written after earlier failure: %q", text)
		}
		if entries := board.ReadActivities(store.MainDir(project.ID), time.Now().UTC().Add(-time.Hour)); len(entries) != 0 {
			t.Fatalf("activity was recorded after earlier failure: %#v", entries)
		}
		c, err := store.Main(project.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range c.Messages {
			if m.Agent {
				t.Fatalf("post was sent after earlier failure: %q", m.Body)
			}
		}
		joined := strings.Join(gateway.calls()[1].toolResults(), "\n")
		if !strings.Contains(joined, "knowledge not updated") || !strings.Contains(joined, "activity not recorded") || !strings.Contains(joined, "not posted") {
			t.Fatalf("missing refusals in %q", joined)
		}
	})
}

// toolResults are the request's trailing tool results, in order.
func (q fakeRequest) toolResults() []string {
	var out []string
	for i := len(q.Messages) - 1; i >= 0 && q.Messages[i]["role"] == "tool"; i-- {
		text, _ := q.Messages[i]["content"].(string)
		out = append([]string{text}, out...)
	}
	return out
}

package owner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"fennec/internal/board"
)

func TestOwnerWakeTokenReplay(t *testing.T) {
	fixture := os.Getenv("FENNEC_OWNER_REPLAY_HOME")
	output := os.Getenv("FENNEC_OWNER_REPLAY_OUTPUT")
	if fixture == "" || output == "" {
		t.Skip("set FENNEC_OWNER_REPLAY_HOME and FENNEC_OWNER_REPLAY_OUTPUT for isolated live replay")
	}
	project := os.Getenv("FENNEC_OWNER_REPLAY_PROJECT")
	if project == "" {
		t.Fatal("FENNEC_OWNER_REPLAY_PROJECT is required")
	}
	source := board.Store{Home: fixture, Role: "cloud"}
	history, err := TokenHistory(source.MainDir(project))
	if err != nil {
		t.Fatal(err)
	}
	latest := make(map[string]board.MainMessage)
	for _, message := range history {
		latest[wakeType(message)] = message
	}
	samples := 1
	if value := os.Getenv("FENNEC_OWNER_REPLAY_SAMPLES"); value != "" {
		samples, err = strconv.Atoi(value)
		if err != nil || samples < 1 {
			t.Fatal("invalid sample count")
		}
	}
	file, err := os.OpenFile(output, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, kind := range []string{"human", "thread_event", "work_session", "demand_review", "routine_review"} {
		message, ok := latest[kind]
		if !ok {
			t.Fatalf("fixture has no %s wake", kind)
		}
		for sample := 0; sample < samples; sample++ {
			t.Run(fmt.Sprintf("%s/%d", kind, sample), func(t *testing.T) {
				home := t.TempDir()
				for _, relative := range []string{"projects/" + project, "main/projects/" + project, "knowledge"} {
					path := filepath.Join(".fen/board", relative)
					if err := os.CopyFS(filepath.Join(home, path), os.DirFS(filepath.Join(fixture, path))); err != nil {
						t.Fatal(err)
					}
				}
				store := board.Store{Home: home, Role: "cloud"}
				runner := Runner{Store: store, clock: func() time.Time { return message.At }}
				channel := board.MainChannel{}
				for _, earlier := range history {
					if earlier.ID < message.ID {
						channel.Messages = append(channel.Messages, earlier)
					}
				}
				ready := make(chan struct{})
				close(ready)
				dir := store.MainWorkDir(project)
				if _, err := store.ProvisionMainHistory(project, dir); err != nil {
					t.Fatal(err)
				}
				magpie := NewMagpie()
				runner.Magpie = magpie
				model := ClaudeModel
				if pin := os.Getenv("FENNEC_LIVE_OWNER_MODEL"); pin != "" {
					model = pin
				}
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				if err := magpie.verify(ctx); err != nil {
					t.Fatal(err)
				}
				given, seen := []int{message.ID}, message.ID
				reviews := &Reviews{}
				reviews.Add([]board.MainMessage{message})
				active := &run{magpie: magpie, model: model, session: newSessionID(project), dir: dir, history: ready, now: time.Now,
					tools: Tools{Store: store, Project: project, Author: "replay", Given: &given, Seen: &seen, Reviews: reviews}}
				active.messages = []chatMessage{{Role: "system", Content: runner.systemPromptOn(project, model)},
					{Role: "user", Content: runner.firstPromptIn(project, channel, []board.MainMessage{message})}}
				started := time.Now()
				result := active.turn(ctx, nil)
				if result.err != nil {
					t.Fatal(result.err)
				}
				record := usageRecord{At: started, Finished: time.Now(), Session: active.session, Model: model,
					WakeTypes: []string{kind}, MessageIDs: []int{message.ID}, Turns: 1, Messages: 1,
					Calls: active.usage, Components: active.components, MissingUsage: active.missingUsage}
				encoded, _ := json.Marshal(record)
				var row map[string]any
				json.Unmarshal(encoded, &row)
				calls := make(map[string]string)
				stats := make(map[string]map[string]float64)
				for _, step := range active.messages {
					for _, call := range step.ToolCalls {
						calls[call.ID] = call.Function.Name
					}
					if step.Role == "tool" {
						name := calls[step.ToolCallID]
						if stats[name] == nil {
							stats[name] = make(map[string]float64)
						}
						text, _ := step.Content.(string)
						tokens := estimatedTextTokens(text)
						stats[name]["calls"]++
						stats[name]["bytes"] += float64(len(text))
						stats[name]["estimated_tokens"] += tokens
						stats[name]["max_estimated_tokens"] = max(stats[name]["max_estimated_tokens"], tokens)
					}
				}
				row["tool_results"] = stats
				if err := json.NewEncoder(file).Encode(row); err != nil {
					t.Fatal(err)
				}
				t.Logf("%s prompt=%d calls=%d tools=%v", kind, active.usage.Prompt(), active.usage.Calls, stats)
			})
		}
	}
}

func TestOwnerKnowledgeDeltaReplay(t *testing.T) {
	fixture := os.Getenv("FENNEC_OWNER_REPLAY_HOME")
	project := os.Getenv("FENNEC_OWNER_REPLAY_PROJECT")
	if fixture == "" || project == "" {
		t.Skip("set FENNEC_OWNER_REPLAY_HOME and FENNEC_OWNER_REPLAY_PROJECT")
	}
	home := t.TempDir()
	for _, relative := range []string{"projects/" + project, "knowledge"} {
		path := filepath.Join(".fen/board", relative)
		if err := os.CopyFS(filepath.Join(home, path), os.DirFS(filepath.Join(fixture, path))); err != nil {
			t.Fatal(err)
		}
	}
	store := board.Store{Home: home, Role: "cloud"}
	runner := Runner{Store: store}
	for _, id := range []string{board.GlobalTasteDoc, board.TasteDoc} {
		before := runner.knowledgeDocuments(project)
		if _, _, err := store.EditKnowledge(project, board.KnowledgeEdit{ID: id, Action: board.KnowledgeAppend, Section: "Measurement", Text: "- Delta measurement fixture", Why: "isolated FEN-525 replay"}); err != nil {
			t.Fatal(err)
		}
		full := estimatedTextTokens(runner.knowledgeContext(project))
		delta := estimatedTextTokens(runner.knowledgeDelta(project, before))
		if delta >= full {
			t.Fatal("single-note delta did not reduce input")
		}
		t.Logf("%s: full=%.0f delta=%.0f reduction=%.1f%%", id, full, delta, 100*(1-delta/full))
	}
}

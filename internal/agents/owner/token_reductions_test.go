package owner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
	"fennec/internal/ingestion"
)

func TestKnowledgeDeltaUsesCompactDiffAndSkipsIdenticalExcerpt(t *testing.T) {
	store, project := setup(t)
	runner := Runner{Store: store}
	// Seed a large TASTE.md with many lines so a 1-line edit is much smaller than the full doc.
	var seed strings.Builder
	for i := 0; i < 60; i++ {
		seed.WriteString("- Existing preference number ")
		seed.WriteString(strings.Repeat("x", 40))
		seed.WriteString("\n")
	}
	if _, _, err := store.EditKnowledge(project.ID, board.KnowledgeEdit{
		ID: board.TasteDoc, Action: board.KnowledgeAppend, Section: "Design", Text: seed.String(), Why: "seed",
	}); err != nil {
		t.Fatal(err)
	}
	before := runner.knowledgeDocuments(project.ID)

	// One-line edit inside the excerpt should produce a compact diff, not resend the whole doc.
	if _, _, err := store.EditKnowledge(project.ID, board.KnowledgeEdit{
		ID: board.TasteDoc, Action: board.KnowledgeAppend, Section: "Design", Text: "- Track owner token avg under 100k", Why: "add",
	}); err != nil {
		t.Fatal(err)
	}
	delta := runner.knowledgeDelta(project.ID, before)
	if !strings.Contains(delta, "Track owner token avg under 100k") {
		t.Fatalf("diff missing new line:\n%s", delta)
	}
	if len(delta) >= len(before[1].prompt)/2 {
		t.Fatalf("expected compact diff (< %d bytes), got %d bytes:\n%s", len(before[1].prompt)/2, len(delta), delta)
	}

	// Edit beyond the 6 KB excerpt should NOT resend the unchanged 6 KB excerpt.
	if _, _, err := store.EditKnowledge(project.ID, board.KnowledgeEdit{
		ID: board.TasteDoc, Action: board.KnowledgeAppend, Section: "Wording", Text: strings.Repeat("- Wording entry for overflow\n", 250), Why: "fill",
	}); err != nil {
		t.Fatal(err)
	}
	beforeTail := runner.knowledgeDocuments(project.ID)
	if _, _, err := store.EditKnowledge(project.ID, board.KnowledgeEdit{
		ID: board.TasteDoc, Action: board.KnowledgeAppend, Section: "Wording", Text: "- Tail item outside excerpt", Why: "tail",
	}); err != nil {
		t.Fatal(err)
	}
	tailDelta := runner.knowledgeDelta(project.ID, beforeTail)
	if !strings.Contains(tailDelta, "Changed outside the excerpt") {
		t.Fatalf("missing outside-excerpt note:\n%s", tailDelta)
	}
	if len(tailDelta) > 400 {
		t.Fatalf("outside-excerpt delta resent full document (%d bytes):\n%s", len(tailDelta), tailDelta)
	}
}

func TestNextPromptSkipsUnchangedNeedsYou(t *testing.T) {
	store, project := setup(t)
	ref := finish(t, store, project, "Approve release", "calm-fox", "Ready to publish? "+strings.Repeat("detail ", 200), board.NeedsYou)
	runner := Runner{Store: store}
	m1, err := store.PostMain(project.ID, "person", "hi", false)
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := store.Main(project.ID)
	needsNow, err := store.NeedsYouContextIn(project.ID, ch, time.Now())
	if err != nil || !strings.Contains(needsNow, ref) {
		t.Fatalf("expected needs-you context with %s, got err=%v text=%q", ref, err, needsNow)
	}
	if !strings.Contains(needsNow, "truncated; thread_read has the full message") {
		t.Fatalf("expected long agent body to be truncated in needs-you context:\n%s", needsNow)
	}
	sess := &ownerSession{
		board:    runner.boardContext(project.ID),
		needsYou: normalizeNeedsYou(needsNow),
		seen:     m1.ID,
	}
	m2, _ := store.PostMain(project.ID, "person", "unrelated question", false)
	ch2, _ := store.Main(project.ID)
	next := runner.nextPrompt(project.ID, sess, ch2, []board.MainMessage{m2}, sess.board)
	if strings.Contains(next, "# Needs you:") {
		t.Fatalf("unchanged needs-you context was resent in reused turn:\n%s", next)
	}
	// A needs-you wake must still include it even when unchanged.
	wakeMsg := board.MainMessage{ID: m2.ID + 1, System: true, Quiet: true, Wake: &board.OwnerWake{Ingestion: "board-patrol", Kind: "needs-you"}, Body: "Needs-you follow-up due"}
	nextWake := runner.nextPrompt(project.ID, sess, ch2, []board.MainMessage{wakeMsg}, sess.board)
	if !strings.Contains(nextWake, "# Needs you:") {
		t.Fatalf("needs-you wake did not include needs-you context:\n%s", nextWake)
	}
}

func TestShowWatcherCapsLongOutputLog(t *testing.T) {
	store, project := setup(t)
	dir := store.TriggerDir(project.ID, "noisy-watch")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	bigLine := strings.Repeat("A", 500)
	var logData strings.Builder
	for i := 0; i < 30; i++ {
		logData.WriteString(bigLine)
		logData.WriteString("\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "output.log"), []byte(logData.String()), 0644); err != nil {
		t.Fatal(err)
	}
	tools := Tools{Store: store, Project: project.ID}
	out := tools.showWatcher(board.Watcher{
		Name:  "noisy-watch",
		Title: "Noisy watch",
		State: board.WatcherActive,
		Watch: board.WatchSource{Kind: board.WatchScript, Run: "sh check.sh"},
	})
	if !strings.Contains(out, "earlier log truncated") {
		t.Fatalf("expected truncated log marker, got len=%d", len(out))
	}
	if len(out) > 5500 {
		t.Fatalf("showWatcher output too large: %d bytes", len(out))
	}
}

// FEN-1045 lowered the default from 55k to 40k tokens.
func TestDefaultMaxContextCurbsRunawayReuse(t *testing.T) {
	var cfg ReuseConfig
	if got := cfg.maxContext(); got != 40_000 {
		t.Fatalf("default maxContext = %d, want 40000", got)
	}
}

func TestKnowledgeReadPaginatesLargeNotes(t *testing.T) {
	store, project := setup(t)
	chunk := strings.Repeat("- line "+strings.Repeat("a", 60)+"\n", 150) // ~10.5 KB
	if _, _, err := store.EditKnowledge(project.ID, board.KnowledgeEdit{
		ID: "large-note", Action: board.KnowledgeCreate, Title: "Large", Description: "Big note", Text: "## Notes\n" + chunk, Why: "test",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.EditKnowledge(project.ID, board.KnowledgeEdit{
		ID: "large-note", Action: board.KnowledgeAppend, Section: "Notes", Text: strings.ReplaceAll(chunk, "aaaa", "bbbb"), Why: "test2",
	}); err != nil {
		t.Fatal(err)
	}
	tools := Tools{Store: store, Project: project.ID}
	page1, err := tools.Call("knowledge", json.RawMessage(`{"action":"read","id":"large-note"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page1, "pass offset=") {
		t.Fatalf("expected pagination hint on large note, got len=%d", len(page1))
	}
	if len(page1) > historyMaxOutput+1024 {
		t.Fatalf("page1 too large: %d bytes", len(page1))
	}
	page2, err := tools.Call("knowledge", json.RawMessage(`{"action":"read","id":"large-note","offset":200,"limit":50}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page2, "lines 200–249") {
		t.Fatalf("expected lines 200–249 in page2:\n%s", page2[max(0, len(page2)-200):])
	}
}

func TestIngestionStatusCapsHealthyOutputAndFiltersByName(t *testing.T) {
	store, project := setup(t)
	longOut := strings.Repeat("x", 3000)
	var logs []string
	for i := 0; i < 15; i++ {
		logs = append(logs, "log line")
	}
	if err := store.SetIngestionStatus(project.ID, ingestion.Status{
		Name: "ok-watch", Project: project.ID, Title: "OK Watch", Health: ingestion.OK, Output: longOut, Logs: logs,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetIngestionStatus(project.ID, ingestion.Status{
		Name: "bad-watch", Project: project.ID, Title: "Bad Watch", Health: ingestion.Down, Output: longOut, Logs: logs,
	}); err != nil {
		t.Fatal(err)
	}
	tools := Tools{Store: store, Project: project.ID}
	allOut, err := tools.Call("ingestion", json.RawMessage(`{"action":"status"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(allOut, "pass name=ok-watch for more") {
		t.Fatalf("expected healthy output cap hint:\n%s", allOut)
	}
	oneOut, err := tools.Call("ingestion", json.RawMessage(`{"action":"status","name":"bad-watch"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(oneOut, "ok-watch") || !strings.Contains(oneOut, "bad-watch") {
		t.Fatalf("name filter did not isolate bad-watch:\n%s", oneOut)
	}
}

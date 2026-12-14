package owner

import (
	"encoding/json"
	"strings"
	"testing"

	"fennec/internal/board"
)

func TestKnowledgeTool(t *testing.T) {
	s, p := setup(t)
	tools := Tools{Store: s, Author: "jordanlee", Project: p.ID}
	call := func(args string) (string, error) {
		t.Helper()
		return tools.Call("knowledge", json.RawMessage(args))
	}
	out, err := call(`{"action":"list"}`)
	if err != nil || out != "- GLOBAL_TASTE — TASTE.md (fixed; shared by all projects)\n- TASTE.md — TASTE.md (fixed)\n" {
		t.Fatalf("list = %q, %v", out, err)
	}
	if _, err := call(`{"action":"append","id":"TASTE","section":"Wording","text":"- No vibe copy"}`); err == nil || !strings.Contains(err.Error(), "needs why") {
		t.Fatalf("an edit without why: %v", err)
	}
	out, err = call(`{"action":"append","id":"TASTE","section":"Wording","text":"- No vibe copy (FEN-445)","why":"#470: the person said 去掉 vibe 味"}`)
	if err != nil || out != "Added to TASTE.md › Wording (- No vibe copy (FEN-445)). Logged with your reason; the person sees the change in Knowledge." {
		t.Fatalf("append = %q, %v", out, err)
	}
	if _, err := call(`{"action":"append","id":"TASTE","section":"Design","text":"- no vibe copy (FEN-445)","why":"again"}`); err == nil || !strings.Contains(err.Error(), "already there") {
		t.Fatalf("duplicate: %v", err)
	}
	out, err = call(`{"action":"read","id":"taste.md"}`)
	if err != nil || !strings.Contains(out, "## Wording\n\n- No vibe copy (FEN-445)\n") || !strings.Contains(out, "# Recent changes\n") || !strings.Contains(out, "why: #470") {
		t.Fatalf("read = %q, %v", out, err)
	}
	if _, err := call(`{"action":"read","id":"nope"}`); err == nil || !strings.Contains(err.Error(), "no note") {
		t.Fatal(err)
	}
	if _, err := call(`{"action":"create","id":"decisions/x","title":"X","text":"body","why":"#1","sources":["NR-1"]}`); err != nil {
		t.Fatal(err)
	}
	out, _ = call(`{"action":"list","query":"body"}`)
	if out != "- decisions/x — X\n" {
		t.Fatalf("query = %q", out)
	}
	out, _ = call(`{"action":"history"}`)
	if !strings.Contains(out, "create decisions/x by owner agent: X — why: #1") || !strings.Contains(out, "append TASTE.md › Wording by owner agent") {
		t.Fatalf("history = %q", out)
	}
	if _, err := call(`{"action":"delete","id":"TASTE"}`); err == nil {
		t.Fatal("delete accepted")
	}
}

func TestTasteAndGoalShapeThePrompt(t *testing.T) {
	s, p := setup(t)
	r := Runner{Store: s}
	m, _ := s.PostMain(p.ID, "jordanlee", "hi", false)
	text := r.firstPrompt(p.ID, []board.MainMessage{m})
	if !strings.HasPrefix(text, "# The person's taste (in all projects, then this project's;") ||
		!strings.Contains(text, "## GLOBAL_TASTE (the person's taste in all their projects)\n(empty so far)\n## TASTE.md (this project's own taste; it wins over GLOBAL_TASTE where they differ)\n(empty so far)\n") {
		t.Fatalf("first prompt:\n%s", text)
	}
	if _, _, err := s.EditKnowledge(p.ID, board.KnowledgeEdit{ID: board.GlobalTasteDoc, Action: board.KnowledgeAppend, Section: "Design", Text: "- Responsive desktop", Why: "w"}); err != nil {
		t.Fatal(err)
	}
	know := r.knowledgeContext(p.ID)
	if !strings.Contains(know, "- Responsive desktop") || strings.Contains(know, "description:") {
		t.Fatalf("context:\n%s", know)
	}
	// A kept conversation gets them again only when they changed.
	c, _ := s.Main(p.ID)
	o := &ownerSession{board: r.boardContext(p.ID), knowledge: r.knowledgeDocuments(p.ID), seen: m.ID}
	m2, _ := s.PostMain(p.ID, "jordanlee", "next", false)
	if next := r.nextPrompt(p.ID, o, c, []board.MainMessage{m2}, o.board); strings.Contains(next, "taste changed since your last turn") {
		t.Fatalf("unchanged knowledge sent again:\n%s", next)
	}
	s.EditKnowledge(p.ID, board.KnowledgeEdit{ID: board.TasteDoc, Action: board.KnowledgeAppend, Section: "Design", Text: "- Restrained UI", Why: "w"})
	if next := r.nextPrompt(p.ID, o, c, []board.MainMessage{m2}, o.board); !strings.Contains(next, "taste changed since your last turn") || !strings.Contains(next, "- Restrained UI") || strings.Contains(next, "## GLOBAL_TASTE") {
		t.Fatalf("changed knowledge not sent:\n%s", next)
	}
	// A long document is cut, with a pointer to the rest.
	s.EditKnowledge(p.ID, board.KnowledgeEdit{ID: board.TasteDoc, Action: board.KnowledgeAppend, Section: "Wording", Text: strings.Repeat("- a long entry about wording\n", 400), Why: "w"})
	if know := r.knowledgeContext(p.ID); len(know) > 2*maxDocPrompt || !strings.Contains(know, "knowledge action=read id=TASTE has the rest") {
		t.Fatalf("not cut: %d bytes", len(know))
	}
	beforeTailEdit := r.knowledgeDocuments(p.ID)
	if _, _, err := s.EditKnowledge(p.ID, board.KnowledgeEdit{ID: board.TasteDoc, Action: board.KnowledgeAppend, Section: "Wording", Text: "- A new preference after the excerpt", Why: "w"}); err != nil {
		t.Fatal(err)
	}
	if delta := r.knowledgeDelta(p.ID, beforeTailEdit); !strings.Contains(delta, "Changed outside the excerpt") || strings.Contains(delta, "## AGENDA.md") {
		t.Fatalf("change beyond excerpt lost or unrelated note resent: %s", delta)
	}
}

func TestKnowledgeDeltaReplacements(t *testing.T) {
	store, project := setup(t)
	runner := Runner{Store: store}
	edit := func(id, action, text, old string) {
		t.Helper()
		_, _, err := store.EditKnowledge(project.ID, board.KnowledgeEdit{ID: id, Action: action, Section: "Wording", Text: text, Old: old, Why: "test"})
		if err != nil {
			t.Fatal(err)
		}
	}
	before := runner.knowledgeDocuments(project.ID)
	edit(board.GlobalTasteDoc, board.KnowledgeAppend, "- Use concise wording", "")
	delta := runner.knowledgeDelta(project.ID, before)
	if !strings.Contains(delta, "## GLOBAL_TASTE") || strings.Contains(delta, "## TASTE.md") || strings.Contains(delta, "## AGENDA.md") {
		t.Fatalf("global change sent unrelated notes: %s", delta)
	}
	before = runner.knowledgeDocuments(project.ID)
	edit(board.GlobalTasteDoc, board.KnowledgeReplace, "", "- Use concise wording")
	edit(board.TasteDoc, board.KnowledgeAppend, "- Show outcomes", "")
	delta = runner.knowledgeDelta(project.ID, before)
	if !strings.Contains(delta, "## GLOBAL_TASTE") || !strings.Contains(delta, "(empty so far)") || !strings.Contains(delta, "- Show outcomes") || strings.Contains(delta, "## AGENDA.md") {
		t.Fatalf("deletion or simultaneous change lost: %s", delta)
	}
	if runner.knowledgeDelta(project.ID, runner.knowledgeDocuments(project.ID)) != "" {
		t.Fatal("unchanged notes resent")
	}
	if runner.knowledgeDelta(project.ID, nil) != runner.knowledgeContext(project.ID) {
		t.Fatal("fresh context lost notes")
	}
}

// FEN-454: the global TASTE is shared by every project: an edit made from
// one project's owner agent is in another's prompt, and is logged.
func TestGlobalTasteIsShared(t *testing.T) {
	s, p := setup(t)
	q, _ := s.CreateProject(board.Project{Name: "Blog"})
	tools := Tools{Store: s, Author: "jordanlee", Project: p.ID}
	out, err := tools.Call("knowledge", json.RawMessage(`{"action":"append","id":"GLOBAL_TASTE","section":"How work is done","text":"- owner agent may mark done (#561)","why":"#563"}`))
	if err != nil || !strings.HasPrefix(out, "Added to GLOBAL_TASTE › How work is done") {
		t.Fatalf("append = %q, %v", out, err)
	}
	r := Runner{Store: s}
	if know := r.knowledgeContext(q.ID); !strings.Contains(know, "## GLOBAL_TASTE (the person's taste in all their projects)\n# Taste\n## Design\n## Wording\n## How work is done\n- owner agent may mark done (#561)\n") {
		t.Fatalf("other project's context:\n%s", know)
	}
	other := Tools{Store: s, Author: "jordanlee", Project: q.ID}
	if out, _ := other.Call("knowledge", json.RawMessage(`{"action":"history","id":"GLOBAL_TASTE"}`)); !strings.Contains(out, "append GLOBAL_TASTE › How work is done by owner agent") || !strings.Contains(out, "why: #563") {
		t.Fatalf("history = %q", out)
	}
	if out, _ := other.Call("knowledge", json.RawMessage(`{"action":"history"}`)); !strings.Contains(out, "GLOBAL_TASTE") {
		t.Fatalf("project history misses the global edit: %q", out)
	}
	// The project's TASTE is still its own.
	if _, text, _ := s.KnowledgeDoc(q.ID, board.TasteDoc); strings.Contains(text, "mark done") {
		t.Fatal("global edit landed in the project's TASTE")
	}
}

func TestSystemPromptNamesTheKnowledgeTool(t *testing.T) {
	sp := systemPrompt
	if !strings.Contains(sp, "- knowledge: ") || !strings.Contains(sp, "Taste and knowledge:") ||
		!strings.Contains(sp, "TASTE.md holds project preferences and wins conflicts") ||
		strings.Contains(sp+demandGuide, "AGENDA.md") || strings.Contains(sp+demandGuide, "GOAL") {
		t.Fatal("system prompt doesn't describe the knowledge tool")
	}
	found := false
	for _, tool := range ownerTools {
		if tool["function"].(map[string]any)["name"] == "knowledge" {
			found = true
		}
	}
	if !found {
		t.Fatal("knowledge tool not offered to the model")
	}
}

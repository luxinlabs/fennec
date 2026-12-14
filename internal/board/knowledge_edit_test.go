package board

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFixedKnowledgeIsCreatedAndKept(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject(Project{Name: "Fennec"})
	dir := s.KnowledgePath(p.ID)
	os.MkdirAll(dir, 0700)
	os.WriteFile(filepath.Join(dir, "INDEX.md"), []byte("# Index\n\n- [Old](old.md) — x\n"), 0600)
	list, err := s.Knowledge(p.ID)
	if err != nil || len(list) != 2 || list[0].ID != GlobalTasteDoc || !list[0].Global || list[1].ID != TasteDoc || list[1].Title != "TASTE.md" || list[1].Type != "Taste" || list[1].Global {
		t.Fatalf("%+v %v", list, err)
	}
	if !strings.Contains(list[1].Body, "## Design") {
		t.Fatalf("template %q", list[1].Body)
	}
	index, _ := os.ReadFile(filepath.Join(dir, "INDEX.md"))
	if !strings.HasPrefix(string(index), "# Index\n\n- [TASTE.md](TASTE.md)") || !strings.Contains(string(index), "- [Old](old.md)") {
		t.Fatalf("index %q", index)
	}
	// Deleted by hand: back on the next read, and the index isn't doubled.
	os.Remove(filepath.Join(dir, "TASTE.md"))
	if _, _, err := s.KnowledgeDoc(p.ID, "taste.md"); err != nil {
		t.Fatal(err)
	}
	index, _ = os.ReadFile(filepath.Join(dir, "INDEX.md"))
	if strings.Count(string(index), "(TASTE.md)") != 1 {
		t.Fatalf("index %q", index)
	}
	// An edit doesn't wipe what the person wrote by hand.
	os.WriteFile(filepath.Join(dir, "TASTE.md"), []byte("---\ntype: Taste\ntitle: TASTE.md\n---\n\n# Taste\n\nmine\n"), 0600)
	s.EnsureFixedKnowledge(p.ID)
	if _, text, _ := s.KnowledgeDoc(p.ID, TasteDoc); !strings.Contains(text, "mine") {
		t.Fatalf("overwritten: %q", text)
	}
}

func TestEditKnowledge(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject(Project{Name: "Fennec"})
	edit := func(e KnowledgeEdit) (Concept, KnowledgeChange, error) {
		t.Helper()
		if e.By == "" {
			e.By = "owner agent"
		}
		return s.EditKnowledge(p.ID, e)
	}
	// append to an empty section, then a second line goes right under it.
	if _, ch, err := edit(KnowledgeEdit{ID: "TASTE", Action: KnowledgeAppend, Section: "Design", Text: "- 空状态保持极简 (FEN-414)", Why: "#470"}); err != nil || ch.Before == "" || ch.Summary != "- 空状态保持极简 (FEN-414)" {
		t.Fatal(ch, err)
	}
	c, _, err := edit(KnowledgeEdit{ID: "taste", Action: KnowledgeAppend, Section: "## design", Text: "- No decorative icons", Why: "#471"})
	if err != nil || !strings.Contains(c.Body, "## Design\n\n- 空状态保持极简 (FEN-414)\n- No decorative icons\n\n## Wording\n") || c.GeneratedBy != "owner agent" {
		t.Fatalf("%q %v", c.Body, err)
	}
	// The same entry again (other list mark, case, trailing stop) is refused.
	if _, _, err := edit(KnowledgeEdit{ID: "TASTE", Action: KnowledgeAppend, Section: "Wording", Text: "* no decorative icons.", Why: "x"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate: %v", err)
	}
	// A missing section is added at the end.
	c, _, err = edit(KnowledgeEdit{ID: "TASTE", Action: KnowledgeAppend, Section: "Users", Text: "Solo developers", Why: "#3"})
	if err != nil || !strings.HasSuffix(c.Body, "## Rejected proposals\n\n## Users\n\nSolo developers\n") {
		t.Fatalf("%q %v", c.Body, err)
	}
	// replace: exact and unique, or refused; empty text removes the line.
	if _, _, err := edit(KnowledgeEdit{ID: "TASTE", Action: KnowledgeReplace, Old: "nope", Text: "x", Why: "y"}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	c, _, err = edit(KnowledgeEdit{ID: "TASTE", Action: KnowledgeReplace, Old: "- No decorative icons", Text: "- No decorative icons or emoji", Why: "#480"})
	if err != nil || !strings.Contains(c.Body, "- No decorative icons or emoji\n") {
		t.Fatal(c.Body, err)
	}
	c, _, err = edit(KnowledgeEdit{ID: "TASTE", Action: KnowledgeReplace, Old: "- No decorative icons or emoji", Why: "#481 changed their mind"})
	if err != nil || strings.Contains(c.Body, "decorative") || !strings.Contains(c.Body, "(FEN-414)\n\n## Wording") {
		t.Fatalf("%q %v", c.Body, err)
	}
	// replace_section rewrites one section only.
	c, _, err = edit(KnowledgeEdit{ID: "TASTE", Action: KnowledgeReplaceSection, Section: "Wording", Text: "- Owner agent learns taste\n- Idle CPU", Why: "#490"})
	if err != nil || !strings.Contains(c.Body, "## Wording\n\n- Owner agent learns taste\n- Idle CPU\n\n## How work is done") || !strings.Contains(c.Body, "Solo developers") {
		t.Fatalf("%q %v", c.Body, err)
	}
	if _, _, err := edit(KnowledgeEdit{ID: "TASTE", Action: KnowledgeReplaceSection, Section: "Nope", Text: "x", Why: "y"}); !errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "Design") {
		t.Fatal(err)
	}
	// Fixed documents keep their title; nothing rewrites a whole existing one.
	if _, _, err := edit(KnowledgeEdit{ID: "TASTE", Action: KnowledgeSet, Title: "Goals", Why: "y"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, _, err := edit(KnowledgeEdit{ID: "TASTE", Action: KnowledgeCreate, Title: "x", Text: "y", Why: "y"}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	// create an ordinary note, listed in INDEX.md; then set its fields.
	os.WriteFile(filepath.Join(s.KnowledgePath(p.ID), "INDEX.md"), []byte("# Index\n"), 0600)
	c, ch, err := edit(KnowledgeEdit{ID: "decisions/no-toasts", Action: KnowledgeCreate, Title: "No toasts: threads go to the owner agent", Description: "Why there are no toasts", Text: "Toasts were removed.", Sources: []string{"FEN-312"}, Why: "#500"})
	if err != nil || ch.Before != "" || c.Title != "No toasts: threads go to the owner agent" || c.Type != "Note" || strings.Join(c.Sources, ",") != "FEN-312" || strings.TrimLeft(c.Body, "\n") != "# No toasts: threads go to the owner agent\n\nToasts were removed.\n" {
		t.Fatalf("%+v %v", c, err)
	}
	c, _, err = edit(KnowledgeEdit{ID: "decisions/no-toasts", Action: KnowledgeSet, Status: "deprecated", Tags: []string{"desktop", "notices"}, Why: "#510"})
	if err != nil || c.Status != "deprecated" || strings.Join(c.Tags, ",") != "desktop,notices" || c.Title != "No toasts: threads go to the owner agent" {
		t.Fatalf("%+v %v", c, err)
	}
	if _, _, err := edit(KnowledgeEdit{ID: "../etc/passwd", Action: KnowledgeCreate, Title: "x", Text: "y"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	index, _ := os.ReadFile(filepath.Join(s.KnowledgePath(p.ID), "INDEX.md"))
	if !strings.Contains(string(index), "- [No toasts: threads go to the owner agent](decisions/no-toasts.md) — Why there are no toasts") {
		t.Fatalf("index %q", index)
	}
	// The log and the snapshots: every edit, with its reason; the list shows
	// a document's newest first; snapshots aren't listed as notes.
	changes, err := s.KnowledgeChanges(p.ID, "TASTE.md")
	if err != nil || len(changes) != 6 || changes[0].Why != "#470" || changes[4].Summary != "removed: - No decorative icons or emoji" {
		t.Fatalf("%+v %v", changes, err)
	}
	before, err := os.ReadFile(filepath.Join(s.KnowledgePath(p.ID), filepath.FromSlash(changes[4].Before)))
	if err != nil || !strings.Contains(string(before), "- No decorative icons or emoji") {
		t.Fatalf("snapshot %q %v", before, err)
	}
	list, _ := s.Knowledge(p.ID)
	if len(list) != 3 || len(list[1].Changes) != 6 || list[1].Changes[0].Why != "#490" {
		t.Fatalf("%+v", list)
	}
}

func TestEditKnowledgeKeepsForeignFrontMatter(t *testing.T) {
	s := testStore(t)
	p, _ := s.CreateProject(Project{Name: "Fennec"})
	os.MkdirAll(s.KnowledgePath(p.ID), 0700)
	os.WriteFile(filepath.Join(s.KnowledgePath(p.ID), "note.md"), []byte("---\ntype: Decision\ntitle: A note\ngenerated_by: claude\ncustom:\n  nested: kept\n---\n# A note\n\n```\n## not a heading\n```\n\n## Real\n\ntext\n"), 0600)
	c, _, err := s.EditKnowledge(p.ID, KnowledgeEdit{ID: "note", Action: KnowledgeAppend, Section: "Real", Text: "more", Why: "w", By: "owner agent"})
	if err != nil {
		t.Fatal(err)
	}
	_, text, _ := s.KnowledgeDoc(p.ID, "note")
	if !strings.Contains(text, "custom:\n  nested: kept") || strings.Contains(text, "generated_by") || c.GeneratedBy != "owner agent" ||
		!strings.Contains(text, "## Real\n\ntext\n\nmore\n") || c.Type != "Decision" {
		t.Fatalf("%q", text)
	}
	if _, _, err := s.EditKnowledge(p.ID, KnowledgeEdit{ID: "note", Action: KnowledgeReplaceSection, Section: "not a heading", Text: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("heading inside a code block: %v", err)
	}
}

// FEN-454: the global TASTE lives outside every project, in the account's
// own folder; each project lists it first; edits are logged there; the
// person can rewrite it whole.
func TestGlobalTaste(t *testing.T) {
	s := testStore(t)
	a, _ := s.CreateProject(Project{Name: "Fennec"})
	b, _ := s.CreateProject(Project{Name: "Blog"})
	if _, _, err := s.EditKnowledge(a.ID, KnowledgeEdit{ID: "global_taste", Action: KnowledgeAppend, Section: "How work is done", Text: "- May mark done without asking (#561)", Why: "#563", By: "owner agent"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(s.Root(), "knowledge", "TASTE.md"))
	if err != nil || !strings.Contains(string(data), "- May mark done without asking (#561)") || !strings.Contains(string(data), "tags: [fixed, global]") {
		t.Fatalf("%q %v", data, err)
	}
	if _, text, _ := s.KnowledgeDoc(a.ID, TasteDoc); strings.Contains(text, "mark done") {
		t.Fatal("landed in the project's TASTE")
	}
	list, _ := s.Knowledge(b.ID)
	if len(list) != 2 || list[0].ID != GlobalTasteDoc || !list[0].Global || !list[0].Fixed || !strings.Contains(list[0].Body, "May mark done") || len(list[0].Changes) != 1 || list[0].Changes[0].Why != "#563" {
		t.Fatalf("%+v", list)
	}
	// It can't be renamed or created again.
	if _, _, err := s.EditKnowledge(b.ID, KnowledgeEdit{ID: GlobalTasteDoc, Action: KnowledgeSet, Title: "x", Why: "w"}); err == nil {
		t.Fatal("renamed")
	}
	if _, _, err := s.EditKnowledge(b.ID, KnowledgeEdit{ID: GlobalTasteDoc, Action: KnowledgeCreate, Title: "x", Text: "y", Why: "w"}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	// A whole rewrite (the store action FEN-454 added for people).
	c, ch, err := s.EditKnowledge(b.ID, KnowledgeEdit{ID: GlobalTasteDoc, Action: KnowledgeRewrite, Text: "# Taste\n\n## Wording\n\n- Follow my language\n", Why: "edited in Fennec", By: "human:jordanlee"})
	if err != nil || !strings.Contains(c.Body, "- Follow my language") || strings.Contains(c.Body, "mark done") || !strings.Contains(ch.Summary, "+ - Follow my language") || !strings.Contains(ch.Summary, "− - May mark done") || ch.Before == "" {
		t.Fatalf("%+v %+v %v", c, ch, err)
	}
	if _, text, _ := s.KnowledgeDoc(a.ID, GlobalTasteDoc); !strings.HasPrefix(text, "---\ntype: Taste\n") {
		t.Fatalf("front matter lost: %q", text)
	}
	if changes, _ := s.KnowledgeChanges(a.ID, ""); len(changes) != 2 || changes[1].By != "human:jordanlee" {
		t.Fatalf("%+v", changes)
	}
}

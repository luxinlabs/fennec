package owner

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"fennec/internal/board"
)

// Knowledge (FEN-449): the owner agent reads and keeps up the project's
// knowledge bundle, above all its two fixed documents, TASTE.md (how the
// person likes things done) and AGENDA.md (FEN-470, in place of GOAL.md:
// the project's direction, what is in focus, routines, loose ends, what is
// not now; the owner agent works from it). Both are in every first prompt (knowledgeContext), so they
// shape what it does; a kept conversation is given them again only when
// they changed. Edits are targeted (board.EditKnowledge): nothing rewrites a
// whole document, each edit is logged with its reason, and the text before
// it is kept.
//
// FEN-454: above both sits the global TASTE (id GLOBAL_TASTE), the
// account's TASTE.md shared by every project: preferences that hold
// wherever the person works (authorisation, the way work is done,
// wording). It comes first in the prompt; the project's TASTE.md wins
// where they differ.

var knowledgeTool = map[string]any{
	"name":        "knowledge",
	"description": "Read/edit project knowledge (GLOBAL_TASTE, TASTE, AGENDA, other notes). Actions: list (optional query), read (paginated via offset/limit), history, append, replace, replace_section, set (status=deprecated retires), create. Edits require why; duplicates refused; no delete/rename of fixed notes.",
	"inputSchema": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"action":      map[string]any{"type": "string", "enum": []string{"list", "read", "history", "append", "replace", "replace_section", "set", "create"}},
			"id":          map[string]any{"type": "string", "description": "GLOBAL_TASTE, TASTE, AGENDA, or note id from list."},
			"query":       map[string]any{"type": "string", "description": "list: match all words in title/description/text."},
			"offset":      map[string]any{"type": "integer", "description": "read: 1-based starting line."},
			"limit":       map[string]any{"type": "integer", "description": "read: max lines (default 300)."},
			"section":     map[string]any{"type": "string", "description": "append/replace_section: heading without #s."},
			"text":        map[string]any{"type": "string", "description": "append/replace/replace_section/create: Markdown content (empty removes in replace)."},
			"old":         map[string]any{"type": "string", "description": "replace: exact unique passage to replace."},
			"why":         map[string]any{"type": "string", "description": "Edits: one-line reason with source (#N or FEN-N)."},
			"title":       map[string]any{"type": "string", "description": "create/set: title."},
			"description": map[string]any{"type": "string", "description": "create/set: one-line summary."},
			"type":        map[string]any{"type": "string", "description": "create/set: Decision, Playbook, Note, etc."},
			"status":      map[string]any{"type": "string", "description": "set: deprecated retires a note."},
			"tags":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"sources":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "create/set: source threads/messages."},
		},
		"required":             []string{"action"},
		"additionalProperties": false,
	},
}

// ownerBy is who the owner agent's knowledge edits are by.
const ownerBy = "owner agent"

const knowledgeReadLines = 300

type knowledgeInput struct {
	Action, ID, Query, Section, Text, Old, Why string
	Title, Description, Type, Status           string
	Tags, Sources                              []string
	Offset, Limit                              int
}

func (t Tools) knowledge(raw json.RawMessage) (string, error) {
	var in knowledgeInput
	if json.Unmarshal(raw, &in) != nil {
		return "", errors.New("invalid arguments")
	}
	switch in.Action {
	case "list":
		list, err := t.Store.Knowledge(t.Project)
		if err != nil {
			return "", err
		}
		return listKnowledge(list, in.Query), nil
	case "read":
		if strings.TrimSpace(in.ID) == "" {
			return "", errors.New("read needs id")
		}
		c, text, err := t.Store.KnowledgeDoc(t.Project, in.ID)
		if errors.Is(err, board.ErrNotFound) {
			return "", fmt.Errorf("no note %q; action=list shows them", in.ID)
		}
		if err != nil {
			return "", err
		}
		var b strings.Builder
		b.WriteString(pageKnowledgeText(text, in.Offset, in.Limit))
		if c.ID == board.AgendaDoc {
			fmt.Fprintf(&b, "\n\nreview_revision: %s\n", board.AgendaReviewRevision(c.Body))
		}
		if changes, err := t.Store.KnowledgeChanges(t.Project, c.ID); err == nil && len(changes) > 0 {
			b.WriteString("\n\n# Recent changes\n")
			writeChanges(&b, changes, 5, t.zone())
		}
		return b.String(), nil
	case "history":
		changes, err := t.Store.KnowledgeChanges(t.Project, in.ID)
		if err != nil {
			return "", err
		}
		if len(changes) == 0 {
			return "No edits logged yet.", nil
		}
		var b strings.Builder
		writeChanges(&b, changes, 20, t.zone())
		return b.String(), nil
	case board.KnowledgeAppend, board.KnowledgeReplace, board.KnowledgeReplaceSection, board.KnowledgeSet, board.KnowledgeCreate:
		if strings.TrimSpace(in.ID) == "" {
			return "", errors.New(in.Action + " needs id")
		}
		if strings.TrimSpace(in.Why) == "" {
			return "", errors.New(in.Action + " needs why: what the person said or did that this records, and where (message #N or thread)")
		}
		e := board.KnowledgeEdit{ID: in.ID, Action: in.Action, Section: in.Section, Text: in.Text, Old: in.Old,
			Type: in.Type, Title: in.Title, Description: in.Description, Status: in.Status, Why: in.Why, By: ownerBy}
		var probe struct{ Tags, Sources *[]string }
		json.Unmarshal(raw, &probe)
		if probe.Tags != nil {
			e.Tags = append([]string{}, in.Tags...)
		}
		if probe.Sources != nil {
			e.Sources = append([]string{}, in.Sources...)
		}
		c, change, err := t.Store.EditKnowledge(t.Project, e)
		if err != nil {
			return "", err
		}
		patrolKnowledgeSeen(t.Store, t.Project)
		// FEN-1238: once a project's AGENDA.md has passed roadmap-v2 review,
		// keep a.Reviewed in sync with subsequent well-formed edits by the
		// owner so normal Roadmap updates do not re-trigger format rewrites.
		if c.ID == board.AgendaDoc && board.AgendaOldFormat(c.Body) == "" {
			if book, bookErr := t.Store.WatcherBook(t.Project); bookErr == nil && book.Agenda != nil && strings.HasPrefix(book.Agenda.Reviewed, board.AgendaReviewVersion) {
				rev := board.AgendaReviewRevision(c.Body)
				_, _ = t.Store.ChangeAgenda(t.Project, func(agenda *board.AgendaBook) error {
					if strings.HasPrefix(agenda.Reviewed, board.AgendaReviewVersion) {
						agenda.Reviewed = rev
					}
					return nil
				})
			}
		}
		where := docName(c.ID)
		if change.Section != "" {
			where += " › " + change.Section
		}
		verb := map[string]string{board.KnowledgeAppend: "Added to", board.KnowledgeReplace: "Edited", board.KnowledgeReplaceSection: "Rewrote",
			board.KnowledgeSet: "Updated", board.KnowledgeCreate: "Created"}[in.Action]
		return fmt.Sprintf("%s %s (%s). Logged with your reason; the person sees the change in Knowledge.", verb, where, change.Summary), nil
	}
	return "", errors.New("action is list, read, history, append, replace, replace_section, set or create")
}

// docName is how a note is named to the agent: TASTE.md, GLOBAL_TASTE, or
// its id.
func docName(id string) string {
	if id == board.GlobalTasteDoc {
		return id
	}
	if board.IsFixedKnowledge(id) {
		return id + ".md"
	}
	return id
}

func listKnowledge(list []board.Concept, query string) string {
	words := strings.Fields(strings.ToLower(query))
	var b strings.Builder
	n := 0
	for _, c := range list {
		hay := strings.ToLower(c.ID + " " + c.Title + " " + c.Description + " " + c.Body)
		match := true
		for _, w := range words {
			match = match && strings.Contains(hay, w)
		}
		if !match {
			continue
		}
		n++
		fmt.Fprintf(&b, "- %s — %s", docName(c.ID), oneLine(c.Title, 100))
		if c.Global {
			b.WriteString(" (fixed; shared by all projects)")
		} else if c.Fixed {
			b.WriteString(" (fixed)")
		}
		if c.Status == "deprecated" {
			b.WriteString(" (deprecated)")
		}
		b.WriteString("\n")
	}
	if n == 0 {
		if query != "" {
			return fmt.Sprintf("No note matches %q.", query)
		}
		return "No notes yet."
	}
	return b.String()
}

// writeChanges writes the newest max of changes, newest first.
func writeChanges(b *strings.Builder, changes []board.KnowledgeChange, max int, loc *time.Location) {
	for i := len(changes) - 1; i >= 0 && i >= len(changes)-max; i-- {
		c := changes[i]
		where := docName(c.ID)
		if c.Section != "" {
			where += " › " + c.Section
		}
		fmt.Fprintf(b, "- %s %s %s by %s: %s", stamp(c.At, loc, "2006-01-02 15:04"), c.Action, where, c.By, c.Summary)
		if c.Why != "" {
			fmt.Fprintf(b, " — why: %s", c.Why)
		}
		b.WriteString("\n")
	}
}

// pageKnowledgeText paginates a knowledge note to at most knowledgeReadLines
// lines and historyMaxOutput bytes so reading a huge note (e.g. 40+ KB) does
// not blow up the conversation context (FEN-959).
func pageKnowledgeText(text string, offset, limit int) string {
	if offset <= 1 && limit <= 0 && len(text) <= historyMaxOutput {
		return text
	}
	lines := strings.Split(text, "\n")
	total := len(lines)
	if offset < 1 {
		offset = 1
	}
	if offset > total {
		return fmt.Sprintf("(past end: %d lines total)", total)
	}
	if limit <= 0 {
		limit = knowledgeReadLines
	}
	var b strings.Builder
	end := offset - 1
	for i := offset - 1; i < total && (i-(offset-1)) < limit; i++ {
		line := lines[i]
		add := len(line)
		if b.Len() > 0 {
			add++
		}
		if b.Len() > 0 && b.Len()+add > historyMaxOutput {
			break
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
		end = i + 1
	}
	if end < total {
		fmt.Fprintf(&b, "\n… (lines %d–%d of %d; pass offset=%d to read more)", offset, end, total, end+1)
	}
	return b.String()
}

// maxDocPrompt caps each fixed document in the prompt; the agent reads the
// rest with the knowledge tool. The taste notes get less (FEN-1108): they
// ride on every model call, and AGENDA keeps the full cap because work
// sessions dispatch from it.
const (
	maxDocPrompt   = 6000
	maxTastePrompt = 4500
)

type knowledgeDocument struct {
	id, source, prompt string
}

// knowledgeContext is the global TASTE, TASTE.md and AGENDA.md for the
// prompt: their bodies without front matter or blank lines, each capped.
// Reading them costs three small file reads per run.
func (r Runner) knowledgeContext(project string) string {
	var b strings.Builder
	for _, document := range r.knowledgeDocuments(project) {
		b.WriteString(document.prompt)
	}
	return b.String()
}

func (r Runner) knowledgeDocuments(project string) []knowledgeDocument {
	var documents []knowledgeDocument
	for _, id := range append([]string{board.GlobalTasteDoc}, board.FixedKnowledge...) {
		var b strings.Builder
		c, _, err := r.Store.KnowledgeDoc(project, id)
		if err != nil {
			continue
		}
		var lines []string
		entries := 0
		for _, l := range strings.Split(c.Body, "\n") {
			t := strings.TrimRight(l, " \t")
			if strings.TrimSpace(t) == "" {
				continue
			}
			if !strings.HasPrefix(t, "#") {
				entries++
			}
			lines = append(lines, t)
		}
		switch id {
		case board.GlobalTasteDoc:
			b.WriteString("## GLOBAL_TASTE (the person's taste in all their projects)\n")
		case board.TasteDoc:
			b.WriteString("## TASTE.md (this project's own taste; it wins over GLOBAL_TASTE where they differ)\n")
		case board.AgendaDoc:
			b.WriteString("## AGENDA.md (your agenda for this project)\n")
		default:
			fmt.Fprintf(&b, "## %s.md\n", id)
		}
		if entries == 0 {
			b.WriteString("(empty so far)\n")
			documents = append(documents, knowledgeDocument{id, c.Body, b.String()})
			continue
		}
		text := strings.Join(lines, "\n")
		limit := maxDocPrompt
		if id == board.GlobalTasteDoc || id == board.TasteDoc {
			limit = maxTastePrompt
		}
		if len(text) > limit {
			cut := strings.LastIndexByte(text[:limit], '\n')
			if cut < 0 {
				cut = limit
			}
			text = strings.ToValidUTF8(text[:cut], "") + fmt.Sprintf("\n… (cut; knowledge action=read id=%s has the rest)", id)
		}
		b.WriteString(text + "\n")
		documents = append(documents, knowledgeDocument{id, c.Body, b.String()})
	}
	return documents
}

func (r Runner) knowledgeDelta(project string, previous []knowledgeDocument) string {
	prevByID := make(map[string]knowledgeDocument, len(previous))
	for _, old := range previous {
		prevByID[old.id] = old
	}
	var changed strings.Builder
	for _, document := range r.knowledgeDocuments(project) {
		old, had := prevByID[document.id]
		if had && old == document {
			continue
		}
		if had && old.prompt == document.prompt {
			// FEN-604: change was outside the prompt excerpt; do not resend
			// the identical 6 KB excerpt.
			head, _, _ := strings.Cut(document.prompt, "\n")
			fmt.Fprintf(&changed, "%s\n(Changed outside the excerpt; knowledge action=read id=%s has the complete current text.)\n", head, document.id)
			continue
		}
		if had && !strings.Contains(old.prompt, "(empty so far)") && !strings.Contains(document.prompt, "(empty so far)") {
			if diff := knowledgePromptDiff(old.prompt, document.prompt); diff != "" && len(diff) < len(document.prompt)/2 {
				changed.WriteString(diff)
				continue
			}
		}
		changed.WriteString(document.prompt)
	}
	return changed.String()
}

// knowledgePromptDiff returns a compact line-level diff between two prompt
// excerpts (keeping the document heading and nearest section heading for each
// changed line) so a one-line AGENDA/TASTE edit does not resend 6 KB (FEN-604).
func knowledgePromptDiff(oldPrompt, newPrompt string) string {
	oldLines := strings.Split(strings.TrimRight(oldPrompt, "\n"), "\n")
	newLines := strings.Split(strings.TrimRight(newPrompt, "\n"), "\n")
	if len(oldLines) == 0 || len(newLines) == 0 {
		return ""
	}
	head := newLines[0]
	oldCounts := make(map[string]int, len(oldLines))
	for _, l := range oldLines[1:] {
		oldCounts[l]++
	}
	newCounts := make(map[string]int, len(newLines))
	for _, l := range newLines[1:] {
		newCounts[l]++
	}
	var removed, added []string
	oldRemaining := make(map[string]int, len(newCounts))
	for k, v := range newCounts {
		oldRemaining[k] = v
	}
	for _, l := range oldLines[1:] {
		if oldRemaining[l] > 0 {
			oldRemaining[l]--
		} else {
			removed = append(removed, l)
		}
	}
	newRemaining := make(map[string]int, len(oldCounts))
	for k, v := range oldCounts {
		newRemaining[k] = v
	}
	section := ""
	lastAddedSection := ""
	for _, l := range newLines[1:] {
		if strings.HasPrefix(l, "#") {
			section = l
		}
		if newRemaining[l] > 0 {
			newRemaining[l]--
		} else {
			if section != "" && section != lastAddedSection && section != l {
				added = append(added, section)
				lastAddedSection = section
			}
			added = append(added, "+ "+l)
		}
	}
	if len(removed) == 0 && len(added) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s (changed lines since your last turn; unchanged lines still apply)\n", head)
	for _, l := range removed {
		fmt.Fprintf(&b, "- %s\n", l)
	}
	for _, l := range added {
		b.WriteString(l + "\n")
	}
	return b.String()
}

func init() {
	toolList = append(toolList, knowledgeTool)
	ownerTools = append(ownerTools, map[string]any{"type": "function", "function": map[string]any{
		"name": knowledgeTool["name"], "description": knowledgeTool["description"], "parameters": knowledgeTool["inputSchema"],
	}})
}

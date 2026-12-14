package board

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// FEN-449: every project's knowledge bundle has two fixed documents,
// TASTE.md (how the person likes things done) and AGENDA.md (FEN-470, in
// place of GOAL.md: what the project is for and what is being worked on:
// Goal, Recently done, Now, Next, Later since FEN-484). They are created from a
// template when missing, can't be deleted or renamed through Fennec, and
// are listed first.
// The owner agent edits them, and any other note, with targeted edits
// (EditKnowledge); each edit is logged with its reason, and the text before
// it is kept, so the person can see what changed and why.

// Fixed knowledge documents, in the order they are listed.
const (
	TasteDoc = "TASTE"
	// AgendaDoc (FEN-470) is the project's agenda: the direction the person
	// set, the one or two things in focus (each with a number and a
	// target), routines, loose ends and what is not now. The owner agent
	// keeps it and works from it; Desktop shows it beside the channel. The
	// name the person sees is the desktop.agenda string; this is the file.
	AgendaDoc = "AGENDA"
	// legacyGoalDoc is the note AGENDA.md replaced (FEN-449's GOAL.md). An
	// existing GOAL.md is moved into AGENDA.md (migrateGoal), and the id
	// still names the agenda, for agents that learnt the old name.
	legacyGoalDoc = "GOAL"
	// GlobalTasteDoc (FEN-454) is the account's TASTE.md, shared by every
	// project: how the person likes things wherever they work
	// (authorisation, the way work is done, wording). It lives outside any
	// project, at <board>/knowledge/TASTE.md, and every project's knowledge
	// lists it under this id. A project's own TASTE.md wins where they
	// differ.
	GlobalTasteDoc = "GLOBAL_TASTE"
)

// FixedKnowledge lists the project's fixed documents' IDs in display order.
// The global TASTE (GlobalTasteDoc) is listed before them.
var FixedKnowledge = []string{TasteDoc, AgendaDoc}

// IsFixedKnowledge reports whether id is one of the fixed documents, the
// global TASTE included.
func IsFixedKnowledge(id string) bool {
	return id == TasteDoc || id == AgendaDoc || id == GlobalTasteDoc
}

var fixedTemplates = map[string]struct {
	description, heading string
	sections             []string
}{
	TasteDoc: {
		description: "How the person likes things done: design, wording, and the way work is done. Agents read it before UI or copy work; the owner agent keeps it up to date from what the person says and rejects.",
		heading:     "Taste",
		sections:    []string{"Design", "Wording", "How work is done", "Rejected proposals"},
	},
	AgendaDoc: {
		description: "The project's Roadmap in three sections: Goals (human-written direction), Working (active outcomes and threads), and Next (queued and deferred work).",
		heading:     "Agenda",
		// sections: AgendaTitles, in the person's language (FEN-484).
	},
	GlobalTasteDoc: {
		description: "How the person likes things in every project: authorisation, the way work is done, wording. Every project's owner agent reads it before the project's own TASTE.md, which wins where they differ.",
		heading:     "Taste",
		sections:    []string{"Design", "Wording", "How work is done"},
	},
}

// knowledgeMu serialises Fennec's own writes to knowledge bundles (agents in
// threads write files directly; an edit reads the file fresh each time).
var knowledgeMu sync.Mutex

// fixedTemplate is a fixed document's empty template; lang is the
// person's language, for the agenda's section titles (FEN-484).
func fixedTemplate(id string, now time.Time, lang string) string {
	var b strings.Builder
	b.WriteString(fixedTemplateHead(id, now))
	sections := fixedTemplates[id].sections
	if id == AgendaDoc {
		sections = AgendaTitles(lang)
	}
	for _, s := range sections {
		fmt.Fprintf(&b, "\n## %s\n", s)
	}
	return b.String()
}

// fixedTemplateHead is a fixed document's front matter and title.
func fixedTemplateHead(id string, now time.Time) string {
	t := fixedTemplates[id]
	var b strings.Builder
	file, tags := id, "[fixed]"
	if id == GlobalTasteDoc {
		file, tags = TasteDoc, "[fixed, global]"
	}
	fmt.Fprintf(&b, "---\ntype: %s\ntitle: %s.md\ndescription: %s\ntags: %s\ngenerated: {by: fennec, at: %s}\n---\n\n# %s\n",
		map[string]string{TasteDoc: "Taste", AgendaDoc: "Agenda", GlobalTasteDoc: "Taste"}[id], file, quoteYAML(t.description), tags, now.UTC().Format(time.RFC3339), t.heading)
	return b.String()
}

// EnsureFixedKnowledge creates the project's fixed documents that are
// missing (or were deleted) and lists them in the bundle's INDEX.md when it
// has one. It costs two stats when they exist.
func (s Store) EnsureFixedKnowledge(project string) error {
	dir := s.knowledgeDir(project)
	var missing []string
	for _, id := range FixedKnowledge {
		if _, err := os.Lstat(filepath.Join(dir, id+".md")); errors.Is(err, os.ErrNotExist) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	lang := ""
	if slices.Contains(missing, AgendaDoc) {
		lang = s.agendaLang(project)
	}
	knowledgeMu.Lock()
	defer knowledgeMu.Unlock()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	now := s.now()
	for _, id := range missing {
		path := filepath.Join(dir, id+".md")
		if id == AgendaDoc {
			if moved, err := migrateGoal(dir, now, lang); err != nil || moved {
				if err != nil {
					return err
				}
				continue
			}
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, err = f.WriteString(fixedTemplate(id, now, lang))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return indexFixed(dir)
}

// migrateGoal moves a GOAL.md written before FEN-470 into a new AGENDA.md:
// its sections go where agendaFromGoal puts them, and the owner agent then
// rewrites the agenda into the format (FEN-484). GOAL.md's text is
// kept in .history/GOAL/, it leaves INDEX.md, and the move is logged on
// AGENDA. It reports whether there was a GOAL.md to move. The caller holds
// knowledgeMu.
func migrateGoal(dir string, now time.Time, lang string) (bool, error) {
	old := filepath.Join(dir, legacyGoalDoc+".md")
	data, err := os.ReadFile(old)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	text := agendaFromGoal(strings.ReplaceAll(string(data), "\r\n", "\n"), now, lang)
	f, err := os.OpenFile(filepath.Join(dir, AgendaDoc+".md"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	snap, err := snapshotKnowledge(dir, legacyGoalDoc, data, now)
	if err != nil {
		return true, err
	}
	if err := os.Remove(old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return true, err
	}
	if index, err := os.ReadFile(filepath.Join(dir, "INDEX.md")); err == nil {
		var keep []string
		for _, l := range strings.Split(string(index), "\n") {
			if !strings.Contains(l, "("+legacyGoalDoc+".md)") {
				keep = append(keep, l)
			}
		}
		if err := writeAtomic(filepath.Join(dir, "INDEX.md"), []byte(strings.Join(keep, "\n"))); err != nil {
			return true, err
		}
	}
	return true, appendChange(dir, KnowledgeChange{At: now, By: "fennec", ID: AgendaDoc, Action: KnowledgeCreate,
		Summary: "created from the earlier goal note", Why: "FEN-470", Before: snap})
}

// agendaFromGoal is AGENDA.md made from GOAL.md's text (migrateGoal), in
// the agenda's sections (FEN-484): "What the project is for" goes to Goal,
// "Current priorities" to Now (as tasks), "Not now" to Later, and any other
// section is kept under its own heading after them.
func agendaFromGoal(goal string, now time.Time, lang string) string {
	_, body, ok := splitFrontMatter(goal)
	if !ok {
		body = goal
	}
	titles := AgendaTitles(lang)
	title := map[string]string{}
	for i, r := range agendaRoles {
		title[r] = titles[i]
	}
	// Each section's chunks: a GOAL.md section moved into it is one.
	content := map[string][]string{}
	var extra []string // other sections, in their order
	section, role := title[AgendaGoal], AgendaGoal
	chunk := []string{}
	flush := func() {
		if text := strings.Trim(strings.Join(chunk, "\n"), "\n"); strings.TrimSpace(text) != "" {
			content[section] = append(content[section], text)
		}
		chunk = nil
	}
	for _, l := range strings.Split(body, "\n") {
		if m := headingRE.FindStringSubmatch(l); m != nil && len(m[1]) <= 2 {
			if len(m[1]) == 1 {
				continue // "# Goal"
			}
			flush()
			name := strings.TrimSpace(m[2])
			if role, _ = AgendaRole(name); role != "" {
				section = title[role]
			} else {
				section = name
				if !slices.Contains(extra, name) {
					extra = append(extra, name)
				}
			}
			continue
		}
		// Priorities, Working and Next are tasks.
		if role == AgendaNow || role == AgendaWorking || role == AgendaNext {
			if _, task, _, item := AgendaItem(l); item && !task {
				t := strings.TrimLeft(l, " \t")
				l = l[:len(l)-len(t)] + "- [ ] " + strings.TrimSpace(t[1:])
			}
		}
		chunk = append(chunk, l)
	}
	flush()
	var b strings.Builder
	b.WriteString(strings.TrimRight(fixedTemplateHead(AgendaDoc, now), "\n") + "\n")
	for _, name := range append(append([]string{}, titles...), extra...) {
		fmt.Fprintf(&b, "\n## %s\n", name)
		if len(content[name]) > 0 {
			b.WriteString("\n" + strings.Join(content[name], "\n") + "\n")
		}
	}
	return b.String()
}

// GlobalKnowledgePath is the account's own knowledge folder, shared by all
// projects: <board>/knowledge, holding the global TASTE.md (FEN-454), its
// change log and history.
func (s Store) GlobalKnowledgePath() string { return filepath.Join(s.root(), "knowledge") }

// EnsureGlobalTaste creates the global TASTE.md from its template when it
// is missing. It costs a stat when it exists.
func (s Store) EnsureGlobalTaste() error {
	dir := s.GlobalKnowledgePath()
	path := filepath.Join(dir, TasteDoc+".md")
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	knowledgeMu.Lock()
	defer knowledgeMu.Unlock()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(fixedTemplate(GlobalTasteDoc, s.now(), ""))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// knowledgeFile is where a document of a project's knowledge is: the
// bundle's folder and the document's path in it. The global TASTE is in the
// account's folder, as TASTE.md.
func (s Store) knowledgeFile(project, id string) (dir, path string) {
	if id == GlobalTasteDoc {
		dir = s.GlobalKnowledgePath()
		return dir, filepath.Join(dir, TasteDoc+".md")
	}
	dir = s.knowledgeDir(project)
	return dir, filepath.Join(dir, filepath.FromSlash(id)+".md")
}

// ensureFixed creates the fixed document id when it is missing.
func (s Store) ensureFixed(project, id string) error {
	if id == GlobalTasteDoc {
		return s.EnsureGlobalTaste()
	}
	return s.EnsureFixedKnowledge(project)
}

// indexFixed puts the fixed documents at the top of an existing INDEX.md.
func indexFixed(dir string) error {
	path := filepath.Join(dir, "INDEX.md")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	text := string(data)
	var add []string
	for _, id := range FixedKnowledge {
		if !strings.Contains(text, "("+id+".md)") {
			add = append(add, fmt.Sprintf("- [%s.md](%s.md) — %s", id, id, fixedTemplates[id].description))
		}
	}
	if len(add) == 0 {
		return nil
	}
	lines := strings.Split(text, "\n")
	at := 0
	for i, l := range lines {
		if strings.HasPrefix(l, "- ") {
			at = i
			break
		}
		at = i + 1
	}
	out := append(append(append([]string{}, lines[:at]...), add...), lines[at:]...)
	return writeAtomic(path, []byte(strings.Join(out, "\n")))
}

// A KnowledgeChange is one logged edit of a knowledge document.
type KnowledgeChange struct {
	At      time.Time `json:"at"`
	By      string    `json:"by"`
	ID      string    `json:"id"`
	Action  string    `json:"action"`
	Section string    `json:"section,omitempty"`
	// Summary is what changed, short: the added line, or old → new.
	Summary string `json:"summary"`
	Why     string `json:"why,omitempty"`
	// Before names the snapshot of the document before the edit, under
	// .history/<id>/ in the bundle ("" for a created document).
	Before string `json:"before,omitempty"`
}

// Knowledge edit actions.
const (
	KnowledgeCreate         = "create"
	KnowledgeAppend         = "append"
	KnowledgeReplace        = "replace"
	KnowledgeReplaceSection = "replace_section"
	KnowledgeSet            = "set"
	// KnowledgeRewrite replaces a document's whole body, front matter kept.
	// FEN-454 added it for the person's edits on the Knowledge page, which
	// FEN-916 removed with its HTTP route; agents make targeted edits.
	KnowledgeRewrite = "rewrite"
)

// A KnowledgeEdit is a targeted change to one knowledge document. Nothing
// rewrites a whole existing document: append adds to a section, replace
// swaps one exact passage, replace_section rewrites one section, set changes
// front matter fields, and create only makes a new document.
type KnowledgeEdit struct {
	ID     string
	Action string
	// Section is a "## " heading of the document (append, replace_section).
	Section string
	// Text is what to add or put in (append, replace, replace_section) or
	// the body of a new document (create).
	Text string
	// Old is the exact passage replace swaps for Text.
	Old string
	// Front matter fields for create and set; nil/empty leaves them.
	Type, Title, Description, Status string
	Tags, Sources                    []string
	Order                            []string
	Why                              string
	By                               string
}

var errKnowledgeID = fmt.Errorf("%w: a knowledge id is GLOBAL_TASTE, TASTE, AGENDA, or lowercase words with dashes, optionally in folders (e.g. decisions/no-toasts)", ErrInvalid)

// ValidKnowledgeID reports whether id names a document Fennec lists.
func ValidKnowledgeID(id string) bool { return IsFixedKnowledge(id) || conceptID.MatchString(id) }

// KnowledgeDoc reads one document of a project's bundle: the concept, and
// its whole text (front matter included).
func (s Store) KnowledgeDoc(project, id string) (Concept, string, error) {
	if _, err := s.Project(project); err != nil {
		return Concept{}, "", err
	}
	id = normalizeKnowledgeID(id)
	if !ValidKnowledgeID(id) {
		return Concept{}, "", errKnowledgeID
	}
	if IsFixedKnowledge(id) {
		if err := s.ensureFixed(project, id); err != nil {
			return Concept{}, "", err
		}
	}
	_, path := s.knowledgeFile(project, id)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return Concept{}, "", ErrNotFound
	} else if info.Size() > maxConcept {
		return Concept{}, "", fmt.Errorf("%w: %s is larger than %d KB", ErrInvalid, id, maxConcept>>10)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Concept{}, "", err
	}
	c, ok := parseConcept(id, string(data))
	if !ok {
		c = Concept{ID: id, Title: id, Body: string(data), Tags: []string{}, Sources: []string{}}
	}
	c.Fixed, c.Global = IsFixedKnowledge(id), id == GlobalTasteDoc
	return c, string(data), nil
}

// normalizeKnowledgeID accepts "TASTE.md", "taste", "decisions/x.md",
// "global_taste", "global/TASTE.md", and "GOAL" for AGENDA (FEN-470).
func normalizeKnowledgeID(id string) string {
	id = strings.TrimSuffix(strings.TrimSpace(id), ".md")
	if up := strings.ToUpper(id); up == "GLOBAL/TASTE" || up == "GLOBAL TASTE" || up == "GLOBAL-TASTE" {
		return GlobalTasteDoc
	}
	if up := strings.ToUpper(id); IsFixedKnowledge(up) {
		return up
	} else if up == legacyGoalDoc {
		return AgendaDoc
	}
	return id
}

func NormalizeKnowledgeID(id string) string { return normalizeKnowledgeID(id) }

const (
	maxKnowledgeText = 16 << 10
	maxSnapshots     = 50
	changeLog        = ".changes.jsonl"
	historyDir       = ".history"
)

// EditKnowledge applies one targeted edit, logs it and keeps the document's
// text from before it. Edits that would only add what is already there are
// refused with ErrConflict, so entries aren't duplicated.
func (s Store) EditKnowledge(project string, e KnowledgeEdit) (Concept, KnowledgeChange, error) {
	if _, err := s.Project(project); err != nil {
		return Concept{}, KnowledgeChange{}, err
	}
	e.ID = normalizeKnowledgeID(e.ID)
	if !ValidKnowledgeID(e.ID) {
		return Concept{}, KnowledgeChange{}, errKnowledgeID
	}
	e.Why, e.Section = oneLine(e.Why, 500), strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(e.Section), "#"))
	e.Text = strings.TrimRight(strings.ReplaceAll(e.Text, "\r\n", "\n"), " \n\t")
	e.Text = strings.TrimLeft(e.Text, "\n")
	if len(e.Text) > maxKnowledgeText || len(e.Old) > maxKnowledgeText {
		return Concept{}, KnowledgeChange{}, fmt.Errorf("%w: text is longer than %d KB; keep entries short", ErrInvalid, maxKnowledgeText>>10)
	}
	if e.By == "" {
		e.By = "fennec"
	}
	if IsFixedKnowledge(e.ID) {
		if err := s.ensureFixed(project, e.ID); err != nil {
			return Concept{}, KnowledgeChange{}, err
		}
	}
	knowledgeMu.Lock()
	defer knowledgeMu.Unlock()
	dir, path := s.knowledgeFile(project, e.ID)
	old, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Concept{}, KnowledgeChange{}, err
	}
	now := s.now()
	change := KnowledgeChange{At: now, By: e.By, ID: e.ID, Action: e.Action, Section: e.Section, Why: e.Why}
	var text string
	switch e.Action {
	case KnowledgeCreate:
		if exists {
			return Concept{}, KnowledgeChange{}, fmt.Errorf("%w: %s exists; edit it with append, replace, replace_section or set", ErrConflict, e.ID)
		}
		title := oneLine(e.Title, 200)
		if title == "" || strings.TrimSpace(e.Text) == "" {
			return Concept{}, KnowledgeChange{}, fmt.Errorf("%w: create needs a title and text", ErrInvalid)
		}
		kind := oneLine(e.Type, 40)
		if kind == "" {
			kind = "Note"
		}
		var b strings.Builder
		fmt.Fprintf(&b, "---\ntype: %s\ntitle: %s\n", quoteYAML(kind), quoteYAML(title))
		if d := oneLine(e.Description, 400); d != "" {
			fmt.Fprintf(&b, "description: %s\n", quoteYAML(d))
		}
		fmt.Fprintf(&b, "tags: %s\nsources: %s\n---\n\n", flowList(e.Tags), flowList(e.Sources))
		body := e.Text
		if !strings.HasPrefix(body, "# ") {
			body = "# " + title + "\n\n" + body
		}
		text = setGenerated(b.String()+body+"\n", e.By, now)
		change.Summary = oneLine(title, 160)
	case KnowledgeAppend, KnowledgeReplace, KnowledgeReplaceSection, KnowledgeSet, KnowledgeRewrite:
		if !exists {
			return Concept{}, KnowledgeChange{}, fmt.Errorf("%w: no knowledge document %s; create it first", ErrNotFound, e.ID)
		}
		cur := strings.ReplaceAll(string(old), "\r\n", "\n")
		var summary string
		text, summary, err = applyKnowledgeEdit(cur, e)
		if err != nil {
			return Concept{}, KnowledgeChange{}, err
		}
		if text == cur {
			return Concept{}, KnowledgeChange{}, fmt.Errorf("%w: that changes nothing in %s", ErrConflict, e.ID)
		}
		text = setGenerated(text, e.By, now)
		change.Summary = summary
	default:
		return Concept{}, KnowledgeChange{}, fmt.Errorf("%w: action is create, append, replace, replace_section, set or rewrite", ErrInvalid)
	}
	if exists {
		snap, err := snapshotKnowledge(dir, e.ID, old, now)
		if err != nil {
			return Concept{}, KnowledgeChange{}, err
		}
		change.Before = snap
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return Concept{}, KnowledgeChange{}, err
	}
	if err := writeAtomic(path, []byte(text)); err != nil {
		return Concept{}, KnowledgeChange{}, err
	}
	if err := appendChange(dir, change); err != nil {
		return Concept{}, change, fmt.Errorf("edited, but its log entry failed: %w", err)
	}
	if !exists {
		addToIndex(dir, e.ID, oneLine(e.Title, 200), oneLine(e.Description, 300))
	}
	c, _ := parseConcept(e.ID, text)
	c.Fixed, c.Global = IsFixedKnowledge(e.ID), e.ID == GlobalTasteDoc
	return c, change, nil
}

// applyKnowledgeEdit applies an edit to an existing document's text and
// says what changed.
func applyKnowledgeEdit(text string, e KnowledgeEdit) (string, string, error) {
	front, body, ok := splitFrontMatter(text)
	if !ok {
		front, body = "", text
	}
	join := func(front, body string) string {
		if !ok && front == "" {
			return body
		}
		return "---\n" + strings.TrimRight(front, "\n") + "\n---\n\n" + strings.TrimLeft(body, "\n")
	}
	switch e.Action {
	case KnowledgeAppend:
		if strings.TrimSpace(e.Text) == "" {
			return "", "", fmt.Errorf("%w: append needs text", ErrInvalid)
		}
		if dup := duplicateLine(body, e.Text); dup != "" {
			return "", "", fmt.Errorf("%w: already there: %q; edit that entry with replace instead of adding it again", ErrConflict, dup)
		}
		if e.Section == "" {
			return join(front, strings.TrimRight(body, "\n")+"\n\n"+e.Text+"\n"), oneLine(e.Text, 200), nil
		}
		start, end, found := findSection(body, e.Section)
		if !found {
			return join(front, strings.TrimRight(body, "\n")+"\n\n## "+e.Section+"\n\n"+e.Text+"\n"), oneLine(e.Text, 200), nil
		}
		content := strings.TrimRight(body[start:end], "\n")
		sep := "\n"
		if strings.TrimSpace(content) == "" {
			content = ""
			sep = "\n"
		} else if !isListItem(lastLine(content)) || !isListItem(firstLine(e.Text)) {
			sep = "\n\n"
		}
		rest := body[end:]
		mid := content + sep + e.Text + "\n"
		if rest != "" {
			mid += "\n"
		}
		return join(front, body[:start]+mid+rest), oneLine(e.Text, 200), nil
	case KnowledgeReplace:
		if e.Old == "" {
			return "", "", fmt.Errorf("%w: replace needs old: the exact text to replace", ErrInvalid)
		}
		switch n := strings.Count(body, e.Old); {
		case n == 0:
			return "", "", fmt.Errorf("%w: old text not found in %s; read it again and copy the passage exactly", ErrNotFound, e.ID)
		case n > 1:
			return "", "", fmt.Errorf("%w: old text occurs %d times in %s; give more of it so it is unique", ErrConflict, n, e.ID)
		}
		repl := e.Text
		if repl == "" {
			// Removing a whole line takes its newline with it.
			if i := strings.Index(body, e.Old+"\n"); i >= 0 && (i == 0 || body[i-1] == '\n') {
				return join(front, strings.Replace(body, e.Old+"\n", "", 1)), "removed: " + oneLine(e.Old, 200), nil
			}
		}
		summary := oneLine(e.Old, 100) + " → " + oneLine(e.Text, 100)
		if repl == "" {
			summary = "removed: " + oneLine(e.Old, 200)
		}
		return join(front, strings.Replace(body, e.Old, repl, 1)), summary, nil
	case KnowledgeRewrite:
		if strings.TrimSpace(e.Text) == "" {
			return "", "", fmt.Errorf("%w: rewrite needs the new text", ErrInvalid)
		}
		return join(front, e.Text+"\n"), "rewritten: " + diffSummary(body, e.Text), nil
	case KnowledgeReplaceSection:
		if e.Section == "" {
			return "", "", fmt.Errorf("%w: replace_section needs section", ErrInvalid)
		}
		start, end, found := findSection(body, e.Section)
		if !found {
			return "", "", fmt.Errorf("%w: no section %q in %s (sections: %s); use append to add one", ErrNotFound, e.Section, e.ID, strings.Join(sectionNames(body), ", "))
		}
		mid := ""
		if e.Text != "" {
			mid = "\n" + e.Text + "\n"
		}
		if end < len(body) {
			mid += "\n"
		}
		return join(front, body[:start]+mid+body[end:]), "section rewritten: " + oneLine(e.Text, 160), nil
	case KnowledgeSet:
		var parts []string
		set := func(key, value string) {
			front = setFrontKey(front, key, value)
			parts = append(parts, key)
		}
		if IsFixedKnowledge(e.ID) && (e.Title != "" || e.Status != "" || e.Type != "") {
			return "", "", fmt.Errorf("%w: %s.md is fixed: its title, type and status can't change", ErrInvalid, e.ID)
		}
		if v := oneLine(e.Type, 40); v != "" {
			set("type", quoteYAML(v))
		}
		if v := oneLine(e.Title, 200); v != "" {
			set("title", quoteYAML(v))
		}
		if v := oneLine(e.Description, 400); v != "" {
			set("description", quoteYAML(v))
		}
		if v := oneLine(e.Status, 40); v != "" {
			set("status", quoteYAML(v))
		}
		if e.Tags != nil {
			set("tags", flowList(e.Tags))
		}
		if e.Sources != nil {
			set("sources", flowList(e.Sources))
		}
		if len(parts) == 0 {
			return "", "", fmt.Errorf("%w: set needs a field: type, title, description, status, tags or sources", ErrInvalid)
		}
		ok = true
		return join(front, body), "set " + strings.Join(parts, ", "), nil
	}
	return "", "", fmt.Errorf("%w: unknown action %q", ErrInvalid, e.Action)
}

var headingRE = regexp.MustCompile(`(?m)^(#{1,6})[ \t]+(.+?)[ \t#]*$`)

// findSection finds the content of the "## name" section (any heading
// level, matched case-insensitively): from after its heading line to the
// next heading of the same or a higher level.
func findSection(body, name string) (start, end int, ok bool) {
	matches := headingRE.FindAllStringSubmatchIndex(body, -1)
	for i, m := range matches {
		if inFence(body, m[0]) {
			continue
		}
		level := m[3] - m[2]
		if !strings.EqualFold(strings.TrimSpace(body[m[4]:m[5]]), name) {
			continue
		}
		start = m[1]
		if start < len(body) && body[start] == '\n' {
			start++
		}
		end = len(body)
		for _, n := range matches[i+1:] {
			if !inFence(body, n[0]) && n[3]-n[2] <= level {
				end = n[0]
				break
			}
		}
		return start, end, true
	}
	return 0, 0, false
}

// inFence reports whether offset at lies inside a ``` code block.
func inFence(body string, at int) bool {
	n := 0
	for _, l := range strings.Split(body[:at], "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			n++
		}
	}
	return n%2 == 1
}

func sectionNames(body string) []string {
	var out []string
	for _, m := range headingRE.FindAllStringSubmatch(body, -1) {
		if len(m[1]) >= 2 {
			out = append(out, m[2])
		}
	}
	return out
}

func isListItem(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") || len(t) > 2 && t[0] >= '0' && t[0] <= '9' && strings.Contains(t[:min(4, len(t))], ". ")
}

func lastLine(s string) string { return s[strings.LastIndexByte(s, '\n')+1:] }

// duplicateLine returns a line of text that is already in body (compared
// without list marks, case and spacing), or "".
func duplicateLine(body, text string) string {
	have := map[string]bool{}
	for _, l := range strings.Split(body, "\n") {
		if k := lineKey(l); k != "" {
			have[k] = true
		}
	}
	for _, l := range strings.Split(text, "\n") {
		if k := lineKey(l); k != "" && have[k] {
			return strings.TrimSpace(l)
		}
	}
	return ""
}

func lineKey(l string) string {
	t := strings.TrimSpace(l)
	t = strings.TrimLeft(t, "-*+ ")
	if strings.HasPrefix(t, "#") || utf8.RuneCountInString(t) < 6 {
		return ""
	}
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimRight(t, "。.;；")), " "))
}

// setFrontKey replaces a top-level key of front matter, or adds it.
func setFrontKey(front, key, value string) string {
	entries := topLevel(front)
	line := key + ": " + value
	var out []string
	done := false
	for _, e := range entries {
		if e.key == key {
			if !done {
				out = append(out, line)
				done = true
			}
			continue
		}
		out = append(out, e.lines...)
	}
	if !done {
		out = append(out, line)
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

// setGenerated records who last wrote the document and when.
func setGenerated(text, by string, now time.Time) string {
	front, body, ok := splitFrontMatter(text)
	if !ok {
		return text
	}
	front = setFrontKey(front, "generated", fmt.Sprintf("{by: %s, at: %s}", quoteYAML(by), now.UTC().Format(time.RFC3339)))
	// An agent's older generated_by/generated_at keys would contradict it.
	front = removeFrontKey(removeFrontKey(front, "generated_by"), "generated_at")
	return "---\n" + front + "\n---\n\n" + strings.TrimLeft(body, "\n")
}

func removeFrontKey(front, key string) string {
	var out []string
	for _, e := range topLevel(front) {
		if e.key != key {
			out = append(out, e.lines...)
		}
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

var plainYAML = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} _./()&+'’,-]*$`)

// quoteYAML writes a one-line scalar, quoted unless plainly safe.
func quoteYAML(v string) string {
	v = oneLine(v, 1000)
	if plainYAML.MatchString(v) && !strings.Contains(v, " #") && !strings.HasSuffix(v, ":") {
		return v
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}

func flowList(items []string) string {
	var out []string
	for _, it := range items {
		if it = oneLine(strings.NewReplacer(",", " ", "[", "", "]", "").Replace(it), 80); it != "" {
			out = append(out, quoteYAML(it))
		}
	}
	return "[" + strings.Join(out, ", ") + "]"
}

// snapshotKnowledge keeps a document's text from before an edit under
// .history/<id>/, the newest maxSnapshots per document.
func snapshotKnowledge(dir, id string, data []byte, now time.Time) (string, error) {
	hdir := filepath.Join(dir, historyDir, filepath.FromSlash(id))
	if err := os.MkdirAll(hdir, 0700); err != nil {
		return "", err
	}
	name := now.UTC().Format("20060102T150405.000000000Z") + ".md"
	if err := writeAtomic(filepath.Join(hdir, name), data); err != nil {
		return "", err
	}
	if entries, err := os.ReadDir(hdir); err == nil && len(entries) > maxSnapshots {
		for _, old := range entries[:len(entries)-maxSnapshots] {
			os.Remove(filepath.Join(hdir, old.Name()))
		}
	}
	return historyDir + "/" + id + "/" + name, nil
}

func appendChange(dir string, c KnowledgeChange) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, changeLog), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// KnowledgeChanges reads a project's knowledge change log, oldest first;
// id filters it to one document ("" for all).
func (s Store) KnowledgeChanges(project, id string) ([]KnowledgeChange, error) {
	if _, err := s.Project(project); err != nil {
		return nil, err
	}
	id = normalizeKnowledgeID(id)
	if id == GlobalTasteDoc {
		return readChanges(s.GlobalKnowledgePath(), id)
	}
	out, err := readChanges(s.knowledgeDir(project), id)
	if err != nil || id != "" {
		return out, err
	}
	// All of the project's changes include the global TASTE's.
	global, err := readChanges(s.GlobalKnowledgePath(), GlobalTasteDoc)
	if err != nil || len(global) == 0 {
		return out, nil
	}
	out = append(out, global...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out, nil
}

// diffSummary says briefly what a rewrite changed: the lines it added and
// removed.
func diffSummary(old, now string) string {
	count := func(text string) map[string]int {
		m := map[string]int{}
		for _, l := range strings.Split(text, "\n") {
			if t := strings.TrimSpace(l); t != "" {
				m[t]++
			}
		}
		return m
	}
	before, after := count(old), count(now)
	var added, removed []string
	for _, l := range strings.Split(now, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") && before[t] == 0 {
			added = append(added, t)
		}
	}
	for _, l := range strings.Split(old, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") && after[t] == 0 {
			removed = append(removed, t)
		}
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, "+ "+strings.Join(added, " / "))
	}
	if len(removed) > 0 {
		parts = append(parts, "− "+strings.Join(removed, " / "))
	}
	if len(parts) == 0 {
		return "layout"
	}
	return oneLine(strings.Join(parts, "; "), 300)
}

func readChanges(dir, id string) ([]KnowledgeChange, error) {
	f, err := os.Open(filepath.Join(dir, changeLog))
	if errors.Is(err, os.ErrNotExist) {
		return []KnowledgeChange{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := []KnowledgeChange{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var c KnowledgeChange
		if json.Unmarshal(sc.Bytes(), &c) != nil {
			continue
		}
		if c.ID == legacyGoalDoc {
			c.ID = AgendaDoc // GOAL.md's edits are the agenda's history (FEN-470)
		}
		if id == "" || c.ID == id {
			out = append(out, c)
		}
	}
	return out, sc.Err()
}

// addToIndex lists a new document in the bundle's INDEX.md, if it has one.
func addToIndex(dir, id, title, description string) {
	path := filepath.Join(dir, "INDEX.md")
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "("+id+".md)") {
		return
	}
	line := fmt.Sprintf("- [%s](%s.md)", title, id)
	if description != "" {
		line += " — " + description
	}
	writeAtomic(path, []byte(strings.TrimRight(string(data), "\n")+"\n"+line+"\n"))
}

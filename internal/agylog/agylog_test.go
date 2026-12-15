package agylog

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestTranscriptIsNewestConversationOfTheFolder(t *testing.T) {
	home := t.TempDir()
	dir := Dir(home)
	if path, err := Transcript(home, "/work/a"); path != "" || err != nil {
		t.Fatal("found a log without agy's index", path, err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY, title TEXT, preview TEXT, workspace_uris TEXT, last_modified_time TEXT)`); err != nil {
		t.Fatal(err)
	}
	rows := [][3]string{
		{"11111111-aaaa-4bbb-8ccc-000000000001", `["file:///work/a"]`, "2026-11-25 09:00:00.000000+00:00"},
		{"11111111-aaaa-4bbb-8ccc-000000000002", `["file:///work/a"]`, "2026-11-25 09:30:00.000000+00:00"},
		{"11111111-aaaa-4bbb-8ccc-000000000003", `["file:///work/b"]`, "2026-11-25 10:00:00.000000+00:00"},
		{"../escape", `["file:///work/a"]`, "2026-11-25 11:00:00.000000+00:00"},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES (?, '', '', ?, ?)`, r[0], r[1], r[2]); err != nil {
			t.Fatal(err)
		}
		log := filepath.Join(dir, "brain", r[0], ".system_generated", "logs")
		if r[0] != "../escape" {
			os.MkdirAll(log, 0700)
			os.WriteFile(filepath.Join(log, "transcript_full.jsonl"), []byte("{}\n"), 0600)
		}
	}
	path, err := Transcript(home, "/work/a/")
	want := filepath.Join(dir, "brain", rows[1][0], ".system_generated", "logs", "transcript_full.jsonl")
	if err != nil || path != want {
		t.Fatalf("got %q %v, want %q", path, err, want)
	}
	db.Exec(`UPDATE conversation_summaries SET title = ' Fix login ' WHERE conversation_id = ?`, rows[1][0])
	db.Exec(`UPDATE conversation_summaries SET title = 'Older' WHERE conversation_id = ?`, rows[0][0])
	if title, err := Title(home, "/work/a"); title != "Fix login" || err != nil {
		t.Fatalf("title %q %v", title, err)
	}
	if title, _ := Title(home, "/work/c"); title != "" {
		t.Fatal("another folder's title", title)
	}
	if path, _ := Transcript(home, "/work/c"); path != "" {
		t.Fatal("another folder's conversation", path)
	}
	if path, _ := Transcript(home, "relative"); path != "" {
		t.Fatal("relative folder accepted", path)
	}
}

func TestNewestPrefersTopLevelOverSubagentConversation(t *testing.T) {
	home := t.TempDir()
	dir := Dir(home)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY, title TEXT, preview TEXT, workspace_uris TEXT, last_modified_time TEXT, parent_conversation_id TEXT NOT NULL DEFAULT '')`); err != nil {
		t.Fatal(err)
	}
	parentID := "22222222-aaaa-4bbb-8ccc-000000000001"
	childID := "22222222-aaaa-4bbb-8ccc-000000000002"
	if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES (?, 'Parent', '', '["file:///work/a"]', '2026-12-15 09:00:00.000000+00:00', '')`, parentID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES (?, 'Subagent', '', '["file:///work/a"]', '2026-12-15 09:30:00.000000+00:00', ?)`, childID, parentID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{parentID, childID} {
		logDir := filepath.Join(dir, "brain", id, ".system_generated", "logs")
		if err := os.MkdirAll(logDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(logDir, "transcript_full.jsonl"), []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Transcript(home, "/work/a")
	want := filepath.Join(dir, "brain", parentID, ".system_generated", "logs", "transcript_full.jsonl")
	if err != nil || got != want {
		t.Fatalf("got %q %v, want %q", got, err, want)
	}
}

func TestOwnsTranscriptHandlesLinesOverEightMegabytes(t *testing.T) {
	home := t.TempDir()
	id := "33333333-aaaa-4bbb-8ccc-000000000001"
	logDir := filepath.Join(Dir(home), "brain", id, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(logDir, "transcript_full.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// Write a >8 MiB SYSTEM_MESSAGE line before USER_INPUT.
	if _, err := f.WriteString(`{"type":"SYSTEM_MESSAGE","content":"`); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for i := range chunk {
		chunk[i] = 'a'
	}
	for range 9 {
		if _, err := f.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.WriteString("\"}\n{\"type\":\"USER_INPUT\",\"content\":\"session-token-123\"}\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if !ownsTranscript(home, id, []string{"session-token-123", "t1"}) {
		t.Fatal("ownsTranscript failed when a line exceeded 8 MiB")
	}
}

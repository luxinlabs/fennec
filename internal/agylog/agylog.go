// Package agylog finds Antigravity CLI's (agy's) session log for a folder.
//
// agy keeps each conversation's steps in
// <home>/.gemini/antigravity-cli/brain/<id>/.system_generated/logs/transcript_full.jsonl
// and lists its conversations in conversation_summaries.db beside brain/,
// one row each with workspace_uris (a JSON list of file:// URIs, the folder
// it was started in) and last_modified_time. Thread sessions share workspaces,
// so their first input must identify the session or its staged prompt path.
// A conversation is listed once its first message is in.
package agylog

import (
	"bufio"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var conversationID = regexp.MustCompile(`^[A-Za-z0-9-]{8,64}$`)

// Dir is agy's data folder under home.
func Dir(home string) string { return filepath.Join(home, ".gemini", "antigravity-cli") }

// Transcript returns the log of the newest conversation agy started in cwd,
// or "" when it has none yet.
func Transcript(home, cwd string, identity ...string) (string, error) {
	var best string
	var err error
	if len(identity) > 0 {
		terminal := ""
		if len(identity) > 1 {
			terminal = identity[1]
		}
		binding, bindErr := Resolve(home, cwd, identity[0], terminal)
		best, err = binding.Conversation, bindErr
	} else {
		best, _, err = newest(home, cwd)
	}
	if err != nil || best == "" {
		return "", err
	}
	path := filepath.Join(Dir(home), "brain", best, ".system_generated", "logs", "transcript_full.jsonl")
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return "", nil
	}
	return path, nil
}

// Title returns the title agy gave the newest conversation it started in
// cwd ("General Greeting"), or "" before it has named one. agy never sets
// a terminal title, so this is the only name its sessions have (FEN-72).
func Title(home, cwd string, identity ...string) (string, error) {
	if len(identity) > 0 {
		terminal := ""
		if len(identity) > 1 {
			terminal = identity[1]
		}
		binding, err := Resolve(home, cwd, identity[0], terminal)
		if err != nil {
			return "", err
		}
		db, err := openIndex(home)
		if err != nil {
			return "", err
		}
		defer db.Close()
		var title sql.NullString
		err = db.QueryRow("SELECT title FROM conversation_summaries WHERE conversation_id = ?", binding.Conversation).Scan(&title)
		return strings.TrimSpace(title.String), err
	}
	_, title, err := newest(home, cwd)
	return title, err
}

// newest finds the newest conversation agy started in cwd: its ID and title.
func newest(home, cwd string, identity ...string) (string, string, error) {
	if !filepath.IsAbs(cwd) {
		return "", "", nil
	}
	cwd = filepath.Clean(cwd)
	index := filepath.Join(Dir(home), "conversation_summaries.db")
	if _, err := os.Stat(index); err != nil {
		return "", "", nil
	}
	db, err := openIndex(home)
	if err != nil {
		return "", "", err
	}
	defer db.Close()
	rows, hasParent, err := querySummaries(db)
	if err != nil {
		return "", "", err
	}
	defer rows.Close()
	best, bestTitle, bestTime := "", "", time.Time{}
	fallback, fallbackTitle, fallbackTime := "", "", time.Time{}
	owned := 0
	for rows.Next() {
		var id string
		var title, uris, parent sql.NullString
		var last any
		var scanErr error
		if hasParent {
			scanErr = rows.Scan(&id, &title, &uris, &last, &parent)
		} else {
			scanErr = rows.Scan(&id, &title, &uris, &last)
		}
		if scanErr != nil || !conversationID.MatchString(id) {
			continue
		}
		var list []string
		_ = json.Unmarshal([]byte(uris.String), &list)
		matches := false
		for _, raw := range list {
			if parsed, err := url.Parse(raw); err == nil && parsed.Scheme == "file" && (parsed.Host == "" || parsed.Host == "localhost") && filepath.Clean(parsed.Path) == cwd {
				matches = true
				break
			}
		}
		if matches && len(identity) > 0 {
			if !ownsTranscript(home, id, identity) {
				continue
			}
			owned++
			if owned > 1 {
				return "", "", fmt.Errorf("ambiguous agy conversation binding for session %s", identity[0])
			}
		}
		if !matches {
			continue
		}
		when := modified(last)
		// Subagent conversations share workspace_uris with their parent; prefer
		// top-level conversations when no explicit session identity is bound.
		if len(identity) == 0 && strings.TrimSpace(parent.String) != "" {
			if fallback == "" || when.After(fallbackTime) {
				fallback, fallbackTitle, fallbackTime = id, title.String, when
			}
			continue
		}
		if best == "" || when.After(bestTime) {
			best, bestTitle, bestTime = id, title.String, when
		}
	}
	if err := rows.Err(); err != nil {
		return "", "", err
	}
	if best == "" && fallback != "" {
		best, bestTitle = fallback, fallbackTitle
	}
	if best == "" && len(identity) > 0 {
		return "", "", fmt.Errorf("%w for session %s", ErrUnavailable, identity[0])
	}
	return best, strings.TrimSpace(bestTitle), nil
}

func querySummaries(db *sql.DB) (*sql.Rows, bool, error) {
	rows, err := db.Query("SELECT conversation_id, title, workspace_uris, last_modified_time, parent_conversation_id FROM conversation_summaries")
	if err == nil {
		return rows, true, nil
	}
	rows, err = db.Query("SELECT conversation_id, title, workspace_uris, last_modified_time FROM conversation_summaries")
	return rows, false, err
}

func openIndex(home string) (*sql.DB, error) {
	index := url.URL{Scheme: "file", Path: filepath.Join(Dir(home), "conversation_summaries.db")}
	query := index.Query()
	query.Set("mode", "ro")
	query.Set("_pragma", "busy_timeout(2000)")
	index.RawQuery = query.Encode()
	return sql.Open("sqlite", index.String())
}

func ownsTranscript(home, id string, identity []string) bool {
	file, err := os.Open(filepath.Join(Dir(home), "brain", id, ".system_generated", "logs", "transcript_full.jsonl"))
	if err != nil {
		return false
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, 64<<10)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			var step struct {
				Type    string `json:"type"`
				Content string `json:"content"`
			}
			if json.Unmarshal(line, &step) == nil && step.Type == "USER_INPUT" {
				if identity[0] != "" && strings.Contains(step.Content, identity[0]) {
					return true
				}
				return len(identity) > 1 && identity[1] != "" && strings.Contains(step.Content, "/files/"+identity[1]+"/fennec-prompt-")
			}
		}
		if readErr != nil {
			break
		}
	}
	return false
}

// modified reads last_modified_time as the driver gives it: a time, or the
// text agy writes ("2026-10-25 09:48:56.074501+00:00").
func modified(v any) time.Time {
	switch v := v.(type) {
	case time.Time:
		return v
	case []byte:
		return modified(string(v))
	case string:
		for _, layout := range []string{"2006-01-02 15:04:05.999999999-07:00", time.RFC3339Nano, "2006-01-02 15:04:05.999999999"} {
			if t, err := time.Parse(layout, v); err == nil {
				return t
			}
		}
	}
	return time.Time{}
}

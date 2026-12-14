package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"syscall"
	"time"
)

var sceneIDs = []string{"install-onboarding", "first-project-request", "request-lifecycle", "forms-files", "project-history", "settings-language-appearance", "usages-quotas", "network-sleep-recovery", "menubar-computers", "notifications-unread", "keyboard-navigation"}
var threadPattern = regexp.MustCompile(`^FEN-[1-9][0-9]*$`)
var singapore = time.FixedZone("UTC+8", 8*60*60)

type finding struct {
	Summary    string   `json:"summary"`
	FixThreads []string `json:"fix_threads"`
}

type record struct {
	Schema        int       `json:"schema"`
	Thread        string    `json:"thread"`
	CompletedAt   time.Time `json:"completed_at"`
	TimeBasis     string    `json:"time_basis"`
	Scene         string    `json:"scene"`
	Version       string    `json:"version"`
	Result        string    `json:"result"`
	Evidence      string    `json:"evidence"`
	Source        string    `json:"source"`
	BlockedReason string    `json:"blocked_reason"`
	Findings      []finding `json:"findings"`
	Backfilled    bool      `json:"backfilled"`
}

func (entry record) validate(now time.Time) error {
	validScene := false
	for _, scene := range sceneIDs {
		validScene = validScene || entry.Scene == scene
	}
	_, offset := entry.CompletedAt.Zone()
	if entry.Schema != 1 || !threadPattern.MatchString(entry.Thread) || !validScene || entry.Version == "" || entry.Source == "" || entry.Findings == nil {
		return errors.New("required schema, thread, scene, version, source or findings is invalid")
	}
	if entry.CompletedAt.IsZero() || offset != 8*60*60 || entry.CompletedAt.After(now) || (entry.TimeBasis != "observed" && entry.TimeBasis != "report") {
		return errors.New("completed_at must be a past RFC3339 time with +08:00 offset; time_basis must be observed or report")
	}
	switch entry.Evidence {
	case "live", "partial_live", "fixture", "code_review", "none":
	default:
		return errors.New("invalid evidence kind")
	}
	switch entry.Result {
	case "pass":
		if entry.Evidence != "live" || entry.BlockedReason != "" || len(entry.Findings) != 0 || entry.Version == "unknown" {
			return errors.New("pass requires complete live coverage, known version and no findings or blocker")
		}
	case "fail":
		if (entry.Evidence != "live" && entry.Evidence != "partial_live") || len(entry.Findings) == 0 {
			return errors.New("fail requires a live product defect and findings")
		}
	case "blocked":
		if entry.BlockedReason == "" {
			return errors.New("blocked requires blocked_reason")
		}
	default:
		return errors.New("result must be pass, fail or blocked")
	}
	for _, issue := range entry.Findings {
		if issue.Summary == "" || issue.FixThreads == nil {
			return errors.New("finding requires summary and fix_threads (empty array if unassigned)")
		}
		for _, thread := range issue.FixThreads {
			if !threadPattern.MatchString(thread) {
				return errors.New("invalid fix thread")
			}
		}
	}
	return nil
}

func decode(raw []byte, now time.Time) (record, error) {
	var entry record
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&entry); err != nil {
		return entry, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return entry, errors.New("expected exactly one JSON object")
	}
	if err := entry.validate(now); err != nil {
		return entry, err
	}
	entry.CompletedAt = entry.CompletedAt.In(singapore)
	return entry, nil
}

func readRecords(reader io.Reader, now time.Time) ([]record, error) {
	entries := []record{}
	seen := map[string]bool{}
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for line := 1; scanner.Scan(); line++ {
		entry, err := decode(scanner.Bytes(), now)
		if err != nil {
			return nil, fmt.Errorf("ledger line %d: %w", line, err)
		}
		if seen[entry.Thread] {
			return nil, fmt.Errorf("ledger line %d: duplicate thread %s", line, entry.Thread)
		}
		seen[entry.Thread] = true
		entries = append(entries, entry)
	}
	return entries, scanner.Err()
}

func appendRecord(path string, entry record, now time.Time) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return false, err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return false, err
	}
	defer file.Close()
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		return false, err
	}
	defer syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
	entries, err := readRecords(file, now)
	if err != nil {
		return false, err
	}
	for _, previous := range entries {
		if previous.Thread == entry.Thread {
			if reflect.DeepEqual(previous, entry) {
				return false, nil
			}
			return false, fmt.Errorf("conflicting record for %s; preserve the original result", entry.Thread)
		}
	}
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := file.ReadAt(last, info.Size()-1); err != nil {
			return false, err
		}
		if last[0] != '\n' {
			return false, errors.New("ledger has an unterminated final line; repair before appending")
		}
	}
	if err := json.NewEncoder(file).Encode(entry); err != nil {
		return false, err
	}
	return true, file.Sync()
}

type window struct {
	Status         string   `json:"status"`
	Pass           int      `json:"pass"`
	Fail           int      `json:"fail"`
	Blocked        int      `json:"blocked"`
	Denominator    int      `json:"denominator"`
	PassRate       *float64 `json:"pass_rate"`
	CoveredScenes  int      `json:"covered_scenes"`
	RecordedScenes int      `json:"recorded_scenes"`
	Backfilled     int      `json:"backfilled"`
}

func summarize(entries []record, now time.Time, duration time.Duration) window {
	result := window{Status: "no_data"}
	covered, recorded := map[string]bool{}, map[string]bool{}
	for _, entry := range entries {
		if !entry.CompletedAt.After(now.Add(-duration)) || entry.CompletedAt.After(now) {
			continue
		}
		recorded[entry.Scene] = true
		if entry.Backfilled {
			result.Backfilled++
		}
		switch entry.Result {
		case "pass":
			result.Pass++
			covered[entry.Scene] = true
		case "fail":
			result.Fail++
			covered[entry.Scene] = true
		case "blocked":
			result.Blocked++
		}
	}
	result.Denominator = result.Pass + result.Fail
	if result.Denominator > 0 {
		result.Status = "ok"
		rate := float64(result.Pass) / float64(result.Denominator)
		result.PassRate = &rate
	}
	result.CoveredScenes, result.RecordedScenes = len(covered), len(recorded)
	return result
}

func run(args []string, input io.Reader, output io.Writer, now time.Time) error {
	if len(args) < 1 || len(args) > 2 || (args[0] != "record" && args[0] != "rate") {
		return errors.New("usage: patrol-metrics record|rate [ledger.jsonl]")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	path := filepath.Join(home, ".local/state/fennec-patrol/results.jsonl")
	if len(args) == 2 {
		path = args[1]
	}
	if args[0] == "record" {
		raw, err := io.ReadAll(io.LimitReader(input, 1024*1024+1))
		if err != nil {
			return err
		}
		if len(raw) > 1024*1024 {
			return errors.New("record exceeds 1 MiB")
		}
		entry, err := decode(raw, now)
		if err != nil {
			return err
		}
		appended, err := appendRecord(path, entry, now)
		if err != nil {
			return err
		}
		return json.NewEncoder(output).Encode(map[string]any{"thread": entry.Thread, "appended": appended})
	}
	entries := []record{}
	file, err := os.Open(path)
	missing := os.IsNotExist(err)
	if err != nil && !missing {
		return err
	}
	if err == nil {
		defer file.Close()
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_SH); err != nil {
			return err
		}
		defer syscall.Flock(int(file.Fd()), syscall.LOCK_UN)
		entries, err = readRecords(file, now)
		if err != nil {
			return err
		}
	}
	var latest *time.Time
	for _, entry := range entries {
		if latest == nil || entry.CompletedAt.After(*latest) {
			stamp := entry.CompletedAt
			latest = &stamp
		}
	}
	return json.NewEncoder(output).Encode(map[string]any{
		"schema": 1, "as_of": now.In(singapore), "ledger_missing": missing,
		"latest_completed_at": latest, "total_records": len(entries), "total_scenes": len(sceneIDs),
		"last_24h": summarize(entries, now, 24*time.Hour), "last_7d": summarize(entries, now, 7*24*time.Hour),
	})
}

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

//go:build linux

package chatlog

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fennec/internal/agylog"
	"fennec/internal/transcript"
	_ "modernc.org/sqlite"
)

func writeFakeProc(t testing.TB, procRoot string, pid, ppid int, comm string, env []string, cwd string, fds map[string]string) {
	t.Helper()
	dir := filepath.Join(procRoot, fmt.Sprintf("%d", pid))
	if err := os.MkdirAll(filepath.Join(dir, "fd"), 0o700); err != nil {
		t.Fatal(err)
	}
	stat := fmt.Sprintf("%d (%s) S %d 1 1 0 -1 4194304 0 0 0 0 0 0 0 0 20 0 1 0 100 0 0\n", pid, comm, ppid)
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o600); err != nil {
		t.Fatal(err)
	}
	if len(env) > 0 {
		if err := os.WriteFile(filepath.Join(dir, "environ"), []byte(strings.Join(env, "\x00")+"\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if cwd != "" {
		if err := os.Symlink(cwd, filepath.Join(dir, "cwd")); err != nil {
			t.Fatal(err)
		}
	}
	for fd, target := range fds {
		if err := os.Symlink(target, filepath.Join(dir, "fd", fd)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProcDescendantsHandlesParensAndSpacesInComm(t *testing.T) {
	procRoot := t.TempDir()
	writeFakeProc(t, procRoot, 100, 1, "bash", nil, "", nil)
	writeFakeProc(t, procRoot, 101, 100, "node (claude) worker", nil, "", nil)
	writeFakeProc(t, procRoot, 102, 100, "helper", nil, "", nil)
	writeFakeProc(t, procRoot, 103, 101, "child ) 2", nil, "", nil)
	writeFakeProc(t, procRoot, 200, 1, "unrelated", nil, "", nil)

	got := procDescendants(procRoot, 100)
	want := []int{100, 101, 102, 103}
	if !slices.Equal(got, want) {
		t.Fatalf("procDescendants = %v, want %v", got, want)
	}
}

func TestResolveLocalTranscriptPreservesPrecedenceAndAgents(t *testing.T) {
	home := t.TempDir()
	procRoot := t.TempDir()
	workDir := filepath.Join(home, "repo")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. Claude session record beats Codex open rollout log when both exist.
	claudeCfg := filepath.Join(home, "custom-claude")
	if err := os.MkdirAll(filepath.Join(claudeCfg, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeCfg, "sessions", "101.json"),
		[]byte(`{"sessionId":"abc123","cwd":"/work/repo"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	codexLog := filepath.Join(home, "rollout-2026-12-06.jsonl")
	writeFakeProc(t, procRoot, 100, 1, "sh", nil, workDir, map[string]string{"3": codexLog})
	writeFakeProc(t, procRoot, 101, 100, "claude", []string{"CLAUDE_CONFIG_DIR=" + claudeCfg}, workDir, nil)

	got := resolveLocalTranscript(procRoot, home, "claude", workDir, []int{100, 101})
	wantClaude := claudeCfg + "/projects/-work-repo/abc123.jsonl"
	if got != wantClaude {
		t.Fatalf("Claude precedence: got %q, want %q", got, wantClaude)
	}

	// 2. Without Claude session record, Codex open rollout log wins (ignoring deleted fds).
	procRoot2 := t.TempDir()
	writeFakeProc(t, procRoot2, 200, 1, "codex", nil, workDir, map[string]string{
		"3": codexLog + " (deleted)",
		"4": codexLog,
	})
	got = resolveLocalTranscript(procRoot2, home, "codex", workDir, []int{200})
	if got != codexLog {
		t.Fatalf("Codex open log: got %q, want %q", got, codexLog)
	}

	// 3. Kimi resolves latest matching workDir from KIMI_CODE_HOME/session_index.jsonl.
	kimiHome := filepath.Join(home, "kimi-home")
	if err := os.MkdirAll(kimiHome, 0o700); err != nil {
		t.Fatal(err)
	}
	kimiIndex := fmt.Sprintf(`{"workDir":%q,"sessionDir":"/tmp/kimi-old"}`+"\n"+`{"workDir":"/other","sessionDir":"/tmp/kimi-other"}`+"\n"+`{"workDir":%q,"sessionDir":"/tmp/kimi-new"}`+"\n", workDir, workDir)
	if err := os.WriteFile(filepath.Join(kimiHome, "session_index.jsonl"), []byte(kimiIndex), 0o600); err != nil {
		t.Fatal(err)
	}
	procRoot3 := t.TempDir()
	writeFakeProc(t, procRoot3, 300, 1, "kimi", []string{"KIMI_CODE_HOME=" + kimiHome}, workDir, nil)
	got = resolveLocalTranscript(procRoot3, home, "kimi", workDir, []int{300})
	if got != "/tmp/kimi-new/agents/main/wire.jsonl" {
		t.Fatalf("Kimi log: got %q", got)
	}

	// 4. Cursor resolves newest nested agent-transcripts/*/*.jsonl.
	cursorData := filepath.Join(home, "cursor-data")
	chatA := filepath.Join(cursorData, "projects", CursorProject(workDir), "agent-transcripts", "chat-a")
	chatB := filepath.Join(cursorData, "projects", CursorProject(workDir), "agent-transcripts", "chat-b")
	_ = os.MkdirAll(chatA, 0o700)
	_ = os.MkdirAll(chatB, 0o700)
	oldCursor := filepath.Join(chatA, "chat-a.jsonl")
	newCursor := filepath.Join(chatB, "chat-b.jsonl")
	_ = os.WriteFile(oldCursor, []byte("{}\n"), 0o600)
	_ = os.WriteFile(newCursor, []byte("{}\n"), 0o600)
	oldTime := time.Now().Add(-time.Hour)
	_ = os.Chtimes(oldCursor, oldTime, oldTime)
	procRoot4 := t.TempDir()
	writeFakeProc(t, procRoot4, 400, 1, "cursor", []string{"CURSOR_DATA_DIR=" + cursorData}, workDir, nil)
	got = resolveLocalTranscript(procRoot4, home, "cursor", workDir, []int{400})
	if got != newCursor {
		t.Fatalf("Cursor log: got %q, want %q", got, newCursor)
	}

	// 5. Pi resolves newest *.jsonl in PiSessions dir.
	piDir := filepath.Join(home, "pi-agent")
	piSessionsDir := PiSessions("pi " + piDir + " " + workDir + "\n")
	_ = os.MkdirAll(piSessionsDir, 0o700)
	oldPi := filepath.Join(piSessionsDir, "1_old.jsonl")
	newPi := filepath.Join(piSessionsDir, "2_new.jsonl")
	_ = os.WriteFile(oldPi, []byte("{}\n"), 0o600)
	_ = os.WriteFile(newPi, []byte("{}\n"), 0o600)
	_ = os.Chtimes(oldPi, oldTime, oldTime)
	procRoot5 := t.TempDir()
	writeFakeProc(t, procRoot5, 500, 1, "pi", []string{"PI_CODING_AGENT_DIR=" + piDir}, workDir, nil)
	got = resolveLocalTranscript(procRoot5, home, "pi", workDir, []int{500})
	if got != newPi {
		t.Fatalf("Pi log: got %q, want %q", got, newPi)
	}
}

func TestLocalReaderUsesZeroShellCallsOnLinux(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "session.jsonl")
	lines := []string{
		`{"type":"user","timestamp":"2026-12-06T10:00:00Z","message":{"role":"user","content":"hello"}}`,
		`{"type":"user","timestamp":"2026-12-06T10:00:01Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"1","content":"huge noisy output"}]}}`,
		`{"type":"user","timestamp":"2026-12-06T10:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"2","content":"The user sent a new message while you were working: steer me"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-06T10:00:03Z","message":{"content":[{"type":"text","text":"Got it."}]}}`,
	}
	content := strings.Join(lines, "\n") + "\n" + `{"type":"user","message":{"role":"user","content":"incomplete`
	if err := os.WriteFile(logPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	r := Local()
	// Fail immediately if the native Linux fast path ever falls back to shell Run.
	r.Run = func(command string) ([]byte, error) {
		return nil, fmt.Errorf("unexpected shell fallback: %s", command)
	}

	// Compare native Linux Local() output against the shell Run implementation.
	shellReader := &Reader{Run: Local().Run}
	rawLocal, err := r.ReadPath("t1", "abc-def", logPath, -1)
	if err != nil {
		t.Fatalf("local ReadPath failed: %v", err)
	}
	rawShell, err := shellReader.ReadPath("t1", "abc-def", logPath, -1)
	if err != nil {
		t.Fatalf("shell ReadPath failed: %v", err)
	}
	if rawLocal != rawShell {
		t.Fatalf("native Linux ReadPath differs from shell ReadPath:\nlocal: %s\nshell: %s", rawLocal, rawShell)
	}

	var chunk struct {
		Items  []transcript.Item `json:"items"`
		Offset int64             `json:"offset"`
		Reset  bool              `json:"reset"`
	}
	if err := json.Unmarshal([]byte(rawLocal), &chunk); err != nil {
		t.Fatal(err)
	}
	if !chunk.Reset || len(chunk.Items) < 2 {
		t.Fatalf("unexpected chunk: %+v", chunk)
	}

	// Append the rest of the incomplete line and read incrementally.
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(` message"}}` + "\n")
	_ = f.Close()

	incLocal, err := r.ReadPath("t1", "abc-def", logPath, chunk.Offset)
	if err != nil {
		t.Fatalf("local incremental ReadPath failed: %v", err)
	}
	incShell, err := shellReader.ReadPath("t1", "abc-def", logPath, chunk.Offset)
	if err != nil {
		t.Fatalf("shell incremental ReadPath failed: %v", err)
	}
	if incLocal != incShell {
		t.Fatalf("incremental ReadPath mismatch:\nlocal: %s\nshell: %s", incLocal, incShell)
	}

	// Missing file returns pending response without error.
	pendingRaw, err := r.ReadPath("t1", "abc-def", filepath.Join(dir, "missing.jsonl"), 42)
	if err != nil {
		t.Fatalf("missing file failed: %v", err)
	}
	if !strings.Contains(pendingRaw, `"offset":42`) || strings.Contains(pendingRaw, `"path"`) {
		t.Fatalf("unexpected pending response: %s", pendingRaw)
	}

	// Tail works natively without shell.
	key := "t1/abc-def"
	r.paths, r.pathsAt = map[string]string{key: logPath}, map[string]time.Time{key: time.Now()}
	modTime, tail, err := r.Tail("t1", "abc-def", 32)
	if err != nil || modTime.IsZero() || len(tail) != 32 {
		t.Fatalf("local Tail failed: modTime=%v len=%d err=%v", modTime, len(tail), err)
	}

	// localPath uses localHerdrGet + /proc without shell.
	procRoot := t.TempDir()
	home := t.TempDir()
	writeFakeProc(t, procRoot, 777, 1, "codex", nil, dir, map[string]string{"5": filepath.Join(dir, "rollout-1.jsonl")})
	oldProc, oldHerdr := localProcRoot, localHerdrGet
	localProcRoot = procRoot
	localHerdrGet = func(_, addr string) (localTerminalInfo, error) {
		if addr != "t7" {
			return localTerminalInfo{}, errors.New("unexpected addr")
		}
		return localTerminalInfo{PID: 777, Cwd: dir, Labels: map[string]string{"fennec.session": "abc-def", "fennec.agent": "codex"}}, nil
	}
	t.Setenv("HOME", home)
	defer func() { localProcRoot, localHerdrGet = oldProc, oldHerdr }()

	resolved, err := r.path("t7", "abc-def")
	if err != nil || resolved != filepath.Join(dir, "rollout-1.jsonl") {
		t.Fatalf("local path resolution failed: %q %v", resolved, err)
	}
}

func TestResolveLocalTranscriptAgyFallsBackFromChildCwd(t *testing.T) {
	home := t.TempDir()
	procRoot := t.TempDir()
	workDir := filepath.Join(home, "workspace")
	subDir := filepath.Join(home, "other-dir")
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	agyDir := agylog.Dir(home)
	if err := os.MkdirAll(agyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(agyDir, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY, title TEXT, preview TEXT, workspace_uris TEXT, last_modified_time TEXT)`); err != nil {
		t.Fatal(err)
	}
	convID := "44444444-aaaa-4bbb-8ccc-000000000001"
	if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES (?, 'Long Agy', '', ?, '2026-12-15 11:00:00.000000+00:00')`, convID, fmt.Sprintf(`["file://%s"]`, workDir)); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(agyDir, "brain", convID, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(want), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(want, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// agy (pid 600) is in workDir, while its deepest child (pid 601) cd'd to subDir.
	writeFakeProc(t, procRoot, 600, 1, "agy", nil, workDir, nil)
	writeFakeProc(t, procRoot, 601, 600, "bash", nil, subDir, nil)
	got := resolveLocalTranscript(procRoot, home, "agy", workDir, []int{600, 601})
	if got != want {
		t.Fatalf("agy child cwd fallback: got %q, want %q", got, want)
	}

	// Even if /proc/<pid>/cwd is unavailable for all pids, fall back to terminalCwd.
	procRootMissing := t.TempDir()
	got = resolveLocalTranscript(procRootMissing, home, "agy", workDir, []int{600, 601})
	if got != want {
		t.Fatalf("agy terminalCwd fallback: got %q, want %q", got, want)
	}
}

func TestLocalReadLongAgyTranscriptBoundsInitialAndContinuesIncrementally(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	// Verify GENERIC filtering is scoped only to agy logs.
	genericSample := []byte(`{"type":"GENERIC","content":"tool output"}`)
	if keepTranscriptLine(genericSample, true) {
		t.Fatal("expected GENERIC line to be skipped for agy logs")
	}
	if !keepTranscriptLine(genericSample, false) {
		t.Fatal("expected GENERIC line to remain untouched for non-agy logs")
	}
	// 1. Write 260 turns (~3 MiB parsed JSON) plus GENERIC tool outputs and verify
	//    initial read preserves all visible history in InitialWindow without silent trimming.
	replyBody := strings.Repeat("detailed answer text ", 500)
	for i := 0; i < 260; i++ {
		fmt.Fprintf(f, `{"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-12-15T03:00:00Z","content":"<USER_REQUEST>\nQuestion %d\n</USER_REQUEST>"}`+"\n", i)
		fmt.Fprintf(f, `{"type":"GENERIC","created_at":"2026-12-15T03:00:01Z","content":"%s"}`+"\n", strings.Repeat("tool-output-", 20))
		fmt.Fprintf(f, `{"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-15T03:00:02Z","content":"Answer %d %s"}`+"\n", i, replyBody)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	r := Local()
	raw, err := r.ReadPath("t1", "abc-def", path, -1)
	if err != nil {
		t.Fatalf("initial ReadPath failed: %v", err)
	}
	var chunk struct {
		Items  []transcript.Item `json:"items"`
		Offset int64             `json:"offset"`
		Reset  bool              `json:"reset"`
	}
	if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
		t.Fatal(err)
	}
	// Each turn produces 3 items (user, agent, end): 260 * 3 = 780 items, ~2.8 MiB JSON.
	if !chunk.Reset || len(chunk.Items) != 260*3 || len(raw) <= (2<<20) {
		t.Fatalf("expected full >2MiB initial history preserved without silent trimming: reset=%v items=%d rawBytes=%d", chunk.Reset, len(chunk.Items), len(raw))
	}
	if chunk.Items[0].Text != "Question 0" || chunk.Items[len(chunk.Items)-1].Kind != "end" || !strings.HasPrefix(chunk.Items[len(chunk.Items)-2].Text, "Answer 259 ") {
		t.Fatalf("expected first and last turns intact, got first=%+v lastTwo=%+v", chunk.Items[0], chunk.Items[len(chunk.Items)-2:])
	}

	// Incremental read after appending a new message continues seamlessly.
	appendFile, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := appendFile.WriteString(`{"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-12-15T03:05:00Z","content":"<USER_REQUEST>\nFollow-up\n</USER_REQUEST>"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = appendFile.Close()

	incRaw, err := r.ReadPath("t1", "abc-def", path, chunk.Offset)
	if err != nil {
		t.Fatalf("incremental ReadPath failed: %v", err)
	}
	var inc struct {
		Items  []transcript.Item `json:"items"`
		Offset int64             `json:"offset"`
		Reset  bool              `json:"reset"`
	}
	if err := json.Unmarshal([]byte(incRaw), &inc); err != nil {
		t.Fatal(err)
	}
	if inc.Reset || len(inc.Items) != 1 || inc.Items[0].Text != "Follow-up" || inc.Offset <= chunk.Offset {
		t.Fatalf("unexpected incremental chunk: %+v", inc)
	}
}

func TestLocalReadInitialHandlesOversizedStraddlingLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	// Prefix of 2 MiB + a single 18 MiB PLANNER_RESPONSE line (> InitialWindow, < MaxLine).
	prefix := `{"type":"GENERIC","content":"` + strings.Repeat("p", 2<<20) + "\"}\n"
	if _, err := f.WriteString(prefix); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-15T03:00:00Z","content":"huge-reply-`); err != nil {
		t.Fatal(err)
	}
	meg := []byte(strings.Repeat("a", 1<<20))
	for range 18 {
		if _, err := f.Write(meg); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.WriteString("\"}\n"); err != nil {
		t.Fatal(err)
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	fileSize := info.Size()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := Local().ReadPath("t1", "abc-def", path, -1)
	if err != nil {
		t.Fatalf("ReadPath failed on oversized straddling line: %v", err)
	}
	var chunk struct {
		Items  []transcript.Item `json:"items"`
		Offset int64             `json:"offset"`
		Reset  bool              `json:"reset"`
	}
	if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
		t.Fatal(err)
	}
	if !chunk.Reset || len(chunk.Items) == 0 || chunk.Offset != fileSize {
		t.Fatalf("expected oversized straddling line to be parsed, got items=%d offset=%d want=%d", len(chunk.Items), chunk.Offset, fileSize)
	}
}

func TestLocalReadInitialErrorsInsteadOfBlankBeyondMaxScan(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".system_generated", "logs", "transcript_full.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-12-15T03:00:00Z","content":"<USER_REQUEST>\nVery old prompt\n</USER_REQUEST>"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	// Write >maxInitialScan (65 MiB) of GENERIC lines so backward scan cannot reach the old prompt.
	genericLine := `{"type":"GENERIC","content":"` + strings.Repeat("x", 1<<20) + "\"}\n"
	for range 65 {
		if _, err := f.WriteString(genericLine); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	if raw, err := Local().ReadPath("t1", "abc-def", path, -1); err == nil {
		t.Fatalf("expected error instead of silent empty response when history lies beyond maxInitialScan, got: %s", raw)
	}
}

func TestLocalReadInitialScansBackWhenTailIsOnlyGenericToolOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "transcript_full.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"USER_INPUT","source":"USER_EXPLICIT","created_at":"2026-12-15T03:00:00Z","content":"<USER_REQUEST>\nEarlier prompt\n</USER_REQUEST>"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	// Write >InitialWindow (17 MiB) of GENERIC tool output lines at the tail.
	genericLine := `{"type":"GENERIC","content":"` + strings.Repeat("x", 64<<10) + "\"}\n"
	for written := 0; written < int(InitialWindow)+(1<<20); written += len(genericLine) {
		if _, err := f.WriteString(genericLine); err != nil {
			t.Fatal(err)
		}
	}
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	fileSize := info.Size()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := Local().ReadPath("t1", "abc-def", path, -1)
	if err != nil {
		t.Fatalf("ReadPath failed: %v", err)
	}
	var chunk struct {
		Items  []transcript.Item `json:"items"`
		Offset int64             `json:"offset"`
		Reset  bool              `json:"reset"`
	}
	if err := json.Unmarshal([]byte(raw), &chunk); err != nil {
		t.Fatal(err)
	}
	if !chunk.Reset || len(chunk.Items) != 1 || chunk.Items[0].Text != "Earlier prompt" {
		t.Fatalf("expected earlier prompt when tail is only GENERIC, got %+v", chunk.Items)
	}
	if chunk.Offset != fileSize {
		t.Fatalf("offset = %d, want live end %d", chunk.Offset, fileSize)
	}
}

func seedChatlogBenchFile(b *testing.B) string {
	b.Helper()
	dir := b.TempDir()
	path := filepath.Join(dir, "transcript.jsonl")
	var sb strings.Builder
	// ~1 MB mixed transcript (tool_result heavy, like a real agent session).
	toolBlob := strings.Repeat("output line with file contents ", 40)
	for i := 0; i < 600; i++ {
		if i%5 == 0 {
			fmt.Fprintf(&sb, `{"type":"user","timestamp":"2026-12-06T10:00:00Z","message":{"role":"user","content":"step %d"}}`+"\n", i)
		} else if i%5 == 1 {
			fmt.Fprintf(&sb, `{"type":"assistant","timestamp":"2026-12-06T10:00:01Z","message":{"content":[{"type":"text","text":"Working on step %d."}]}}`+"\n", i)
		} else {
			fmt.Fprintf(&sb, `{"type":"user","timestamp":"2026-12-06T10:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t%d","content":"%s"}]}}`+"\n", i, toolBlob)
		}
	}
	if err := os.WriteFile(path, []byte(sb.String()), 0o600); err != nil {
		b.Fatal(err)
	}
	return path
}

func BenchmarkChatlogLocalReadPath(b *testing.B) {
	path := seedChatlogBenchFile(b)
	r := Local()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.ReadPath("t1", "abc-def", path, -1); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkChatlogShellReadPath(b *testing.B) {
	path := seedChatlogBenchFile(b)
	r := &Reader{Run: Local().Run}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := r.ReadPath("t1", "abc-def", path, -1); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkChatlogLocalPathResolve(b *testing.B) {
	home := b.TempDir()
	procRoot := b.TempDir()
	workDir := filepath.Join(home, "work")
	_ = os.MkdirAll(workDir, 0o700)
	codexLog := filepath.Join(home, "rollout-2026-12-06.jsonl")

	// Build a 10-PID process tree plus 40 unrelated processes.
	writeFakeProc(b, procRoot, 1000, 1, "bash", nil, workDir, nil)
	for i := 1; i <= 9; i++ {
		fds := map[string]string{}
		if i == 9 {
			fds["7"] = codexLog
		}
		writeFakeProc(b, procRoot, 1000+i, 1000+(i-1)/2, "node", []string{"PATH=/usr/bin", "HOME=" + home}, workDir, fds)
	}
	for i := 2000; i < 2040; i++ {
		writeFakeProc(b, procRoot, i, 1, "daemon", nil, "/", nil)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pids := procDescendants(procRoot, 1000)
		if got := resolveLocalTranscript(procRoot, home, "codex", workDir, pids); got != codexLog {
			b.Fatalf("got %q, want %q", got, codexLog)
		}
	}
}

func BenchmarkChatlogShellPathResolve(b *testing.B) {
	home := b.TempDir()
	procRoot := b.TempDir()
	workDir := filepath.Join(home, "work")
	_ = os.MkdirAll(workDir, 0o700)
	codexLog := filepath.Join(home, "rollout-2026-12-06.jsonl")

	writeFakeProc(b, procRoot, 1000, 1, "bash", nil, workDir, nil)
	pids := []int{1000}
	for i := 1; i <= 9; i++ {
		fds := map[string]string{}
		if i == 9 {
			fds["7"] = codexLog
		}
		writeFakeProc(b, procRoot, 1000+i, 1000+(i-1)/2, "node", []string{"PATH=/usr/bin", "HOME=" + home}, workDir, fds)
		pids = append(pids, 1000+i)
	}
	var script strings.Builder
	for _, pid := range pids {
		p := fmt.Sprintf("%d", pid)
		fmt.Fprintf(&script, `echo "@%s"; d=$(tr '\0' '\n' < %s/%s/environ 2>/dev/null | sed -n 's/^CLAUDE_CONFIG_DIR=//p'); d=${d:-%s/.claude}; [ -f "$d/sessions/%s.json" ] && { printf 'claude %%s ' "$d"; tr -d '\n' < "$d/sessions/%s.json"; echo; }; ls -l %s/%s/fd 2>/dev/null | sed -n 's/.* -> \(.*rollout-.*\.jsonl\)$/open \1/p'; `, p, procRoot, p, home, p, p, procRoot, p)
	}
	cmd := script.String()
	run := Local().Run
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		out, err := run(cmd)
		if err != nil {
			b.Fatal(err)
		}
		if got := PickTranscript(string(out)); got != codexLog {
			b.Fatalf("got %q, want %q", got, codexLog)
		}
	}
}

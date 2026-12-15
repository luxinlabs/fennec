//go:build linux

package chatlog

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"fennec/internal/agylog"
	"fennec/internal/transcript"
)

func init() {
	localPathFunc = localPath
	localReadFunc = localReadLimit
	localStatSizeFunc = localStatSize
	localTailFunc = localTail
}

type localTerminalInfo struct {
	PID    int               `json:"pid"`
	Cwd    string            `json:"cwd"`
	Labels map[string]string `json:"labels"`
}

var (
	localProcRoot = "/proc"
	localHerdrGet = defaultLocalHerdrGet
)

func localHome() string {
	if home := os.Getenv("HOME"); home != "" {
		return home
	}
	home, _ := os.UserHomeDir()
	return home
}

func defaultLocalHerdrGet(home, address string) (localTerminalInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(home, ".local/bin/herdr-core"), "get", address, "--json")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return localTerminalInfo{}, errors.New(message)
		}
		return localTerminalInfo{}, err
	}
	var terminal localTerminalInfo
	if err := json.Unmarshal(out, &terminal); err != nil {
		return localTerminalInfo{}, errors.New("session not found")
	}
	return terminal, nil
}

func localPath(address, sessionID string) (string, error) {
	home := localHome()
	terminal, err := localHerdrGet(home, address)
	if err != nil {
		return "", err
	}
	if terminal.Labels["fennec.session"] != sessionID || terminal.PID <= 1 {
		return "", errors.New("session not found")
	}
	pids := procDescendants(localProcRoot, terminal.PID)
	if terminal.Labels["fennec.agent"] == "agy" && terminal.Labels["fennec.request"] != "" {
		return agylog.Transcript(home, terminal.Cwd, sessionID, address)
	}
	return resolveLocalTranscript(localProcRoot, home, terminal.Labels["fennec.agent"], terminal.Cwd, pids), nil
}

// procDescendants walks /proc/<pid>/stat directly to list root and its
// descendant PIDs in root-first BFS order, avoiding spawning ps or a shell.
func procDescendants(procRoot string, root int) []int {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return []int{root}
	}
	children := map[int][]int{}
	for _, entry := range entries {
		name := entry.Name()
		if len(name) == 0 || name[0] < '0' || name[0] > '9' {
			continue
		}
		pid, err := strconv.Atoi(name)
		if err != nil || pid <= 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(procRoot, name, "stat"))
		if err != nil {
			continue
		}
		ppid, ok := parseProcStatPPID(data)
		if !ok {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}
	for ppid := range children {
		slices.Sort(children[ppid])
	}
	out := []int{root}
	for i := 0; i < len(out) && len(out) < 256; i++ {
		out = append(out, children[out[i]]...)
	}
	return out
}

func parseProcStatPPID(data []byte) (int, bool) {
	// Field 2 (comm) is wrapped in parentheses and may contain spaces or ')'.
	closeParen := bytes.LastIndexByte(data, ')')
	if closeParen < 0 || closeParen+1 >= len(data) {
		return 0, false
	}
	fields := bytes.Fields(data[closeParen+1:])
	if len(fields) < 2 {
		return 0, false
	}
	ppid, err := strconv.Atoi(string(fields[1]))
	if err != nil {
		return 0, false
	}
	return ppid, true
}

func procEnv(procRoot string, pid int, key string) string {
	data, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "environ"))
	if err != nil {
		return ""
	}
	prefix := key + "="
	for len(data) > 0 {
		var entry []byte
		if idx := bytes.IndexByte(data, 0); idx >= 0 {
			entry, data = data[:idx], data[idx+1:]
		} else {
			entry, data = data, nil
		}
		if len(entry) >= len(prefix) && string(entry[:len(prefix)]) == prefix {
			return string(entry[len(prefix):])
		}
	}
	return ""
}

func procCwd(procRoot string, pid int) string {
	target, err := os.Readlink(filepath.Join(procRoot, strconv.Itoa(pid), "cwd"))
	if err != nil {
		return ""
	}
	return target
}

// resolveLocalTranscript resolves the active transcript path for pids using
// native /proc and filesystem reads, preserving PickTranscript precedence:
// Claude session records first, then open Codex rollout logs, then agent-
// specific indexes (Kimi, Antigravity, Cursor, Pi).
func resolveLocalTranscript(procRoot, home, agent, terminalCwd string, pids []int) string {
	if len(pids) == 0 {
		return ""
	}
	// Priority 1: Claude session record (<CLAUDE_CONFIG_DIR or ~/.claude>/sessions/<pid>.json).
	for _, pid := range pids {
		dir := procEnv(procRoot, pid, "CLAUDE_CONFIG_DIR")
		if dir == "" {
			dir = filepath.Join(home, ".claude")
		}
		raw, err := os.ReadFile(filepath.Join(dir, "sessions", strconv.Itoa(pid)+".json"))
		if err != nil {
			continue
		}
		var record struct {
			SessionID string `json:"sessionId"`
			CWD       string `json:"cwd"`
		}
		if json.Unmarshal(raw, &record) != nil || record.SessionID == "" || record.CWD == "" || strings.ContainsAny(record.SessionID, "/.") {
			continue
		}
		return dir + "/projects/" + nonAlphanumeric.ReplaceAllString(record.CWD, "-") + "/" + record.SessionID + ".jsonl"
	}

	// Priority 2: Codex rollout log held open in /proc/<pid>/fd.
	for _, pid := range pids {
		fdDir := filepath.Join(procRoot, strconv.Itoa(pid), "fd")
		entries, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			target, err := os.Readlink(filepath.Join(fdDir, entry.Name()))
			if err == nil && strings.Contains(target, "rollout-") && strings.HasSuffix(target, ".jsonl") {
				return target
			}
		}
	}

	// Priority 3: Agent-specific resolvers when neither Claude nor Codex matched.
	deepest := pids[len(pids)-1]
	switch agent {
	case "kimi":
		cwd := terminalCwd
		if cwd == "" {
			cwd = procCwd(procRoot, deepest)
		}
		h := procEnv(procRoot, deepest, "KIMI_CODE_HOME")
		if h == "" {
			h = filepath.Join(home, ".kimi-code")
		}
		if dir := latestKimiSessionDir(filepath.Join(h, "session_index.jsonl"), cwd); strings.HasPrefix(dir, "/") && !strings.Contains(dir, "..") {
			return dir + "/agents/main/wire.jsonl"
		}
	case "agy":
		tried := map[string]bool{}
		tryCwd := func(cwd string) string {
			cwd = strings.TrimSpace(cwd)
			if cwd == "" || tried[cwd] {
				return ""
			}
			tried[cwd] = true
			if logPath, err := agylog.Transcript(home, cwd); err == nil {
				logPath = strings.TrimSpace(logPath)
				if strings.HasPrefix(logPath, "/") && !strings.Contains(logPath, "..") && strings.HasSuffix(logPath, "/.system_generated/logs/transcript_full.jsonl") {
					return logPath
				}
			}
			return ""
		}
		for i := len(pids) - 1; i >= 0; i-- {
			if logPath := tryCwd(procCwd(procRoot, pids[i])); logPath != "" {
				return logPath
			}
		}
		if logPath := tryCwd(terminalCwd); logPath != "" {
			return logPath
		}
	case "cursor":
		d := ""
		for _, pid := range pids {
			if v := procEnv(procRoot, pid, "CURSOR_DATA_DIR"); v != "" {
				d = v
				break
			}
		}
		if d == "" {
			d = filepath.Join(home, ".cursor")
		}
		base := filepath.Join(d, "projects", CursorProject(terminalCwd), "agent-transcripts")
		if logPath := newestNestedJSONL(base); strings.HasPrefix(logPath, "/") && !strings.Contains(logPath, "..") && strings.Contains(logPath, "/agent-transcripts/") && strings.HasSuffix(logPath, ".jsonl") {
			return logPath
		}
	case "pi":
		cwd := procCwd(procRoot, deepest)
		d := procEnv(procRoot, deepest, "PI_CODING_AGENT_DIR")
		if d == "" {
			d = filepath.Join(home, ".pi", "agent")
		}
		if dir := PiSessions("pi " + d + " " + cwd + "\n"); dir != "" {
			if logPath := newestDirJSONL(dir); logPath != "" {
				return logPath
			}
		}
	}
	return ""
}

func latestKimiSessionDir(indexPath, cwd string) string {
	f, err := os.Open(indexPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	latest := ""
	reader := bufio.NewReaderSize(f, 32<<10)
	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			var entry struct {
				WorkDir    string `json:"workDir"`
				SessionDir string `json:"sessionDir"`
			}
			if json.Unmarshal(line, &entry) == nil && entry.WorkDir == cwd && entry.SessionDir != "" {
				latest = strings.TrimSpace(entry.SessionDir)
			}
		}
		if err != nil {
			break
		}
	}
	return latest
}

func newestNestedJSONL(base string) string {
	subdirs, err := os.ReadDir(base)
	if err != nil {
		return ""
	}
	best := ""
	var bestMod time.Time
	for _, sub := range subdirs {
		if !sub.IsDir() {
			continue
		}
		dir := filepath.Join(base, sub.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			info, err := f.Info()
			if err != nil {
				continue
			}
			if best == "" || info.ModTime().After(bestMod) {
				best = filepath.Join(dir, f.Name())
				bestMod = info.ModTime()
			}
		}
	}
	return best
}

func newestDirJSONL(dir string) string {
	files, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best := ""
	var bestMod time.Time
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
			continue
		}
		info, err := f.Info()
		if err != nil {
			continue
		}
		if best == "" || info.ModTime().After(bestMod) {
			best = filepath.Join(dir, f.Name())
			bestMod = info.ModTime()
		}
	}
	return best
}

var (
	dropTranscriptMarks = [][]byte{
		[]byte(`"type":"tool_result"`),
		[]byte(`"role":"toolResult"`),
		[]byte(`"type":"function_call_output"`),
		[]byte(`"type":"custom_tool_call_output"`),
		[]byte(`"type":"tool.result"`),
		[]byte(`"type":"llm.tools_snapshot"`),
		[]byte(`"type":"tool_select.initialized"`),
		[]byte(`"type":"profile.bind"`),
	}
	agyGenericMark         = []byte(`"type":"GENERIC"`)
	midTurnUserMessageMark = []byte("The user sent a new message while you were working")
)

func keepTranscriptLine(line []byte, isAgy bool) bool {
	if isAgy && bytes.Contains(line, agyGenericMark) {
		return false
	}
	for _, mark := range dropTranscriptMarks {
		if bytes.Contains(line, mark) {
			return bytes.Contains(line, midTurnUserMessageMark)
		}
	}
	return true
}

func localReadLimit(r *Reader, address, sessionID, path string, offset, limit int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		r.forget(address, sessionID)
		if os.IsNotExist(err) {
			return r.ReadPath(address, sessionID, "", offset)
		}
		return "", err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		r.forget(address, sessionID)
		return "", err
	}
	size := info.Size()
	if offset >= 0 && size < offset {
		f.Close()
		return r.Read(address, sessionID, -1)
	}

	var start, available int64
	skipFirst := false
	if offset < 0 {
		if size > InitialWindow {
			start = size - InitialWindow
			skipFirst = true
		}
		available = size - start
	} else {
		start = offset
		available = size - offset
		if available > limit {
			available = limit
		}
	}

	isAgy := isAgyTranscriptPath(path)
	items, consumed, retryMaxLine, err := readLocalWindow(f, start, available, available, skipFirst, offset, size, limit, isAgy)
	if err != nil {
		f.Close()
		r.forget(address, sessionID)
		return "", err
	}
	if retryMaxLine {
		f.Close()
		return localReadLimit(r, address, sessionID, path, offset, MaxLine)
	}
	endPosition := start + consumed
	// If an initial tail window contained only tool outputs or a single
	// oversized line, look further back so a long session never opens blank.
	if offset < 0 && len(items) == 0 && start > 0 {
		minStart := size - maxInitialScan
		if minStart < 0 {
			minStart = 0
		}
		windowEnd := start
		for windowEnd > minStart && len(items) == 0 {
			windowStart := windowEnd - InitialWindow
			if windowStart < minStart {
				windowStart = minStart
			}
			// Allow a single displayable line up to MaxLine that straddles
			// windowEnd to finish rather than getting clipped at the boundary.
			readCap := (windowEnd - windowStart) + MaxLine
			if remaining := size - windowStart; readCap > remaining {
				readCap = remaining
			}
			prevItems, prevConsumed, _, scanErr := readLocalWindow(f, windowStart, readCap, windowEnd-windowStart, windowStart > 0, -1, size, limit, isAgy)
			if scanErr != nil {
				break
			}
			if windowStart+prevConsumed > endPosition {
				endPosition = windowStart + prevConsumed
			}
			if len(prevItems) > 0 {
				items = prevItems
				break
			}
			windowEnd = windowStart
		}
		// If unread history remains earlier than maxInitialScan (or a trailing
		// line exceeded MaxLine), surface an error so clients show their
		// existing unavailable/open-terminal fallback instead of a blank chat.
		if len(items) == 0 && (minStart > 0 || endPosition < size) {
			f.Close()
			return "", errors.New("conversation log has no readable messages in the recent window")
		}
	}
	f.Close()

	if r.LazyImages {
		for i := range items {
			for j := range items[i].Images {
				items[i].Images[j] = ImageRef(path, items[i].ID, j)
			}
		}
	}
	if offset < 0 {
		items = trimInitialItems(items)
	}
	result, err := json.Marshal(map[string]any{
		"items":   items,
		"offset":  endPosition,
		"reset":   offset < 0,
		"path":    path,
		"version": transcript.Version,
	})
	return string(result), err
}

func readLocalWindow(f *os.File, start, available, stopAfter int64, skipFirst bool, offset, size, limit int64, isAgy bool) ([]transcript.Item, int64, bool, error) {
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, 0, false, err
	}
	items := []transcript.Item{}
	reader := bufio.NewReaderSize(io.LimitReader(f, available), 64<<10)
	var consumed int64
	lineNum := 0
	for {
		rawLine, readErr := reader.ReadBytes('\n')
		if len(rawLine) > 0 {
			if rawLine[len(rawLine)-1] != '\n' {
				if consumed == 0 && offset >= 0 {
					if size-offset > limit && limit < MaxLine {
						return nil, 0, true, nil
					}
					if available >= limit && limit >= MaxLine {
						consumed = available
					}
				}
				break
			}
			lineNum++
			body := rawLine[:len(rawLine)-1]
			if !(lineNum == 1 && skipFirst) && keepTranscriptLine(body, isAgy) {
				items = append(items, transcript.Parse(body, start+consumed)...)
			}
			consumed += int64(len(rawLine))
			if stopAfter > 0 && consumed >= stopAfter {
				break
			}
		}
		if readErr != nil {
			break
		}
	}
	return items, consumed, false, nil
}

func localStatSize(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}

func localTail(path string, n int64) (time.Time, []byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return time.Time{}, nil, err
	}
	modTime := time.Unix(info.ModTime().Unix(), 0)
	if n <= 0 {
		return modTime, nil, nil
	}
	start := info.Size() - n
	if start < 0 {
		start = 0
	}
	if start > 0 {
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return time.Time{}, nil, err
		}
	}
	tail, err := io.ReadAll(f)
	if err != nil {
		return time.Time{}, nil, err
	}
	return modTime, tail, nil
}

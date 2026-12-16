package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fennec/internal/agentcmd"
	"fennec/internal/setup"
	"fennec/internal/terminalinput"
	"fennec/internal/terminalstate"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// CodexAppServerAddressPrefix identifies synthetic terminal addresses that map
// to threads hosted by a local codex app-server instead of Herdr.
const CodexAppServerAddressPrefix = "tapp"

// IsCodexAppServerAddress reports whether address refers to a codex app-server
// thread rather than a Herdr terminal.
func IsCodexAppServerAddress(address string) bool {
	return strings.HasPrefix(address, CodexAppServerAddressPrefix) && len(address) > len(CodexAppServerAddressPrefix)
}

type codexAppServerEndpoint struct {
	Socket    string
	CodexHome string
}

type codexAppServerThread struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Preview        string `json:"preview"`
	Cwd            string `json:"cwd"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
	Ephemeral      bool   `json:"ephemeral"`
	Source         string `json:"source"`
	Originator     string `json:"originator"`
	ParentThreadID string `json:"parentThreadId"`
	Status         struct {
		Type        string   `json:"type"`
		ActiveFlags []string `json:"activeFlags"`
	} `json:"status"`
	Turns []codexAppServerTurn `json:"turns"`
}

type codexAppServerTurn struct {
	ID    string               `json:"id"`
	Items []codexAppServerItem `json:"items"`
}

type codexAppServerItem struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Text    string `json:"text"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type codexAppServerCacheEntry struct {
	at   time.Time
	rows []map[string]any
}

var (
	codexAppServerCacheMu sync.Mutex
	codexAppServerCache   = map[string]codexAppServerCacheEntry{}
)

const codexAppServerCacheTTL = time.Second

func invalidateCodexAppServerCache(home string) {
	codexAppServerCacheMu.Lock()
	delete(codexAppServerCache, home)
	codexAppServerCacheMu.Unlock()
}

func codexThreadSessionID(threadID string) (string, bool) {
	raw := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(threadID), "-", ""))
	if len(raw) != 32 {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", false
		}
	}
	return raw, true
}

func codexSessionIDToUUID(sessionID string) (string, bool) {
	raw, ok := codexThreadSessionID(sessionID)
	if !ok {
		return "", false
	}
	return raw[0:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:32], true
}

func codexAppServerAddress(socketPath, sessionID string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(socketPath) + "\n" + sessionID))
	return CodexAppServerAddressPrefix + hex.EncodeToString(sum[:6])
}

func codexHomeForSocket(socketPath string) string {
	cleaned := filepath.Clean(socketPath)
	if filepath.Base(cleaned) == "app-server-control.sock" && filepath.Base(filepath.Dir(cleaned)) == "app-server-control" {
		return filepath.Dir(filepath.Dir(cleaned))
	}
	return ""
}

func (r *LocalRuntime) discoverCodexAppServerEndpoints() []codexAppServerEndpoint {
	var candidates []codexAppServerEndpoint
	add := func(socketPath, codexHome string) {
		if socketPath == "" {
			return
		}
		cleaned := filepath.Clean(socketPath)
		info, err := os.Stat(cleaned)
		if err != nil || info.Mode()&os.ModeSocket == 0 {
			return
		}
		if codexHome == "" {
			codexHome = codexHomeForSocket(cleaned)
		}
		for _, existing := range candidates {
			if existing.Socket == cleaned {
				return
			}
			if other, err := os.Stat(existing.Socket); err == nil && os.SameFile(info, other) {
				return
			}
		}
		candidates = append(candidates, codexAppServerEndpoint{Socket: cleaned, CodexHome: codexHome})
	}

	realHome, _ := os.UserHomeDir()
	isolatedHome := r.Home != "" && realHome != "" && filepath.Clean(r.Home) != filepath.Clean(realHome)
	withinHome := func(path string) bool {
		if !isolatedHome || path == "" {
			return true
		}
		rel, err := filepath.Rel(r.Home, path)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}

	if r.Home != "" {
		chatgptHome := filepath.Join(r.Home, ".local/fennec/chatgpt/codex")
		add(CodexAppServerSocket(chatgptHome), chatgptHome)

		if setup.NativeAgent(r.Home, "codex") {
			if env, err := setup.NativeAgentEnvironment(r.Home, "codex"); err == nil {
				for _, entry := range env {
					if codexHome, ok := strings.CutPrefix(entry, "CODEX_HOME="); ok && codexHome != "" {
						add(CodexAppServerSocket(codexHome), codexHome)
					}
				}
			}
		}

		defaultHome := filepath.Join(r.Home, ".codex")
		add(CodexAppServerSocket(defaultHome), defaultHome)
	}
	if envHome := os.Getenv("CODEX_HOME"); envHome != "" && withinHome(envHome) {
		add(CodexAppServerSocket(envHome), envHome)
	}

	for _, ep := range discoverProcCodexAppServerEndpoints(r.Home) {
		if withinHome(ep.Socket) || withinHome(ep.CodexHome) {
			add(ep.Socket, ep.CodexHome)
		}
	}
	return candidates
}

func discoverProcCodexAppServerEndpoints(defaultHome string) []codexAppServerEndpoint {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []codexAppServerEndpoint
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		rawCmd, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline"))
		if err != nil || len(rawCmd) == 0 {
			continue
		}
		args := strings.Split(strings.TrimRight(string(rawCmd), "\x00"), "\x00")
		listen := ""
		hasAppServer := false
		for i := 0; i < len(args); i++ {
			if args[i] == "app-server" {
				hasAppServer = true
				continue
			}
			if !hasAppServer {
				continue
			}
			if args[i] == "--listen" && i+1 < len(args) {
				listen = args[i+1]
				i++
			} else if value, ok := strings.CutPrefix(args[i], "--listen="); ok {
				listen = value
			}
		}
		if !hasAppServer || !strings.HasPrefix(listen, "unix://") {
			continue
		}
		codexHome := ""
		procHome := defaultHome
		if rawEnv, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "environ")); err == nil {
			for _, item := range strings.Split(string(rawEnv), "\x00") {
				if v, ok := strings.CutPrefix(item, "CODEX_HOME="); ok && v != "" {
					codexHome = v
				} else if v, ok := strings.CutPrefix(item, "HOME="); ok && v != "" {
					procHome = v
				}
			}
		}
		if codexHome == "" && procHome != "" {
			codexHome = filepath.Join(procHome, ".codex")
		}
		sock := strings.TrimPrefix(listen, "unix://")
		if sock == "" {
			if codexHome == "" {
				continue
			}
			sock = CodexAppServerSocket(codexHome)
		}
		out = append(out, codexAppServerEndpoint{Socket: sock, CodexHome: codexHome})
	}
	return out
}

type codexRPCClient struct {
	conn   *websocket.Conn
	nextID int
}

func dialCodexRPC(ctx context.Context, socketPath string, timeout time.Duration) (*codexRPCClient, error) {
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dialer := websocket.Dialer{
		NetDialContext: func(c context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(c, "unix", socketPath)
		},
		HandshakeTimeout: timeout,
	}
	conn, _, err := dialer.DialContext(dialCtx, "ws://localhost/", nil)
	if err != nil {
		return nil, err
	}
	client := &codexRPCClient{conn: conn}
	if err := client.initialize(dialCtx); err != nil {
		conn.Close()
		return nil, err
	}
	return client, nil
}

func (c *codexRPCClient) Close() {
	if c.conn != nil {
		_ = c.conn.Close()
	}
}

func (c *codexRPCClient) initialize(ctx context.Context) error {
	var result json.RawMessage
	if err := c.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "fennec", "version": "1.0"},
		"capabilities": map[string]any{"experimentalApi": true},
	}, &result); err != nil {
		return err
	}
	return c.notify(ctx, "initialized", nil)
}

func (c *codexRPCClient) notify(ctx context.Context, method string, params any) error {
	if deadline, ok := ctx.Deadline(); ok {
		_ = c.conn.SetWriteDeadline(deadline)
	}
	payload := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		payload["params"] = params
	}
	return c.conn.WriteJSON(payload)
}

func (c *codexRPCClient) call(ctx context.Context, method string, params any, out any) error {
	c.nextID++
	id := c.nextID
	if deadline, ok := ctx.Deadline(); ok {
		_ = c.conn.SetWriteDeadline(deadline)
		_ = c.conn.SetReadDeadline(deadline)
	}
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := c.conn.WriteJSON(req); err != nil {
		return err
	}
	for {
		msgType, data, err := c.conn.ReadMessage()
		if err != nil {
			return err
		}
		if msgType != websocket.TextMessage {
			continue
		}
		var env struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &env) != nil || env.ID == nil || *env.ID != id {
			continue
		}
		if env.Error != nil {
			return fmt.Errorf("codex app-server %s: %s", method, env.Error.Message)
		}
		if out != nil && len(env.Result) > 0 {
			if err := json.Unmarshal(env.Result, out); err != nil {
				return err
			}
		}
		return nil
	}
}

func (r *LocalRuntime) listCodexAppServerRows(ctx context.Context, herdrRows []map[string]any) []map[string]any {
	codexAppServerCacheMu.Lock()
	if cached, ok := codexAppServerCache[r.Home]; ok && time.Since(cached.at) < codexAppServerCacheTTL {
		rows := cloneSessionRows(cached.rows)
		codexAppServerCacheMu.Unlock()
		return rows
	}
	codexAppServerCacheMu.Unlock()

	liveHerdrCodexCwds := map[string]bool{}
	for _, row := range herdrRows {
		if row["state"] != "live" {
			continue
		}
		agent, _ := row["agent"].(string)
		if labels, ok := row["labels"].(map[string]any); ok {
			if la, _ := labels["fennec.agent"].(string); la != "" {
				agent = la
			}
		}
		if agent == "codex" {
			if cwd, _ := row["cwd"].(string); cwd != "" {
				liveHerdrCodexCwds[filepath.Clean(cwd)] = true
			}
		}
	}

	endpoints := r.discoverCodexAppServerEndpoints()
	seen := map[string]bool{}
	var rows []map[string]any
	for _, ep := range endpoints {
		threads, err := queryCodexAppServerThreads(ctx, ep.Socket)
		if err != nil {
			continue
		}
		for _, thread := range threads {
			if thread.Ephemeral || thread.ParentThreadID != "" {
				continue
			}
			sessionID, ok := codexThreadSessionID(thread.ID)
			if !ok || seen[sessionID] {
				continue
			}
			if thread.Source == "cli" && thread.Cwd != "" && liveHerdrCodexCwds[filepath.Clean(thread.Cwd)] {
				continue
			}
			seen[sessionID] = true
			rows = append(rows, codexThreadToRow(ep.Socket, sessionID, thread))
		}
	}

	sort.Slice(rows, func(i, j int) bool {
		ti, _ := rows[i]["status_ms"].(int64)
		tj, _ := rows[j]["status_ms"].(int64)
		if ti != tj {
			return ti > tj
		}
		ai, _ := rows[i]["address"].(string)
		aj, _ := rows[j]["address"].(string)
		return ai < aj
	})

	codexAppServerCacheMu.Lock()
	codexAppServerCache[r.Home] = codexAppServerCacheEntry{at: time.Now(), rows: cloneSessionRows(rows)}
	codexAppServerCacheMu.Unlock()
	return rows
}

func cloneSessionRows(rows []map[string]any) []map[string]any {
	if len(rows) == 0 {
		return nil
	}
	out := make([]map[string]any, len(rows))
	for i, row := range rows {
		cp := make(map[string]any, len(row))
		for k, v := range row {
			cp[k] = v
		}
		out[i] = cp
	}
	return out
}

func queryCodexAppServerThreads(ctx context.Context, socketPath string) ([]codexAppServerThread, error) {
	queryCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	client, err := dialCodexRPC(queryCtx, socketPath, 1500*time.Millisecond)
	if err != nil {
		return nil, err
	}
	defer client.Close()

	var loadedResp struct {
		Data []string `json:"data"`
	}
	_ = client.call(queryCtx, "thread/loaded/list", map[string]any{}, &loadedResp)

	var listResp struct {
		Data []codexAppServerThread `json:"data"`
	}
	if err := client.call(queryCtx, "thread/list", map[string]any{
		"archived":    false,
		"sourceKinds": []string{"vscode", "appServer"},
		"limit":       100,
	}, &listResp); err != nil {
		return nil, err
	}

	have := make(map[string]bool, len(listResp.Data))
	for _, t := range listResp.Data {
		have[t.ID] = true
	}
	var missingLoaded []string
	for _, id := range loadedResp.Data {
		if id != "" && !have[id] {
			missingLoaded = append(missingLoaded, id)
		}
	}
	if len(missingLoaded) > 0 {
		if len(missingLoaded) > 100 {
			missingLoaded = missingLoaded[:100]
		}
		var extraResp struct {
			Data []codexAppServerThread `json:"data"`
		}
		if err := client.call(queryCtx, "thread/list", map[string]any{
			"archived":          false,
			"includedThreadIds": missingLoaded,
			"limit":             len(missingLoaded),
		}, &extraResp); err == nil {
			listResp.Data = append(listResp.Data, extraResp.Data...)
		}
	}
	return listResp.Data, nil
}

func codexThreadStatusState(thread codexAppServerThread) string {
	switch thread.Status.Type {
	case "active":
		for _, flag := range thread.Status.ActiveFlags {
			if flag == "waitingOnApproval" || flag == "waitingOnUserInput" {
				return "blocked"
			}
		}
		return "working"
	case "systemError":
		return "error"
	default:
		return "idle"
	}
}

func codexThreadTitle(thread codexAppServerThread) string {
	if name := strings.TrimSpace(thread.Name); name != "" {
		return name
	}
	preview := strings.TrimSpace(thread.Preview)
	if preview == "" {
		return ""
	}
	if idx := strings.IndexAny(preview, "\r\n"); idx >= 0 {
		preview = strings.TrimSpace(preview[:idx])
	}
	if utf8.RuneCountInString(preview) > 80 {
		runes := []rune(preview)
		preview = strings.TrimSpace(string(runes[:80])) + "…"
	}
	return preview
}

func codexThreadToRow(socketPath, sessionID string, thread codexAppServerThread) map[string]any {
	createdMS := thread.CreatedAt * 1000
	statusMS := thread.UpdatedAt * 1000
	if statusMS == 0 {
		statusMS = createdMS
	}
	state := codexThreadStatusState(thread)
	return map[string]any{
		"address":    codexAppServerAddress(socketPath, sessionID),
		"name":       nil,
		"state":      "live",
		"agent":      "codex",
		"cwd":        thread.Cwd,
		"title":      codexThreadTitle(thread),
		"created_ms": createdMS,
		"status_ms":  statusMS,
		"turn":       0,
		"status": map[string]any{
			"app":   "codex",
			"state": state,
		},
		"labels": map[string]any{
			"fennec.session": sessionID,
			"fennec.agent":   "codex",
			"fennec.source":  "codex-app-server",
		},
	}
}

func (r *LocalRuntime) resolveCodexAppServer(ctx context.Context, address, sessionID string, includeTurns bool) (codexAppServerEndpoint, codexAppServerThread, string, error) {
	if !IsCodexAppServerAddress(address) || !sessionIDPattern.MatchString(sessionID) {
		return codexAppServerEndpoint{}, codexAppServerThread{}, "", fmt.Errorf("invalid terminal identity")
	}
	uuid, ok := codexSessionIDToUUID(sessionID)
	if !ok {
		return codexAppServerEndpoint{}, codexAppServerThread{}, "", fmt.Errorf("invalid terminal identity")
	}
	for _, ep := range r.discoverCodexAppServerEndpoints() {
		if codexAppServerAddress(ep.Socket, sessionID) != address {
			continue
		}
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		client, err := dialCodexRPC(readCtx, ep.Socket, 3*time.Second)
		if err != nil {
			cancel()
			continue
		}
		var resp struct {
			Thread codexAppServerThread `json:"thread"`
		}
		err = client.call(readCtx, "thread/read", map[string]any{
			"threadId":     uuid,
			"includeTurns": includeTurns,
		}, &resp)
		client.Close()
		cancel()
		if err == nil && resp.Thread.ID == uuid {
			return ep, resp.Thread, uuid, nil
		}
		return codexAppServerEndpoint{}, codexAppServerThread{}, "", SessionReferenceError{
			Code:    "session_unavailable",
			Message: "This cloud session is no longer available.",
		}
	}
	return codexAppServerEndpoint{}, codexAppServerThread{}, "", SessionReferenceError{
		Code:    "session_unavailable",
		Message: "This cloud session is no longer available.",
	}
}

func (r *LocalRuntime) codexAppServerTerminal(ctx context.Context, address, id string) (LocalTerminal, error) {
	_, thread, _, err := r.resolveCodexAppServer(ctx, address, id, false)
	if err != nil {
		return LocalTerminal{}, err
	}
	return LocalTerminal{
		Address: address,
		ID:      id,
		Agent:   "codex",
		State:   "live",
		Cwd:     thread.Cwd,
		Labels: map[string]string{
			"fennec.session": id,
			"fennec.agent":   "codex",
			"fennec.source":  "codex-app-server",
		},
	}, nil
}

func (r *LocalRuntime) findCodexBinary() (string, error) {
	return resolveCodexBinary(r.Home, r.Lookup)
}

func codexAppServerAttachArgs(socket, cwd, uuid string) []string {
	args := append([]string{}, agentcmd.NoUpdateArguments("codex")...)
	args = append(args, "--remote", "unix://"+socket)
	if cwd != "" {
		args = append(args, "-C", cwd)
	}
	args = append(args, "resume", uuid)
	return args
}

func (r *LocalRuntime) attachCodexAppServer(ctx context.Context, address, id string, input io.Reader, output, diagnostics io.Writer) (int, error) {
	ep, thread, uuid, err := r.resolveCodexAppServer(ctx, address, id, false)
	if err != nil {
		return 1, err
	}
	codexBin, err := r.findCodexBinary()
	if err != nil {
		return 1, fmt.Errorf("codex is not installed in the runtime")
	}
	cwd := thread.Cwd
	if cwd == "" {
		cwd = r.Home
	} else if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		cwd = r.Home
	}
	args := codexAppServerAttachArgs(ep.Socket, cwd, uuid)

	command := exec.CommandContext(ctx, codexBin, args...)
	if cwd != "" {
		command.Dir = cwd
	}
	env := make([]string, 0, len(os.Environ())+2)
	hasTerm := false
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "CODEX_HOME=") && ep.CodexHome != "" {
			continue
		}
		if strings.HasPrefix(entry, "TERM=") {
			hasTerm = true
		}
		env = append(env, entry)
	}
	if ep.CodexHome != "" {
		env = append(env, "CODEX_HOME="+ep.CodexHome)
	}
	if !hasTerm {
		env = append(env, "TERM=xterm-256color")
	}
	command.Env = env

	var runErr error
	if terminalInput, ok := input.(*os.File); ok && term.IsTerminal(int(terminalInput.Fd())) {
		runErr = runCodexAppServerAttachment(ctx, command, terminalInput, output)
	} else {
		command.Stdin = input
		command.Stdout = output
		command.Stderr = diagnostics
		runErr = command.Run()
	}
	if exit, ok := runErr.(*exec.ExitError); ok {
		code := exit.ExitCode()
		if code < 0 {
			code = 1
		}
		return code, nil
	}
	if runErr != nil {
		return 1, runErr
	}
	return 0, nil
}

// runCodexAppServerAttachment bridges a TTY to `codex --remote ... resume <id>`
// and cleanly terminates only the local TUI client on Ctrl-\ detach, leaving
// the app-server thread and any other connected clients untouched.
func runCodexAppServerAttachment(ctx context.Context, command *exec.Cmd, input *os.File, output io.Writer) error {
	state, err := term.MakeRaw(int(input.Fd()))
	if err != nil {
		return err
	}
	defer terminalstate.Restore(input, output, state)
	size, err := pty.GetsizeFull(input)
	if err != nil {
		size = &pty.Winsize{Rows: 40, Cols: 120}
	}
	master, err := pty.StartWithSize(command, size)
	if err != nil {
		return err
	}
	defer master.Close()
	local, cancel := context.WithCancel(ctx)
	defer cancel()
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	defer signal.Stop(resized)

	detached := false
	done := make(chan struct{})
	go func() {
		defer close(done)
		keys := terminalinput.Decoder{}
		for local.Err() == nil {
			select {
			case <-resized:
				if size, e := pty.GetsizeFull(input); e == nil {
					_ = pty.Setsize(master, size)
				}
			default:
			}
			events := []unix.PollFd{{Fd: int32(input.Fd()), Events: unix.POLLIN}}
			_, err := unix.Poll(events, keys.PollTimeout(100))
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			if err != nil {
				return
			}
			if events[0].Revents == 0 {
				if pending := keys.Flush(); len(pending) > 0 {
					if _, err := master.Write(pending); err != nil {
						return
					}
				}
				continue
			}
			buffer := make([]byte, 16384)
			n, err := unix.Read(int(input.Fd()), buffer)
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			if n <= 0 || err != nil {
				if command.Process != nil {
					_ = command.Process.Signal(syscall.SIGTERM)
				}
				return
			}
			data, detach := keys.Feed(buffer[:n])
			if detach {
				detached = true
				if command.Process != nil {
					_ = command.Process.Signal(syscall.SIGTERM)
				}
				return
			}
			if len(data) > 0 {
				if _, err = master.Write(data); err != nil {
					return
				}
			}
		}
	}()
	_, copyErr := io.Copy(output, master)
	cancel()
	<-done
	waitErr := command.Wait()
	if detached {
		return nil
	}
	if waitErr != nil {
		return waitErr
	}
	if copyErr != nil && !errors.Is(copyErr, syscall.EIO) && !errors.Is(copyErr, os.ErrClosed) {
		return copyErr
	}
	return nil
}

func (r *LocalRuntime) stopCodexAppServerSession(ctx context.Context, address, id string) (LocalTerminal, error) {
	started := time.Now()
	ep, thread, uuid, err := r.resolveCodexAppServer(ctx, address, id, false)
	if err != nil {
		return LocalTerminal{}, err
	}
	stopCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client, err := dialCodexRPC(stopCtx, ep.Socket, 3*time.Second)
	if err != nil {
		return LocalTerminal{}, fmt.Errorf("stop not confirmed; inspect session before retrying")
	}
	defer client.Close()
	var resp json.RawMessage
	if err := client.call(stopCtx, "thread/archive", map[string]any{"threadId": uuid}, &resp); err != nil {
		return LocalTerminal{}, fmt.Errorf("stop not confirmed; inspect session before retrying")
	}
	invalidateCodexAppServerCache(r.Home)
	return LocalTerminal{
		Address: address,
		ID:      id,
		Agent:   "codex",
		State:   "finished",
		Cwd:     thread.Cwd,
		Timings: map[string]float64{"stop_archive": float64(time.Since(started).Microseconds()) / 1000},
	}, nil
}

func (r *LocalRuntime) readCodexAppServerSession(ctx context.Context, address, id string) (json.RawMessage, error) {
	_, thread, _, err := r.resolveCodexAppServer(ctx, address, id, true)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, turn := range thread.Turns {
		for _, item := range turn.Items {
			text := strings.TrimSpace(item.Text)
			if text == "" {
				var parts []string
				for _, part := range item.Content {
					if t := strings.TrimSpace(part.Text); t != "" {
						parts = append(parts, t)
					}
				}
				text = strings.Join(parts, "\n")
			}
			if text == "" {
				continue
			}
			prefix := ""
			switch {
			case item.Role == "user" || item.Type == "userMessage":
				prefix = "> "
			case item.Role == "assistant" || item.Type == "agentMessage":
				prefix = ""
			default:
				continue
			}
			for _, line := range strings.Split(text, "\n") {
				lines = append(lines, prefix+line)
			}
		}
	}
	terminal := LocalTerminal{
		Address: address,
		ID:      id,
		Agent:   "codex",
		State:   "live",
		Cwd:     thread.Cwd,
		Labels: map[string]string{
			"fennec.session": id,
			"fennec.agent":   "codex",
			"fennec.source":  "codex-app-server",
		},
	}
	screen, _ := json.Marshal(map[string]any{"lines": lines})
	return json.Marshal(map[string]any{"terminal": terminal, "screen": json.RawMessage(screen)})
}

func (r *LocalRuntime) sendCodexAppServerSession(ctx context.Context, address, id, text string) (json.RawMessage, error) {
	if IsLoneEnter(text) {
		return json.Marshal(map[string]any{"receipt": map[string]any{"ok": true}})
	}
	started := time.Now()
	ep, _, uuid, err := r.resolveCodexAppServer(ctx, address, id, false)
	if err != nil {
		return nil, err
	}
	sendCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	client, err := dialCodexRPC(sendCtx, ep.Socket, 3*time.Second)
	if err != nil {
		return nil, fmt.Errorf("input outcome unknown; inspect before retrying")
	}
	defer client.Close()
	var resumeResp struct {
		Thread struct {
			ID string `json:"id"`
		} `json:"thread"`
	}
	resumeMethod, resumeParams := agentcmd.SessionRequest("codex", uuid, nil)
	if err := client.call(sendCtx, resumeMethod, resumeParams, &resumeResp); err != nil || resumeResp.Thread.ID != uuid {
		invalidateCodexAppServerCache(r.Home)
		return nil, fmt.Errorf("Codex could not resume this conversation. Check the original session and retry. No input was sent.")
	}
	var turnResp json.RawMessage
	if err := client.call(sendCtx, "turn/start", map[string]any{
		"threadId": uuid,
		"input":    []map[string]any{{"type": "text", "text": text}},
	}, &turnResp); err != nil {
		return nil, fmt.Errorf("input outcome unknown; inspect before retrying")
	}
	invalidateCodexAppServerCache(r.Home)
	return json.Marshal(map[string]any{
		"receipt":    turnResp,
		"timings_ms": map[string]float64{"app_server_send": float64(time.Since(started).Microseconds()) / 1000},
	})
}

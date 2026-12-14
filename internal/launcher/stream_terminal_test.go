package launcher

import (
	"context"
	"encoding/json"
	cloudruntime "fennec/internal/runtime"
	"fennec/internal/terminalstate"
	"fennec/internal/terminalstream"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/creack/pty"
)

func TestStreamExitChild(t *testing.T) {
	home := os.Getenv("FENNEC_STREAM_EXIT_HOME")
	if home == "" {
		return
	}
	id := strings.Repeat("a", 32)
	plan := LaunchPlan{StreamPath: filepath.Join(home, ".config/fennec/ipc", "terminal-"+id), RuntimeID: "01a1b144-56c1-7fc2-a4ab-cf8d84f8543e", SessionID: id, Agent: "codex", Resume: true}
	if err := ExecuteStream(plan, LaunchIntent{RequestID: id, Agent: "codex"}, home, func() {}); err != nil {
		fmt.Fprintln(os.Stderr, "STREAM_FAILED", err)
		os.Exit(2)
	}
	os.Exit(0)
}

func TestExitFrameSurvivesFinalCreditWriteFailure(t *testing.T) {
	testStreamTerminalCleanup(t, false)
}

func TestDisconnectedStreamClearsMouseReportingBeforeError(t *testing.T) {
	testStreamTerminalCleanup(t, true)
}

func testStreamTerminalCleanup(t *testing.T, disconnect bool) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "fn-stream-exit-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	directory := filepath.Join(home, ".config/fennec/ipc")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(directory, "terminal-"+id), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		defer conn.Close()
		var hello terminalstream.Frame
		if json.NewDecoder(conn).Decode(&hello) != nil {
			return
		}
		conn.CloseRead()
		encoder := json.NewEncoder(conn)
		encoder.Encode(terminalstream.Frame{Type: "receipt", ID: id, Terminal: &cloudruntime.LocalTerminal{ID: id, Agent: "codex", Address: "t1", State: "live"}})
		encoder.Encode(terminalstream.Frame{Type: "data", ID: id, Data: []byte("\x1b[>3u\x1b[>5u\x1b[?1049h\x1b[>3u\x1b[=3;1u\x1b[>4;2m\x1b[?1003h\x1b[?1006hTAIL")})
		if !disconnect {
			encoder.Encode(terminalstream.Frame{Type: "exit", ID: id, Code: 0})
		}
	}()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "-test.run=^TestStreamExitChild$")
	command.Env = append(os.Environ(), "FENNEC_STREAM_EXIT_HOME="+home, "TERM=xterm-256color")
	terminal, err := pty.Start(command)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	output, _ := io.ReadAll(terminal)
	err = command.Wait()
	text := string(output)
	reset := strings.Index(text, terminalstate.Reset)
	if (err != nil) != disconnect || !strings.Contains(text, "TAIL") || reset < strings.Index(text, "TAIL") {
		t.Fatalf("terminal cleanup failed: %v %q", err, output)
	}
	if disconnect && (strings.Index(text, "STREAM_FAILED") < reset) {
		t.Fatalf("error printed before reporting disabled: %q", output)
	}
}
func TestCtrlCDetachPrintsAttachNoticeAfterAltScreenExit(t *testing.T) {
	for _, interrupt := range []os.Signal{nil, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		name := "keyboard"
		if interrupt != nil {
			name = interrupt.String()
		}
		t.Run(name, func(t *testing.T) { testTerminalDetach(t, interrupt) })
	}
}

func testTerminalDetach(t *testing.T, interrupt os.Signal) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "fn-stream-detach-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	directory := filepath.Join(home, ".config/fennec/ipc")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(directory, "terminal-"+id), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		conn, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		defer conn.Close()
		dec := json.NewDecoder(conn)
		enc := json.NewEncoder(conn)
		var hello terminalstream.Frame
		if dec.Decode(&hello) != nil {
			return
		}
		_ = enc.Encode(terminalstream.Frame{Type: "receipt", ID: id, Terminal: &cloudruntime.LocalTerminal{ID: id, Agent: "codex", Address: "t1", State: "live"}})
		_ = enc.Encode(terminalstream.Frame{Type: "data", ID: id, Data: []byte("\x1b[>3u\x1b[?1049h\x1b[>3u\x1b[>5uALT_TUI")})
		for {
			var frame terminalstream.Frame
			if dec.Decode(&frame) != nil {
				return
			}
			if frame.Type == "input" && strings.Contains(string(frame.Data), "\x1c") {
				_ = enc.Encode(terminalstream.Frame{Type: "exit", ID: id, Code: 0})
				return
			}
		}
	}()

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "-test.run=^TestStreamDetachMainChild$")
	command.Env = append(os.Environ(), "FENNEC_STREAM_DETACH_HOME="+home, "TERM=xterm-256color")
	terminal, err := pty.Start(command)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()

	var collected strings.Builder
	sentCtrlC := false
	buf := make([]byte, 1024)
	for {
		n, readErr := terminal.Read(buf)
		if n > 0 {
			collected.Write(buf[:n])
			if !sentCtrlC && strings.Contains(collected.String(), "ALT_TUI") {
				sentCtrlC = true
				if interrupt == nil {
					_, _ = terminal.Write([]byte{3})
				} else if err := command.Process.Signal(interrupt); err != nil {
					t.Fatal(err)
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	if err := command.Wait(); err != nil {
		t.Fatalf("expected exit 0 on Ctrl+C detach, got %v (%q)", err, collected.String())
	}
	text := collected.String()
	resetIdx := strings.Index(text, terminalstate.Reset)
	noticeIdx := strings.Index(text, "fen attach "+id)
	if resetIdx < 0 || noticeIdx < 0 || noticeIdx < resetIdx {
		t.Fatalf("expected attach notice AFTER ?1049l alt-screen exit, got: %q", text)
	}
}

func TestStreamDetachMainChild(t *testing.T) {
	home := os.Getenv("FENNEC_STREAM_DETACH_HOME")
	if home == "" {
		return
	}
	id := strings.Repeat("a", 32)
	plan := LaunchPlan{StreamPath: filepath.Join(home, ".config/fennec/ipc", "terminal-"+id), RuntimeID: "01a1b144-56c1-7fc2-a4ab-cf8d84f8543e", SessionID: id, Agent: "codex", Resume: true}
	err := ExecuteStream(plan, LaunchIntent{RequestID: id, Agent: "codex"}, home, func() {})
	if detached, ok := err.(DetachedError); ok {
		if text := detached.Notice(); text != "" {
			fmt.Fprintln(os.Stderr, text)
		}
		os.Exit(detached.ExitCode())
	}
	os.Exit(2)
}

func TestCtrlCDetachClearsInlineTUIFooterWithoutWipingHistory(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "fn-stream-inline-detach-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	directory := filepath.Join(home, ".config/fennec/ipc")
	if err := os.MkdirAll(directory, 0700); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(directory, "terminal-"+id), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	gotDetach := make(chan bool, 1)
	go func() {
		conn, err := listener.AcceptUnix()
		if err != nil {
			return
		}
		defer conn.Close()
		dec := json.NewDecoder(conn)
		enc := json.NewEncoder(conn)
		var hello terminalstream.Frame
		if dec.Decode(&hello) != nil {
			return
		}
		_ = enc.Encode(terminalstream.Frame{Type: "receipt", ID: id, Terminal: &cloudruntime.LocalTerminal{ID: id, Agent: "codex", Address: "t1", State: "live"}})
		// Inline primary-screen TUI (no ?1049h), cursor parked on input row 4 above two footer lines.
		inlineTUI := "\x1b[1;1Hbash-5.2$ echo history" +
			"\x1b[2;1Hhistory" +
			"\x1b[3;1Hbash-5.2$ fen launch codex" +
			"\x1b[4;1H> Ask Codex" +
			"\x1b[5;1H" +
			"\x1b[6;1H" + strings.Repeat(" ", 88) + "action" +
			"\x1b[7;1H0 agents · ? for shortcuts" +
			"\x1b[4;3H\x1b[?25l"
		_ = enc.Encode(terminalstream.Frame{Type: "data", ID: id, Data: []byte(inlineTUI)})
		for {
			var frame terminalstream.Frame
			if dec.Decode(&frame) != nil {
				return
			}
			if frame.Type == "input" && strings.Contains(string(frame.Data), "\x1c") {
				gotDetach <- true
				_ = enc.Encode(terminalstream.Frame{Type: "exit", ID: id, Code: 0})
				return
			}
		}
	}()

	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "-test.run=^TestStreamDetachMainChild$")
	command.Env = append(os.Environ(), "FENNEC_STREAM_DETACH_HOME="+home, "TERM=xterm-256color", "NO_COLOR=1")
	terminal, err := pty.StartWithSize(command, &pty.Winsize{Rows: 12, Cols: 120})
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()

	var collected strings.Builder
	sentCtrlC := false
	buf := make([]byte, 1024)
	for {
		n, readErr := terminal.Read(buf)
		if n > 0 {
			collected.Write(buf[:n])
			if !sentCtrlC && strings.Contains(collected.String(), "? for shortcuts") {
				sentCtrlC = true
				_, _ = terminal.Write([]byte{3})
			}
		}
		if readErr != nil {
			break
		}
	}
	if err := command.Wait(); err != nil {
		t.Fatalf("expected exit 0 on Ctrl+C detach, got %v (%q)", err, collected.String())
	}
	select {
	case <-gotDetach:
	default:
		t.Fatal("expected Ctrl+C to send detach (0x1c) to keep cloud session running")
	}

	// Render the PTY output followed by a shell prompt on a 12x120 VT grid.
	lines := renderMinimalVT(12, 120, collected.String()+"bash-5.2$ ")
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "bash-5.2$ echo history") || !strings.Contains(joined, "bash-5.2$ fen launch codex") {
		t.Fatalf("prior scrollback/history was wiped:\n%s", joined)
	}
	if strings.Contains(joined, "sessions.ction") || strings.Contains(joined, "action") {
		t.Fatalf("inline TUI footer bled onto detach notice line:\n%s", joined)
	}
	if strings.Contains(joined, "? for shortcuts") || strings.Contains(joined, "ents ·") {
		t.Fatalf("inline TUI last line bled onto shell prompt:\n%s", joined)
	}
	foundPrompt := false
	for _, line := range lines {
		if strings.TrimRight(line, " ") == "bash-5.2$" {
			foundPrompt = true
			break
		}
	}
	if !foundPrompt {
		t.Fatalf("expected clean shell prompt line, got:\n%s", joined)
	}
}

func renderMinimalVT(rows, cols int, stream string) []string {
	grid := make([][]rune, rows)
	for r := range grid {
		grid[r] = make([]rune, cols)
		for c := range grid[r] {
			grid[r][c] = ' '
		}
	}
	row, col := 0, 0
	for i := 0; i < len(stream); {
		if stream[i] == 0x1b && i+1 < len(stream) && stream[i+1] == '[' {
			j := i + 2
			for j < len(stream) && (stream[j] < 0x40 || stream[j] > 0x7e) {
				j++
			}
			if j < len(stream) {
				params := stream[i+2 : j]
				final := stream[j]
				switch final {
				case 'H':
					r, c := 1, 1
					if params != "" {
						_, _ = fmt.Sscanf(params, "%d;%d", &r, &c)
					}
					row = max(0, min(rows-1, r-1))
					col = max(0, min(cols-1, c-1))
				case 'J':
					if params == "" || params == "0" {
						for c := col; c < cols; c++ {
							grid[row][c] = ' '
						}
						for r := row + 1; r < rows; r++ {
							for c := 0; c < cols; c++ {
								grid[r][c] = ' '
							}
						}
					} else if params == "2" {
						for r := 0; r < rows; r++ {
							for c := 0; c < cols; c++ {
								grid[r][c] = ' '
							}
						}
					}
				}
				i = j + 1
				continue
			}
		}
		if stream[i] == 0x1b && i+1 < len(stream) {
			i += 2
			continue
		}
		switch stream[i] {
		case '\r':
			col = 0
		case '\n':
			if row < rows-1 {
				row++
			}
		default:
			r, size := utf8.DecodeRuneInString(stream[i:])
			if r >= 0x20 && col < cols {
				grid[row][col] = r
				col++
			}
			i += size
			continue
		}
		i++
	}
	out := make([]string, rows)
	for r := range grid {
		out[r] = strings.TrimRight(string(grid[r]), " ")
	}
	return out
}

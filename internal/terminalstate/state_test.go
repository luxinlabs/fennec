package terminalstate

import (
	"bytes"
	"errors"
	"github.com/creack/pty"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
	"os"
	"reflect"
	"strings"
	"testing"
)

type checkingWriter struct {
	t     *testing.T
	input *os.File
	raw   *term.State
	bytes.Buffer
	fail bool
}

func (w *checkingWriter) Write(p []byte) (int, error) {
	current, err := term.GetState(int(w.input.Fd()))
	if err != nil || !reflect.DeepEqual(current, w.raw) {
		w.t.Fatal("echo restored before reporting disabled", err)
	}
	if w.fail {
		return 0, errors.New("output disconnected")
	}
	return w.Buffer.Write(p)
}
func TestRestoreDisablesReportingBeforeEchoAndDiscardsQueuedReports(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "disconnect", true: "output_failure"}[fail], func(t *testing.T) {
			master, slave, err := pty.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer master.Close()
			defer slave.Close()
			saved, err := term.MakeRaw(int(slave.Fd()))
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := term.GetState(int(slave.Fd()))
			_, err = master.Write([]byte("\x1b[<35;29;36M\x1b[112;1:3u\x1b[105;1:3u"))
			if err != nil {
				t.Fatal(err)
			}
			poll := []unix.PollFd{{Fd: int32(slave.Fd()), Events: unix.POLLIN}}
			if n, e := unix.Poll(poll, 1000); e != nil || n == 0 {
				t.Fatal("input not queued", e)
			}
			output := &checkingWriter{t: t, input: slave, raw: raw, fail: fail}
			err = Restore(slave, output, saved)
			if (err != nil) != fail {
				t.Fatal(err)
			}
			restored, e := term.GetState(int(slave.Fd()))
			if e != nil || !reflect.DeepEqual(restored, saved) {
				t.Fatal("termios not restored", e)
			}
			if !fail {
				assertKeyboardReset(t, output.String())
				for _, mode := range []string{"1", "9", "1000", "1001", "1002", "1003", "1004", "1005", "1006", "1015", "1016", "2004", "2026", "2031", "2048"} {
					if !strings.Contains(output.String(), "\x1b[?"+mode+"l") {
						t.Fatalf("mode %s left enabled", mode)
					}
				}
				if !strings.Contains(output.String(), "\x1b>") {
					t.Fatal("application keypad left enabled")
				}
				assertScreenCleanupAfterAltExit(t, output.String())
			}
			// Inspect the queue in raw mode, so canonical buffering cannot hide leftovers.
			again, e := term.MakeRaw(int(slave.Fd()))
			if e != nil {
				t.Fatal(e)
			}
			defer term.Restore(int(slave.Fd()), again)
			poll[0].Revents = 0
			if n, e := unix.Poll(poll, 0); e != nil || n != 0 {
				t.Fatal("stale terminal input survived", n, e)
			}
		})
	}
}

func assertKeyboardReset(t *testing.T, output string) {
	t.Helper()
	before, after, found := strings.Cut(output, "\x1b[?1049l")
	if !found {
		t.Fatal("alternate screen was not exited")
	}
	for _, screen := range []string{before, after} {
		pop := strings.Index(screen, "\x1b[<65535u")
		reset := strings.Index(screen, "\x1b[=0;1u")
		if pop < 0 || reset < pop || !strings.Contains(screen, "\x1b[>4;0m") {
			t.Fatalf("keyboard stack or flags survived on a screen: %q", screen)
		}
	}
}
func assertScreenCleanupAfterAltExit(t *testing.T, output string) {
	t.Helper()
	_, after, found := strings.Cut(output, "\x1b[?1049l")
	if !found {
		t.Fatal("alternate screen was not exited")
	}
	sgr := strings.Index(after, "\x1b[0m")
	clearDown := strings.Index(after, "\x1b[J")
	if clearDown < 0 {
		clearDown = strings.Index(after, "\x1b[0J")
	}
	showCursor := strings.Index(after, "\x1b[?25h")
	if sgr < 0 || clearDown < sgr || showCursor < 0 {
		t.Fatalf("expected SGR reset then erase-to-end-of-screen and visible cursor after ?1049l, got: %q", after)
	}
	for _, forbidden := range []string{"\x1b[2J", "\x1b[3J", "\x1bc"} {
		if strings.Contains(output, forbidden) {
			t.Fatalf("restore must not wipe scrollback/screen unconditionally (%q): %q", forbidden, output)
		}
	}
}
func (w *checkingWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

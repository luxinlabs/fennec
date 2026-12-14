package cli

import (
	"context"
	"errors"
	"fennec/fenbase"
	"fennec/internal/terminalinput"
	"fennec/internal/terminalstate"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Carry the actual hc attachment's bytes, including native dialogs and escape
// sequences. The local decoder is the same one used by Fennec's attach path.
func fenbaseTerminalAttach(ctx context.Context, client *fenbase.Client, session, attachment string, input io.Reader, output io.Writer) error {
	file, ok := input.(*os.File)
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return errors.New("native terminal attach requires an interactive terminal")
	}
	state, err := term.MakeRaw(int(file.Fd()))
	if err != nil {
		return err
	}
	defer terminalstate.Restore(file, output, state)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errorsIn := make(chan error, 1)
	call := func(method string, params map[string]any) error {
		params["attachment"] = attachment
		callCtx, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		return client.Call(callCtx, method, session, params, nil)
	}
	resize := func() error {
		cols, rows, err := term.GetSize(int(file.Fd()))
		if err != nil {
			return err
		}
		return call("session.tui.resize", map[string]any{"cols": max(1, min(cols, 500)), "rows": max(1, min(rows, 300))})
	}
	if err := resize(); err != nil {
		return err
	}
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	defer signal.Stop(resized)
	done := make(chan struct{})
	go func() {
		defer close(done)
		decoder := terminalinput.Decoder{}
		for ctx.Err() == nil {
			select {
			case <-resized:
				if err := resize(); err != nil {
					errorsIn <- err
					cancel()
					return
				}
			default:
			}
			polls := []unix.PollFd{{Fd: int32(file.Fd()), Events: unix.POLLIN}}
			_, err := unix.Poll(polls, decoder.PollTimeout(100))
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			if err != nil {
				errorsIn <- err
				cancel()
				return
			}
			var data []byte
			detach := false
			if polls[0].Revents == 0 {
				data = decoder.Flush()
			} else {
				buffer := make([]byte, 16384)
				count, err := unix.Read(int(file.Fd()), buffer)
				if errors.Is(err, syscall.EINTR) {
					continue
				}
				if err != nil || count <= 0 {
					cancel()
					return
				}
				data, detach = decoder.Feed(buffer[:count])
			}
			if len(data) > 0 {
				if err := call("session.tui.write", map[string]any{"data": data}); err != nil {
					errorsIn <- err
					cancel()
					return
				}
			}
			if detach {
				cancel()
				return
			}
		}
	}()
	defer func() { cancel(); <-done }()
	after := int64(0)
	for ctx.Err() == nil {
		var result struct {
			Data   []byte `json:"data"`
			After  int64  `json:"after"`
			Next   int64  `json:"next"`
			Exited bool   `json:"exited"`
		}
		err := client.Call(ctx, "session.tui.read", session, map[string]any{"attachment": attachment, "after": after}, &result)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			return err
		}
		if result.After != after {
			return errors.New("terminal output was interrupted; reattach for a fresh screen")
		}
		if _, err := output.Write(result.Data); err != nil {
			return err
		}
		after = result.Next
		if result.Exited {
			return nil
		}
	}
	select {
	case err := <-errorsIn:
		return err
	default:
		return nil
	}
}

package launcher

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/filewatch"
	"fennec/internal/hookbridge"
	"fennec/internal/launchprofile"
	cloudruntime "fennec/internal/runtime"
	"fennec/internal/terminalinput"
	"fennec/internal/terminalstate"
	"fennec/internal/terminalstream"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

type RemoteExitError struct{ Code int }

type DetachedError struct {
	SessionID string
	Agent     string
	Silent    bool
}

func (intent LaunchIntent) detached() DetachedError {
	return DetachedError{SessionID: intent.RequestID, Agent: intent.Agent}
}

func (DetachedError) Error() string { return "detached" }
func (DetachedError) ExitCode() int { return 0 }
func (err DetachedError) Notice() string {
	if err.Silent {
		return ""
	}
	notice := terminalDisconnectMessage(err.SessionID)
	if err.Agent == "codex" {
		notice += "\nCodex may still hold the conversation lock. After /fork, reattach and use /resume inside Codex to return to the original chat."
	}
	return "\n" + notice
}

func (err RemoteExitError) Error() string {
	return fmt.Sprintf("remote agent exited with status %d", err.Code)
}
func (err RemoteExitError) ExitCode() int { return err.Code }

type StreamLostError struct{ Receipt LaunchReceipt }

func (err StreamLostError) Error() string {
	return terminalDisconnectMessage(err.Receipt.SessionID)
}

func ExecuteStream(plan LaunchPlan, intent LaunchIntent, home string, ready func(), recovery ...StreamRecovery) error {
	defer markAttached(intent.RequestID)()
	if len(recovery) > 0 {
		return executeRecoveringStream(plan, intent, home, ready, nil, recovery[0])
	}
	return executeStream(plan, intent, home, ready, nil)
}

type preparedDisplay struct {
	facts *terminalstream.DisplayFacts
	input []byte
}

func executeStream(plan LaunchPlan, intent LaunchIntent, home string, ready func(), prepared *preparedDisplay, owners ...*streamOwner) error {
	launchprofile.Record("stream.enter", time.Now(), 0)
	var owner *streamOwner
	if len(owners) > 0 {
		owner = owners[0]
	}
	streamID := plan.StreamID
	if streamID == "" {
		streamID = intent.RequestID
	}
	if plan.StreamPath != filepath.Join(home, ".config/fennec/ipc", "terminal-"+streamID) || plan.SessionID != intent.RequestID || plan.Agent != intent.Agent {
		return fmt.Errorf("invalid terminal stream identity")
	}
	parent := context.Background()
	if owner != nil {
		parent = owner.ctx
	}
	ctx, cancel := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	connection, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", plan.StreamPath)
	if err != nil {
		if owner != nil && owner.receipt.SessionID != "" {
			return StreamLostError{owner.receipt}
		}
		return err
	}
	defer connection.Close()
	window := terminalstream.NewCreditWindow()
	stop := context.AfterFunc(ctx, func() { window.Close(); connection.Close() })
	defer stop()
	var writeMu sync.Mutex
	encoder := json.NewEncoder(connection)
	send := func(frame terminalstream.Frame) error {
		frame.ID = streamID
		writeMu.Lock()
		defer writeMu.Unlock()
		return encoder.Encode(frame)
	}
	columns, rows, err := term.GetSize(int(os.Stdin.Fd()))
	if err != nil || columns < 20 || rows < 5 {
		// No terminal, or one not laid out yet: a 0x0 size would shrink the agent (FEN-37).
		columns, rows = 120, 40
	}
	interactive := term.IsTerminal(int(os.Stdin.Fd()))
	titles := &SessionTitleWriter{Writer: viewerStdout(), SessionID: intent.RequestID}
	defer titles.Flush()
	engine := newPredictor(titles, intent.Agent, home, rows, columns, interactive && term.IsTerminal(int(os.Stdout.Fd())))
	var mice *mouseCoalescer
	defer func() { recordPredictionStats(engine, intent.Agent, home, rows, columns, mice) }()
	defer engine.Close()
	if owner != nil {
		owner.engine.Store(engine)
		defer owner.engine.CompareAndSwap(engine, nil)
	}
	interaction := terminalstream.InteractionEncoder{ImagePaste: true}
	var imagePaste, imageWebP, cadence atomic.Bool
	receiptReady := make(chan struct{})
	pasteNotice := func() { fmt.Fprint(os.Stderr, "\a\r\nCould not paste image, try copying it again\r\n") }
	sendInput := func(data []byte, stamp inputStamp) error {
		wasPasting := interaction.Pasting()
		encoded := interaction.Frames(data)
		pasted := wasPasting || interaction.Pasting() || bytes.Contains(data, []byte("\x1b[200~"))
		frames := framesWithSequence(encoded, stamp, cadence.Load(), pasted)
		for _, frame := range frames {
			if frame.Type == "clipboard" {
				select {
				case <-receiptReady:
				case <-ctx.Done():
					return ctx.Err()
				}
				if imagePaste.Load() {
					rejected := func() { engine.RejectImage(); pasteNotice() }
					if err := sendClipboardImage(ctx, frame.Data, frame.Seq, window, send, readClipboardImage, rejected, engine.RejectImage, imageWebP.Load()); err != nil {
						return err
					}
					continue
				}
				frame.Type = "input"
			}
			if err := send(frame); err != nil {
				return err
			}
		}
		return nil
	}
	// Mouse reports (wheel, pointer moves) are sent in bursts; see
	// mouseCoalescer.
	mice = newMouseCoalescer(sendInput, engine.EchoAck)
	defer mice.Close()
	if interactive && owner == nil {
		state, err := term.MakeRaw(int(os.Stdin.Fd()))
		if err != nil {
			return err
		}
		defer terminalstate.Restore(os.Stdin, os.Stdout, state)
		fmt.Fprint(os.Stdout, "\x1b[?1004h")
	}
	var display *terminalstream.DisplayFacts
	var earlyInput []byte
	if prepared != nil {
		display, earlyInput = prepared.facts, prepared.input
	} else {
		probeDone := launchprofile.Begin("terminal.local_display")
		display, earlyInput, err = probeDisplay(os.Stdin, os.Stdout)
		probeDone()
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	hooks, err := prepareLocalHooks(ctx, plan, home)
	if err != nil {
		return err
	}
	defer hooks.close()
	var termEnv map[string]string
	if interactive {
		termEnv = cloudruntime.CaptureLocalTerminalEnv()
	}
	if err := send(terminalstream.Frame{Type: "connect", Rows: rows, Columns: columns, Term: os.Getenv("TERM"), TermEnv: termEnv, Display: display, HookBridge: hooks != nil, Features: streamFeatures(engine)}); err != nil {
		if owner != nil && owner.receipt.SessionID != "" {
			return StreamLostError{owner.receipt}
		}
		return err
	}
	followViewState(ctx, os.Getenv(ViewStateEnv), send)
	inputDone := make(chan struct{})
	var hookWorkers sync.WaitGroup
	defer hookWorkers.Wait()
	var detached atomic.Bool
	go func() {
		defer close(inputDone)
		if owner != nil {
			if owner.pumpInput(ctx, window, mice.Send) != nil {
				cancel()
			}
			return
		}
		buffer := make([]byte, terminalstream.Chunk)
		keys := terminalinput.Decoder{}
		var lastKey time.Time
		for len(earlyInput) > 0 {
			count := window.Take(min(len(earlyInput), terminalstream.Chunk))
			if count == 0 {
				return
			}
			data, detach := keys.Feed(earlyInput[:count])
			earlyInput = earlyInput[count:]
			if len(data) > 0 {
				if err := mice.Send(data, stampInput(engine, data, &lastKey)); err != nil {
					cancel()
					return
				}
			}
			if detach {
				detached.Store(true)
				return
			}
		}
		for ctx.Err() == nil {
			poll := []unix.PollFd{{Fd: int32(os.Stdin.Fd()), Events: unix.POLLIN}}
			if _, err := unix.Poll(poll, keys.PollTimeout(100)); err != nil && !errors.Is(err, syscall.EINTR) {
				cancel()
				return
			}
			if poll[0].Revents == 0 {
				if pending := keys.Flush(); len(pending) > 0 {
					if err := mice.Send(pending, stampInput(engine, pending, &lastKey)); err != nil {
						cancel()
						return
					}
				}
				continue
			}
			count := window.Take(len(buffer))
			if count == 0 {
				return
			}
			length, err := unix.Read(int(os.Stdin.Fd()), buffer[:count])
			if err != nil {
				window.Add(count)
				if errors.Is(err, syscall.EINTR) {
					continue
				}
				cancel()
				return
			}
			if length == 0 {
				if !interactive {
					window.Add(count - 1)
					send(terminalstream.Frame{Type: "input", Data: []byte{4}})
					return
				}
				detached.Store(true)
				cancel()
				return
			}
			if length < count {
				window.Add(count - length)
			}
			data, detach := keys.Feed(buffer[:length])
			if len(data) == 0 {
				continue
			}
			if detach {
				detached.Store(true)
				launchprofile.Record("stream.detach_input", time.Now(), 0)
			}
			if err := mice.Send(data, stampInput(engine, data, &lastKey)); err != nil {
				cancel()
				return
			}
			if detach {
				launchprofile.Record("stream.detach_queued", time.Now(), 0)
				return
			}
		}
	}()
	resize := make(chan os.Signal, 1)
	signal.Notify(resize, syscall.SIGWINCH)
	defer signal.Stop(resize)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-resize:
				columns, rows, err := term.GetSize(int(os.Stdin.Fd()))
				if err == nil && columns >= 20 && rows >= 5 {
					engine.Resize(rows, columns)
					send(terminalstream.Frame{Type: "resize", Rows: rows, Columns: columns})
				}
			}
		}
	}()
	defer func() { cancel(); window.Close(); connection.Close(); <-inputDone }()
	scanner := bufio.NewScanner(connection)
	scanner.Buffer(make([]byte, 4096), 262144)
	confirmed := false
	hookSlots := make(chan struct{}, 16)
	var receipt LaunchReceipt
	connection.SetReadDeadline(time.Now().Add(90 * time.Second))
	if owner != nil && plan.Resume {
		connection.SetReadDeadline(time.Now().Add(15 * time.Second))
	}
	for scanner.Scan() {
		var frame terminalstream.Frame
		if json.Unmarshal(scanner.Bytes(), &frame) != nil || frame.ID != streamID {
			return fmt.Errorf("invalid terminal frame")
		}
		switch frame.Type {
		case "hook_request":
			var payload []byte
			if len(frame.HookID) != 32 || len(frame.HookRef) != 64 || len(frame.Result) > 2*hookbridge.PayloadLimit || json.Unmarshal(frame.Result, &payload) != nil || len(payload) > hookbridge.PayloadLimit {
				return fmt.Errorf("invalid local hook request")
			}
			select {
			case hookSlots <- struct{}{}:
				hookWorkers.Add(1)
				go func(frame terminalstream.Frame, payload []byte) {
					defer hookWorkers.Done()
					defer func() { <-hookSlots }()
					response := hooks.execute(ctx, frame.HookRef, payload)
					raw, _ := json.Marshal(response)
					_ = send(terminalstream.Frame{Type: "hook_reply", HookID: frame.HookID, Result: raw})
				}(frame, payload)
			default:
				raw, _ := json.Marshal(hookbridge.Unregistered())
				_ = send(terminalstream.Frame{Type: "hook_reply", HookID: frame.HookID, Result: raw})
			}
		case "receipt":
			if confirmed || frame.Terminal == nil || frame.Terminal.ID != intent.RequestID || frame.Terminal.Agent != intent.Agent {
				return fmt.Errorf("terminal receipt identity mismatch")
			}
			launchprofile.Session("stream.receipt", frame.Terminal.ID)
			receipt = LaunchReceipt{RuntimeID: plan.RuntimeID, SessionID: intent.RequestID, Agent: intent.Agent, Address: frame.Terminal.Address}
			if owner != nil {
				if owner.receipt.SessionID != "" && receipt != owner.receipt {
					return ReconnectStopped{Message: "The reconnected session identity could not be verified."}
				}
				owner.receipt = receipt
			}
			var saveErr error
			if plan.NoReceipt {
				// Viewed again through its own service, not by this receipt.
			} else if plan.Resume {
				saveErr = SaveReceipt(filepath.Join(home, ".config/fennec/launches"), receipt)
			} else {
				saveErr = savePlanReceipt(home, plan, intent, receipt)
			}
			if saveErr != nil {
				return saveErr
			}
			confirmed = true
			for _, capability := range frame.Capabilities {
				switch capability {
				case terminalstream.CapabilityImageWebP:
					imageWebP.Store(true)
				case terminalstream.CapabilityImagePaste:
					imagePaste.Store(true)
					engine.SetImagePaste(true)
				case terminalstream.CapabilityEchoAck:
					engine.SetEchoAck(true)
				case terminalstream.CapabilityInputCadence:
					cadence.Store(true)
				}
			}
			close(receiptReady)
			for _, stage := range []string{"journal_lock", "session_lookup", "workspace_prepare", "journal_sync", "herdr_spawn", "attach_lookup"} {
				if value, ok := frame.Terminal.Timings[stage]; ok {
					elapsed := time.Duration(value * float64(time.Millisecond))
					launchprofile.Record("guest."+stage, time.Now().Add(-elapsed), elapsed)
				}
			}
			if owner == nil {
				connection.SetReadDeadline(time.Time{})
			}
		case "data":
			for stage, value := range frame.Timings {
				if stage == "first_pty_read" || stage == "first_visible_output" {
					elapsed := time.Duration(value * float64(time.Millisecond))
					launchprofile.Record("guest."+stage, time.Now().Add(-elapsed), elapsed)
				}
			}
			if !confirmed || len(frame.Data) > terminalstream.Chunk {
				return fmt.Errorf("terminal output before receipt")
			}
			ready()
			if owner != nil {
				owner.usable()
				connection.SetReadDeadline(time.Time{})
			}
			if err := engine.Server(frame.Data); err != nil {
				return err
			}
			if len(frame.Data) > 0 {
				if err := send(terminalstream.Frame{Type: "credit", Bytes: len(frame.Data)}); err != nil {
					connection.SetReadDeadline(time.Now().Add(2 * time.Second))
				}
			}
		case "echo_ack":
			engine.Ack(frame.Seq, frame.Code == 1)
			mice.Ack(frame.Seq)
		case "paste_error":
			engine.RejectImage()
			if frame.Message == "Start a new Kimi session to enable image paste" {
				fmt.Fprint(os.Stderr, "\a\r\nStart a new Kimi session to enable image paste\r\n")
			} else {
				pasteNotice()
			}
		case "input_credit":
			if !window.Add(frame.Bytes) {
				return fmt.Errorf("invalid terminal input credit")
			}
		case "exit":
			if detached.Load() {
				return DetachedError{SessionID: intent.RequestID, Agent: intent.Agent, Silent: !interactive}
			}
			launchprofile.Record("stream.exit", time.Now(), 0)
			if !confirmed {
				return fmt.Errorf("terminal exited without receipt")
			}
			if frame.Code != 0 {
				return RemoteExitError{max(1, min(frame.Code, 255))}
			}
			return nil
		case "error":
			if frame.ErrorCode == "session_unavailable" || frame.ErrorCode == "session_identity_mismatch" {
				return ReconnectStopped{Message: frame.Message}
			}
			if confirmed {
				return StreamLostError{receipt}
			}
			if owner != nil && owner.receipt.SessionID != "" {
				return StreamLostError{owner.receipt}
			}
			return remoteFailure(intent, plan.Resume, frame.Message)
		default:
			return fmt.Errorf("unexpected terminal frame")
		}
	}
	if owner != nil {
		if owner.ctx.Err() != nil {
			return intent.detached()
		}
		if owner.receipt.SessionID != "" {
			return StreamLostError{owner.receipt}
		}
	}
	if detached.Load() || (confirmed && ctx.Err() != nil) {
		return DetachedError{SessionID: intent.RequestID, Agent: intent.Agent, Silent: !interactive}
	}
	if confirmed && ctx.Err() == nil {
		return StreamLostError{receipt}
	}
	return unconfirmed(intent, plan.Resume, fmt.Sprintf("stream ended before a receipt: %v", scanner.Err()))
}

// ViewStateEnv names a file whose contents say whether the window showing
// this attachment has it on screen ("hidden" or anything else). Fennec
// Desktop sets it for its cloud session views (FEN-468); the cloud then
// merges a hidden view's output into one frame every few seconds.
const ViewStateEnv = "FENNEC_VIEW_STATE"

// followViewState sends a "view" frame now and whenever the file changes.
func followViewState(ctx context.Context, path string, send func(terminalstream.Frame) error) {
	if path == "" {
		return
	}
	hidden := func() bool {
		data, err := os.ReadFile(path)
		return err == nil && strings.TrimSpace(string(data)) == "hidden"
	}
	changes := filewatch.Watch(ctx, []string{path}, time.Minute)
	last := hidden()
	send(terminalstream.Frame{Type: "view", Hidden: last})
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-changes:
				if now := hidden(); now != last {
					last = now
					if send(terminalstream.Frame{Type: "view", Hidden: now}) != nil {
						return
					}
				}
			}
		}
	}()
}

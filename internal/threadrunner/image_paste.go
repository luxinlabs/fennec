package threadrunner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"fennec/internal/agentinput"
	"fennec/internal/board"
	r "fennec/internal/runtime"
	"fennec/internal/setup"
)

var ErrInputUnconfirmed = errors.New("input delivery was not confirmed")

// errAgentBusy: Cursor holds the prompt in its follow-ups while it works and
// sends it when the turn ends. It is neither delivered nor lost yet.
var errAgentBusy = errors.New("the prompt waits in the agent's follow-ups while it works")

// PasteRequestImages uses the same herdr-core terminal.put path as Desktop's
// hc put, followed by its mode-aware bracketed paste/submit operation. Agent
// CLI flags and the user's system clipboard are never involved.
func PasteRequestImages(ctx context.Context, store board.Store, query func(context.Context, string, any) (json.RawMessage, error), terminal string, request board.Request, prompt string) error {
	if len(board.RequestAttachments(request)) == 0 {
		return nil
	}
	return SendRequest(ctx, store, query, terminal, request, prompt)
}

// SendRequest journals both text and images, so reconnects cannot submit twice.
func SendRequest(ctx context.Context, store board.Store, query func(context.Context, string, any) (json.RawMessage, error), terminal string, request board.Request, prompt string) error {
	return sendRequest(ctx, store, query, terminal, request, prompt, nil)
}

func sendRequest(ctx context.Context, store board.Store, query func(context.Context, string, any) (json.RawMessage, error), terminal string, request board.Request, prompt string, verify func(context.Context) error) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%w: %w", ErrInputUnconfirmed, err)
		}
	}()
	if len(request.Runs) > 0 {
		after := request.Runs[len(request.Runs)-1].InputAfter
		seen := map[string]bool{}
		for _, run := range request.Runs[:len(request.Runs)-1] {
			for _, uid := range run.InputUIDs {
				seen[uid] = true
			}
		}
		// A failed launch/turn does not prove its images reached the agent.
		// An explicit retry must retain those inputs, including legacy runs.
		if len(request.Runs) > 1 {
			previous := request.Runs[len(request.Runs)-2]
			if previous.State != board.NeedsYou && previous.State != board.Resolved {
				after, seen = 0, map[string]bool{}
			}
		}
		messages := []board.Message{}
		for _, m := range request.Messages {
			if len(seen) > 0 && !seen[m.UID] || len(seen) == 0 && m.ID > after {
				messages = append(messages, m)
			}
		}
		request.Messages = messages
	}
	images := board.RequestAttachments(request)
	root := filepath.Join(store.Home, ".fen/board/deliveries")
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	marker := deliveryMarker(store, request.Session)
	if data, err := os.ReadFile(marker); err == nil {
		if string(data) == "done" {
			return nil
		}
		// Pending is an ambiguous delivery (lost send reply or fen restart
		// mid-confirm). Do not type or press Enter again; the person may be
		// editing the draft. fen session status surfaces a visible placeholder.
		return fmt.Errorf("image paste outcome needs confirmation")
	}
	if request.Agent == "kimi" {
		if err := waitForKimiInput(ctx, query, terminal); err != nil {
			return err
		}
	}
	paths, err := uploadImages(ctx, store, query, terminal, images)
	if err != nil {
		return err
	}
	// A lost submit reply must not resubmit a request after reconnect/restart.
	file, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = file.WriteString("pending"); err == nil {
		err = file.Sync()
	}
	file.Close()
	if err != nil {
		return err
	}
	text := requestDeliveryText(images, paths, prompt)
	if verify != nil {
		if err = verify(ctx); err != nil {
			os.Remove(marker)
			return err
		}
	}
	mark(ctx, "deliver_prepare")
	raw, err := sendWhenSettled(ctx, query, terminal, text)
	mark(ctx, "send")
	if err != nil {
		if r.HerdrRefusalKind(err) != "" {
			// Herdr typed nothing, so a later retry may send it again.
			os.Remove(marker)
		}
		return err
	}
	if err = confirmReceipt(ctx, query, terminal, raw, true); err != nil {
		return err
	}
	mark(ctx, "confirm")
	return os.WriteFile(marker, []byte("done"), 0600)
}

// deliveryMarker journals one run's input delivery: "pending" while it is
// on its way, "done" once it arrived. A run's input is delivered once.
func deliveryMarker(store board.Store, session string) string {
	return filepath.Join(store.Home, ".fen/board/deliveries", session+".json")
}

// beginDelivery marks a run's input as on its way; it fails when the run
// already has a delivery (pending or done).
func beginDelivery(store board.Store, session string) error {
	marker := deliveryMarker(store, session)
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = file.WriteString("pending"); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	return err
}

// finishDelivery marks a run's input as delivered.
func finishDelivery(store board.Store, session string) error {
	return os.WriteFile(deliveryMarker(store, session), []byte("done"), 0600)
}

// sendWhenSettled pastes the request once the agent has finished starting.
// herdr-core refuses input with "unavailable" ("still starting: its output has
// not settled", nothing typed) while a fresh TUI keeps repainting. Codex 0.172
// animates its empty input box for 10-20 seconds after launch (FEN-153), so a
// single attempt fails every new Codex thread.
func sendWhenSettled(ctx context.Context, query func(context.Context, string, any) (json.RawMessage, error), terminal, text string) (json.RawMessage, error) {
	deadline := time.Now().Add(settleWindow)
	for attempt := 1; ; attempt++ {
		raw, err := query(ctx, "terminal.send", map[string]any{"terminal": terminal, "text": text, "force": false})
		if err == nil || r.HerdrRefusalKind(err) != "unavailable" || time.Now().After(deadline) {
			note(ctx, "send_attempts", fmt.Sprint(attempt))
			return raw, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(settlePoll):
		}
	}
}

// Confirmation timing; tests shorten it.
var (
	settleWindow = 45 * time.Second
	settlePoll   = 200 * time.Millisecond
	// confirmWindow is how long a typed prompt may stay unconfirmed. A paste
	// placeholder was seen in an input box for over 30 seconds, so it is
	// longer than that; it stays under StartTimeout together with settleWindow.
	confirmWindow = 60 * time.Second
	confirmPoll   = 150 * time.Millisecond
	// maxResubmits bounds the Enters pressed for an agent that reports idle
	// while its screen cannot say whether a draft is waiting.
	maxResubmits = 3
	// maxPlaceholderResubmits bounds Enters for a visible paste placeholder
	// fen owns. Unowned drafts are never auto-submitted (the person may be
	// typing); fen session status surfaces them instead.
	maxPlaceholderResubmits = 10
	// resubmitAfter is the initial wait before pressing Enter again for a
	// visible placeholder (and for a queued follow-up); subsequent placeholder
	// retries double up to resubmitMaxWait (0.5, 1, 2, 4, 8, 8, ... s).
	resubmitAfter   = 500 * time.Millisecond
	resubmitMaxWait = 8 * time.Second
	// confirmQuiet is how long a statusless agent's screen must remain stable
	// and free of a waiting prompt or start screen to confirm without a busy hint.
	confirmQuiet = 2 * time.Second
)

func placeholderBackoff(attempt int) time.Duration {
	wait := resubmitAfter
	for i := 0; i < attempt && wait < resubmitMaxWait; i++ {
		wait *= 2
	}
	if wait > resubmitMaxWait {
		return resubmitMaxWait
	}
	return wait
}

// screenState is what the terminal's current screen says about a typed prompt.
type screenState struct {
	readable bool // the screen could be read at all
	text     string
	failure  string
	// placeholder: a pasted draft is still in the input box.
	placeholder bool
	// queued: the prompt waits in Cursor's follow-ups box. enter is true when
	// Enter sends it into the turn, false when it would interrupt the agent
	// or the footer does not say.
	queued, enter bool
	// fresh: nothing was submitted yet (an empty chat or sign-in screen).
	fresh bool
	// busy: Cursor is generating and its input box is empty.
	busy bool
}

// pending reports whether the screen shows a prompt that is typed but not
// taken by the agent.
func (s screenState) pending() bool { return s.placeholder || s.queued }

// readScreen reads the terminal's current screen. It is the query behind
// `fen session output` (terminal.read, the screen only), so it is cheap. A
// failed or unsupported read says "unknown", never "nothing pending".
func readScreen(ctx context.Context, query func(context.Context, string, any) (json.RawMessage, error), terminal string) screenState {
	raw, err := query(ctx, "terminal.read", map[string]any{"terminal": terminal, "lines": 0})
	if err != nil {
		return screenState{}
	}
	var screen struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &screen) != nil {
		return screenState{}
	}
	detected := agentinput.Detect(screen.Text)
	failure := kimiStartFailure(screen.Text)
	if failure == "" {
		failure = setup.ZCodeQuotaMessage(screen.Text)
	}
	return screenState{
		readable:    true,
		text:        screen.Text,
		failure:     failure,
		placeholder: detected.Placeholder,
		queued:      detected.Queued,
		enter:       detected.Enter,
		fresh:       detected.Fresh,
		busy:        detected.Busy,
	}
}

// confirmReceipt checks what terminal.send answered for a typed prompt. A
// started turn is confirmed; a typed prompt in a turn that has not moved is
// confirmed by confirmSubmitted. A receipt without a turn has nothing to check.
// owned is true when fen typed the current input (delivery marker pending).
func confirmReceipt(ctx context.Context, query func(context.Context, string, any) (json.RawMessage, error), terminal string, raw json.RawMessage, owned bool) error {
	var receipt struct {
		Started *bool   `json:"started"`
		Turn    *uint64 `json:"turn"`
	}
	if json.Unmarshal(raw, &receipt) != nil {
		return fmt.Errorf("input was not confirmed as started")
	}
	if receipt.Started != nil && *receipt.Started {
		return nil
	}
	if receipt.Turn == nil {
		if receipt.Started != nil {
			return fmt.Errorf("input was not confirmed as started")
		}
		return nil
	}
	return confirmSubmitted(ctx, query, terminal, *receipt.Turn, owned)
}

// confirmSubmitted proves a pasted request became an agent turn, or returns an
// error: it never reports success for a prompt it could not confirm. An agent
// can swallow the Enter that follows a paste (Claude Code does while it is
// still starting or ingesting a long paste), leaving the prompt unsent in its
// input box. herdr-core then reports started=false, or null while a fresh agent
// has not reported any status yet. Neither is a started turn.
//
// The prompt is confirmed when the turn moves on, or when the agent reports
// working and nothing typed is waiting on its screen (a working spinner can
// show while the placeholder is still in the input box, so the status alone
// proves nothing). An agent that reports no status (Cursor CLI) is confirmed
// by a screen that stays free of a waiting prompt and is not an empty start
// screen; if its screen cannot be read, nothing confirms it.
//
// Enter is pressed again only when owned is true (fen injected the current
// input) and a waiting prompt is still visible, bounded by
// maxPlaceholderResubmits. An unowned placeholder is left alone so Enter
// cannot submit text the person is typing; fen session status surfaces it.
// A prompt waiting in Cursor's follow-ups box gets one Enter when its footer
// says Enter sends it into the turn (never one that interrupts the agent, and
// not a second, which would interrupt a delivery already under way); one still
// queued while Cursor works when the window ends gives errAgentBusy. Enter is
// never pressed for an agent that shows no draft and is not idle (a dialog
// would take it as an answer).
func confirmSubmitted(ctx context.Context, query func(context.Context, string, any) (json.RawMessage, error), terminal string, turn uint64, owned bool) error {
	deadline := time.Now().Add(confirmWindow)
	presses, idlePresses, queuePresses, reported := 0, 0, 0, false
	// seen is when a waiting prompt was first seen since the last Enter. gone
	// is when the screen was first seen stable and free of one, since the last Enter.
	var seen, gone time.Time
	var stableText string
	defer func() { note(ctx, "confirm_presses", fmt.Sprint(presses+idlePresses+queuePresses)) }()
	press := func(n, limit int) error {
		log.Printf("thread execution: terminal=%s enter retry %d/%d", terminal, n, limit)
		_, err := query(ctx, "terminal.keys", map[string]any{"terminal": terminal, "keys": []string{"enter"}})
		seen, gone, stableText = time.Now(), time.Time{}, ""
		return err
	}
	for {
		raw, err := query(ctx, "terminal.get", map[string]any{"terminal": terminal})
		if err != nil {
			return err
		}
		var t struct {
			State  string  `json:"state"`
			Turn   *uint64 `json:"turn"`
			Status *struct {
				State string `json:"state"`
				App   string `json:"app"`
			} `json:"status"`
		}
		if json.Unmarshal(raw, &t) != nil || t.Turn == nil {
			return fmt.Errorf("invalid terminal state")
		}
		if t.State != "live" {
			return fmt.Errorf("the session ended before the request started")
		}
		if *t.Turn > turn {
			return nil
		}
		word := ""
		if t.Status != nil {
			reported, word = true, t.Status.State
		}
		screen := readScreen(ctx, query, terminal)
		if strings.HasPrefix(screen.failure, "ZCode's account") {
			return errors.New(screen.failure)
		}
		if t.Status != nil && t.Status.App == "kimi-code" && word == "idle" && *t.Turn == 0 && screen.failure != "" {
			return errors.New(screen.failure)
		}
		now := time.Now()
		switch {
		case screen.pending():
			gone, stableText = time.Time{}, ""
			if seen.IsZero() {
				seen = now
			}
		case screen.readable:
			seen = time.Time{}
			if screen.fresh {
				gone, stableText = time.Time{}, ""
			} else if gone.IsZero() || screen.text != stableText {
				gone, stableText = now, screen.text
			}
		default:
			gone, stableText = time.Time{}, ""
		}
		// The agent says it works and nothing typed is waiting.
		if word == "working" && !screen.pending() {
			return nil
		}
		// No status, ever: confirm on positive evidence (busy hint), or else
		// no waiting prompt, not a start screen, and a stable screen for confirmQuiet.
		if !reported && screen.readable && !screen.pending() {
			if screen.busy {
				return nil
			}
			if !screen.fresh && !gone.IsZero() && now.Sub(gone) >= confirmQuiet {
				return nil
			}
		}
		if now.After(deadline) {
			switch {
			case screen.placeholder:
				return fmt.Errorf("the pasted prompt was still in the agent's input box after %s", confirmWindow)
			case screen.queued && screen.busy:
				return errAgentBusy
			case screen.queued:
				return fmt.Errorf("the prompt was still queued in the agent's follow-ups after %s, not taken into its turn", confirmWindow)
			case screen.fresh && !reported:
				return fmt.Errorf("the agent was still on its empty start screen after %s, the prompt never reached it", confirmWindow)
			}
			return fmt.Errorf("input was not confirmed as started")
		}
		switch {
		case screen.placeholder:
			if owned && presses < maxPlaceholderResubmits && now.Sub(seen) >= placeholderBackoff(presses) {
				presses++
				if err = press(presses, maxPlaceholderResubmits); err != nil {
					return err
				}
			}
		case screen.queued:
			if owned && screen.enter && queuePresses == 0 && now.Sub(seen) >= resubmitAfter {
				queuePresses++
				if err = press(queuePresses, 1); err != nil {
					return err
				}
			}
		case owned && (word == "idle" || word == "done") && idlePresses < maxResubmits:
			idlePresses++
			if err = press(idlePresses, maxResubmits); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(confirmPoll):
		}
	}
}

// This is the Unix path quoting used by the existing terminal paste_paths.
func quotePastedPath(path string) string {
	if strings.IndexFunc(path, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-+=:@%~,", r))
	}) < 0 {
		return path
	}
	return "'" + strings.ReplaceAll(path, "'", "'\\''") + "'"
}

// requestDeliveryText builds the terminal.send payload: image paths keep the
// historical paste prefix, while non-image files get a short reference line
// naming the staged paths so the agent reads them from disk.
func requestDeliveryText(attachments []board.Attachment, paths []string, prompt string) string {
	var filePaths []string
	for i, a := range attachments {
		if i < len(paths) && !a.IsImage() {
			filePaths = append(filePaths, paths[i])
		}
	}
	if len(filePaths) == 0 {
		return strings.Join(paths, " ") + " \n\n" + prompt
	}
	var imagePaths []string
	for i, a := range attachments {
		if i < len(paths) && a.IsImage() {
			imagePaths = append(imagePaths, paths[i])
		}
	}
	var b strings.Builder
	if len(imagePaths) > 0 {
		b.WriteString(strings.Join(imagePaths, " "))
		b.WriteString(" \n\n")
	}
	b.WriteString("Attached file(s) staged for you (read the full content from disk, it is not in this message): ")
	b.WriteString(strings.Join(filePaths, " "))
	b.WriteString("\n\n")
	b.WriteString(prompt)
	return b.String()
}

// uploadImages puts each attachment into the terminal's directory and returns
// the quoted paths to paste in front of the text.
func uploadImages(ctx context.Context, store board.Store, query func(context.Context, string, any) (json.RawMessage, error), terminal string, images []board.Attachment) ([]string, error) {
	paths := []string{}
	for _, image := range images {
		if !store.HasAttachment(image) {
			return nil, fmt.Errorf("image has not synchronized")
		}
		data, err := os.ReadFile(store.AttachmentPath(image))
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != image.ID {
			return nil, fmt.Errorf("image integrity check failed")
		}
		raw, err := query(ctx, "terminal.put", map[string]any{"terminal": terminal, "name": image.ID[:12] + "-" + image.Name, "data": data})
		if err != nil {
			return nil, err
		}
		var put struct {
			Path  string `json:"path"`
			Bytes int64  `json:"bytes"`
		}
		if json.Unmarshal(raw, &put) != nil || put.Bytes != image.Size || !filepath.IsAbs(put.Path) || strings.ContainsAny(put.Path, "\x00\x1b\r\n") {
			return nil, fmt.Errorf("image upload was not confirmed")
		}
		paths = append(paths, quotePastedPath(put.Path))
	}
	return paths, nil
}

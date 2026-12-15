package threadrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"fennec/internal/board"
	r "fennec/internal/runtime"
)

// steer types what the person replied in a thread while its agent is still
// working straight into the agent's live session (FEN-169). Claude Code and
// Codex take input typed during a turn and act on it next; before, the reply
// waited until the agent ended its whole turn with `thread reply`, which could
// be most of an hour, and looked like it was never sent.
//
// The messages become input of the current run, so its one reply answers
// them. A journal per message set keeps a lost receipt from typing twice.
func (s Runner) steer(ctx context.Context, p board.Project, request board.Request, terminal string) error {
	querier, ok := s.Executor.(Querier)
	if !ok || terminal == "" {
		return nil
	}
	messages := request.PendingFollowUps()
	if len(messages) == 0 || !s.Store.AttachmentsReady(request) {
		return nil
	}
	if err := verifyDelivery(ctx, s.Store, querier.Query, p.ID, request, terminal); err != nil {
		return err
	}
	uids := make([]string, 0, len(messages))
	for _, m := range messages {
		uids = append(uids, m.UID)
	}
	root := filepath.Join(s.Store.Home, ".fen/board/deliveries")
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	marker := filepath.Join(root, request.Session+"-steer-"+uids[len(uids)-1]+".json")
	file, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		data, readErr := os.ReadFile(marker)
		if readErr != nil {
			return readErr
		}
		if string(data) != "busy" && string(data) != "done" {
			return s.failUnconfirmedInput(p.ID, request, fmt.Errorf("steer outcome needs confirmation"))
		}
		if string(data) == "busy" {
			submitted, err := submitWhenIdle(ctx, querier.Query, terminal)
			if err != nil || !submitted {
				return err
			}
			os.WriteFile(marker, []byte("done"), 0600)
		}
		// Typed before; only recording it failed or was interrupted.
		_, err = s.Store.Steer(p.ID, request.Number, request.Session, uids)
		return err
	}
	if err != nil {
		return err
	}
	_, err = file.WriteString("pending")
	if err == nil {
		err = file.Sync()
	}
	file.Close()
	if err != nil {
		os.Remove(marker)
		return err
	}
	attempt, cancel := context.WithTimeout(ctx, r.HerdrSendTimeout+30*time.Second)
	defer cancel()
	images := board.RequestAttachments(board.Request{Messages: messages})
	paths, err := uploadImages(attempt, s.Store, querier.Query, terminal, images)
	if err != nil {
		os.Remove(marker)
		return err
	}
	text := board.SteerPrompt(p, request, messages, s.Command)
	if len(paths) > 0 {
		text = requestDeliveryText(images, paths, text)
	}
	if err := verifyDelivery(attempt, s.Store, querier.Query, p.ID, request, terminal); err != nil {
		os.Remove(marker)
		return err
	}
	raw, err := querier.Query(attempt, "terminal.send", map[string]any{"terminal": terminal, "text": text, "force": false})
	if err != nil {
		if r.HerdrRefusalKind(err) != "" {
			// Nothing was typed (the agent is showing a dialog, say); try
			// again on a later pass.
			os.Remove(marker)
			return nil
		}
		return s.failUnconfirmedInput(p.ID, request, err)
	}
	// Typed is not delivered: the agent may have swallowed the Enter and left
	// the draft in its input box, with its status still working. Confirm it
	// like a run's first prompt. The marker stays, so a later pass cannot
	// type the text again over the draft.
	confirm, stop := context.WithTimeout(ctx, confirmWindow+30*time.Second)
	defer stop()
	if err = confirmReceipt(confirm, querier.Query, terminal, raw, true); err != nil {
		if errors.Is(err, errAgentBusy) {
			// A later pass finishes it once the agent is idle.
			return os.WriteFile(marker, []byte("busy"), 0600)
		}
		err = fmt.Errorf("%w: %v", ErrInputUnconfirmed, err)
		if _, failed := s.Store.FailInputWith(p.ID, request.Number, request.Session, unsubmittedReason(err)); failed != nil && !errors.Is(failed, board.ErrConflict) {
			return errors.Join(err, failed)
		}
		return err
	}
	os.WriteFile(marker, []byte("done"), 0600)
	_, err = s.Store.Steer(p.ID, request.Number, request.Session, uids)
	return err
}

func (s Runner) failUnconfirmedInput(project string, request board.Request, cause error) error {
	err := fmt.Errorf("%w: %w", ErrInputUnconfirmed, cause)
	_, failed := s.Store.FailInputWith(project, request.Number, request.Session, unsubmittedReason(err))
	if failed != nil && !errors.Is(failed, board.ErrConflict) {
		return errors.Join(err, failed)
	}
	return err
}

// submitWhenIdle finishes a steer Cursor held in its follow-ups while it
// worked. Nothing is pressed while it still works (Enter would steer or
// interrupt it) or its screen cannot be read; once it is idle, a prompt that
// is still waiting gets one Enter.
func submitWhenIdle(ctx context.Context, query func(context.Context, string, any) (json.RawMessage, error), terminal string) (bool, error) {
	screen := readScreen(ctx, query, terminal)
	if !screen.readable || screen.busy {
		return false, nil
	}
	if screen.placeholder || screen.queued && screen.enter {
		if _, err := query(ctx, "terminal.keys", map[string]any{"terminal": terminal, "keys": []string{"enter"}}); err != nil {
			return false, err
		}
	}
	return true, nil
}

package owner

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"fennec/internal/board"
)

var wakeRefPattern = regexp.MustCompile(`\b([A-Z]{2,10})-(\d+)\b`)

type wakeTracker struct {
	at           time.Time
	causes       []string
	messageIDs   []int
	personMsgIDs []int
	threads      []board.WakeThreadRef
	seenThreads  map[string]bool
	summaries    []string
	seenSummary  map[string]bool
	kind         string
	posted       bool
}

func newWakeTracker(at time.Time) *wakeTracker {
	return &wakeTracker{
		at:          at.UTC(),
		seenThreads: map[string]bool{},
		seenSummary: map[string]bool{},
	}
}

func (w *wakeTracker) addMessages(messages []board.MainMessage) {
	if w == nil {
		return
	}
	for _, m := range messages {
		c := board.WakeCauseForMessage(m)
		if c != "" && !slices.Contains(w.causes, c) {
			w.causes = append(w.causes, c)
		}
		if m.ID > 0 && !slices.Contains(w.messageIDs, m.ID) {
			w.messageIDs = append(w.messageIDs, m.ID)
		}
		if !m.Agent && !m.System && m.Event == nil && m.Wake == nil && m.ID > 0 {
			if !slices.Contains(w.personMsgIDs, m.ID) {
				w.personMsgIDs = append(w.personMsgIDs, m.ID)
			}
		}
		if m.Event != nil && m.Event.Ref != "" {
			w.addThread(board.WakeThreadRef{Ref: m.Event.Ref, Number: m.Event.Number, Title: m.Event.Title})
		}
		if m.Wake != nil && m.Wake.Ref != "" {
			w.addThread(board.WakeThreadRef{Ref: m.Wake.Ref, Number: m.Wake.Number})
		}
	}
	sort.Strings(w.causes)
}

func (w *wakeTracker) addThread(ref board.WakeThreadRef) {
	if w == nil || ref.Ref == "" {
		return
	}
	if w.seenThreads[ref.Ref] {
		if ref.Title != "" {
			for i := range w.threads {
				if w.threads[i].Ref == ref.Ref && w.threads[i].Title == "" {
					w.threads[i].Title = ref.Title
				}
			}
		}
		return
	}
	w.seenThreads[ref.Ref] = true
	w.threads = append(w.threads, ref)
}

func (w *wakeTracker) addSummary(s string) {
	if w == nil || s == "" || w.seenSummary[s] {
		return
	}
	w.seenSummary[s] = true
	w.summaries = append(w.summaries, s)
}

func (w *wakeTracker) setKind(k string) {
	if w == nil || k == "" {
		return
	}
	// Highlight kinds ("answered", "decision") take precedence over routine group kinds.
	if k == board.WakeKindAnswered || k == board.WakeKindDecision {
		if w.kind != board.WakeKindAnswered && w.kind != board.WakeKindDecision {
			w.kind = k
		}
		return
	}
	if w.kind == "" {
		w.kind = k
	}
}

func (w *wakeTracker) noteTool(name string, raw []byte, out string, err error) {
	if w == nil || err != nil {
		return
	}
	switch name {
	case "post":
		w.posted = true
		if len(w.personMsgIDs) > 0 {
			w.addSummary("Answered your message")
			w.setKind(board.WakeKindAnswered)
		} else {
			w.addSummary("Posted in channel")
		}
	case "form":
		w.addSummary("Asked a question")
		w.setKind(board.WakeKindDecision)
	case "thread":
		var in struct {
			Action string `json:"action"`
			Status string `json:"status"`
			Ref    string `json:"ref"`
			Title  string `json:"title"`
		}
		_ = json.Unmarshal(raw, &in)
		ref := extractThreadRef(in.Ref, out)
		if ref.Ref != "" {
			ref.Title = in.Title
			w.addThread(ref)
		}
		switch in.Action {
		case "create":
			if ref.Ref != "" {
				w.addSummary("Filed " + ref.Ref)
			} else {
				w.addSummary("Filed a thread")
			}
			w.setKind(board.WakeKindFiled)
		case "status":
			switch in.Status {
			case "done":
				if ref.Ref != "" {
					w.addSummary("Self-accepted " + ref.Ref)
				} else {
					w.addSummary("Self-accepted thread")
				}
				w.setKind(board.WakeKindAccepted)
			case "stop":
				if ref.Ref != "" {
					w.addSummary("Stopped " + ref.Ref)
				}
			case "reopen":
				if ref.Ref != "" {
					w.addSummary("Reopened " + ref.Ref)
				}
			case "retry":
				if ref.Ref != "" {
					w.addSummary("Retried " + ref.Ref)
				}
			}
		case "follow_up":
			if ref.Ref != "" {
				w.addSummary("Followed up on " + ref.Ref)
				w.setKind(board.WakeKindUpdate)
			}
		}
	case "knowledge":
		var in struct {
			Action string `json:"action"`
			Name   string `json:"name"`
		}
		_ = json.Unmarshal(raw, &in)
		if in.Action == "write" || in.Action == "edit" || in.Action == "delete" {
			switch strings.ToUpper(in.Name) {
			case "TASTE.MD", "TASTE":
				w.addSummary("Updated Taste")
			default:
				w.addSummary("Updated project notes")
			}
			w.setKind(board.WakeKindUpdate)
		}
	case "discord_reply":
		w.addSummary("Replied on Discord")
	case "outbound":
		w.addSummary("Sent external reply")
	}
}

func extractThreadRef(explicit, out string) board.WakeThreadRef {
	for _, src := range []string{explicit, out} {
		if m := wakeRefPattern.FindStringSubmatch(src); len(m) == 3 {
			n, _ := strconv.Atoi(m[2])
			return board.WakeThreadRef{Ref: m[0], Number: n}
		}
	}
	return board.WakeThreadRef{}
}

func (w *wakeTracker) build(finished time.Time, tokens int, outcome string) board.WakeRecord {
	causes := append([]string(nil), w.causes...)
	if len(causes) == 0 {
		causes = []string{board.WakeCauseScheduled}
	}
	summary := strings.Join(w.summaries, " · ")
	kind := w.kind
	noop := false
	if summary == "" {
		switch {
		case len(w.personMsgIDs) > 0:
			summary = "Handled your message"
		case len(w.threads) > 0:
			summary = "Reviewed " + w.threads[0].Ref
			kind = board.WakeKindUpdate
		case slices.Contains(causes, board.WakeCauseExternal):
			summary = "Checked external messages"
			noop = true
		case slices.Contains(causes, board.WakeCauseMonitor):
			summary = "Checked monitor event"
			noop = true
		case slices.Contains(causes, board.WakeCauseWorkSession):
			summary = "Reviewed Roadmap"
			noop = true
		case slices.Contains(causes, board.WakeCauseThread):
			summary = "Checked thread event"
			noop = true
		default:
			summary = "Checked project"
			noop = true
		}
	}
	return board.WakeRecord{
		ID:       fmt.Sprintf("w-%d", w.at.UnixNano()),
		At:       w.at,
		Finished: finished.UTC(),
		Causes:   causes,
		Summary:  summary,
		Kind:     kind,
		Noop:     noop,
		Threads:  w.threads,
		Messages: w.messageIDs,
		Tokens:   tokens,
		Outcome:  outcome,
	}
}

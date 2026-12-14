package fenbase

import (
	"encoding/json"
	"fennec/internal/agentservice"
	"fennec/internal/board"
	"fennec/internal/transcript"
	"fmt"
	"time"
)

func (host *Host) recordTrajectory(line string, message map[string]any) error {
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.protocol == "codex" && message["method"] == "turn/started" && host.trajectoryTurn == "" {
		params, _ := message["params"].(map[string]any)
		thread, _ := params["threadId"].(string)
		turn, _ := params["turn"].(map[string]any)
		id, _ := turn["id"].(string)
		if thread == host.remote && id != "" {
			host.trajectoryTurn, host.turn = id, id
			host.nativeTurn = true
			host.itemIDs = map[string]int64{}
			host.lastActive = time.Now().UTC()
			if _, err := host.server.Store.AppendEvent(host.session, "turn.started", agentservice.TurnItem{Turn: id, State: "in_progress"}); err != nil {
				return err
			}
		}
	}
	if host.trajectoryTurn == "" {
		return nil
	}
	if host.itemIDs == nil {
		host.itemIDs = map[string]int64{}
	}
	params, _ := message["params"].(map[string]any)
	if thread, _ := params["threadId"].(string); thread != "" && thread != host.remote {
		return nil
	}
	if session, _ := params["sessionId"].(string); session != "" && session != host.remote {
		return nil
	}
	if host.protocol == "codex" && message["method"] == "turn/completed" {
		turn, _ := params["turn"].(map[string]any)
		if id, _ := turn["id"].(string); id == "" || id != host.turn {
			return nil
		}
	}
	updates := transcript.Live(host.protocol, []byte(line))
	if host.protocol == "acp" && message["id"] == host.promptID {
		reason := ""
		if message["error"] != nil {
			reason = "error"
		}
		if result, ok := message["result"].(map[string]any); ok && result["stopReason"] == "cancelled" {
			reason = "interrupted"
		}
		updates = append(updates, transcript.LiveItem{Complete: true, Item: &transcript.Item{Kind: "end", Reason: reason}})
	}
	if (host.protocol == "codex" || host.protocol == "zcode" || host.protocol == "pi") && message["id"] == host.promptID && (message["error"] != nil || message["success"] == false) {
		updates = append(updates, transcript.LiveItem{Complete: true, Item: &transcript.Item{Kind: "end", Reason: "error"}})
	}
	for _, update := range updates {
		if host.trajectoryTurn == "" {
			break
		}
		if update.Item != nil && update.Item.Kind == "user" && !host.nativeTurn {
			continue
		}
		host.itemSequence++
		id := update.ID
		if update.Delta && (id == "agent_message_chunk" || id == "agent_thought_chunk" || id == "text_delta" || id == "reasoning_delta") {
			if host.streamKind != id {
				host.streamKind = id
				host.streamItem = fmt.Sprintf("chunk-%d", host.itemSequence)
			}
			id = host.streamItem
		} else {
			host.streamKind = ""
		}
		if id == "" {
			id = fmt.Sprintf("item-%d", host.itemSequence)
		}
		kind := "item.updated"
		if update.Complete {
			kind = "turn.completed"
		}
		value := agentservice.TurnItem{Turn: host.trajectoryTurn, ItemID: id, State: update.State, Delta: update.Delta, Item: update.Item}
		if value.Item != nil {
			value.Item.ID = host.itemIDs[id]
		}
		if _, err := host.server.Store.AppendEvent(host.session, kind, value); err != nil {
			return err
		}
		if value.Item != nil {
			host.itemIDs[id] = value.Item.ID
		}
		if update.Complete {
			completedTurn := host.trajectoryTurn
			host.trajectoryTurn = ""
			host.turn = ""
			host.lastActive = time.Now().UTC()
			go host.enforceWorkspaceLimits()
			if err := host.expireApprovalsLocked(); err != nil {
				return err
			}
			host.server.notifyCanonicalAsync(host.session.Owner, host.session.Workspace, "turn:"+host.session.ID+":"+completedTurn, board.Notification{
				Title: "Turn completed",
				Body:  "Session turn finished",
			})
		}
	}
	return nil
}

func (host *Host) beginTurnLocked(text, id string) error {
	host.nativeTurn = false
	host.trajectoryTurn, host.promptID = id, id
	host.turn = ""
	host.lastActive = time.Now().UTC()
	host.itemIDs = map[string]int64{}
	host.streamKind, host.streamItem = "", ""
	item := transcript.Item{Kind: "user", Text: text}
	_, err := host.server.Store.AppendEvent(host.session, "turn.started", agentservice.TurnItem{Turn: id, State: "in_progress", Item: &item})
	if err != nil {
		host.trajectoryTurn = ""
	}
	return err
}

func (host *Host) finishRuntime() {
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.trajectoryTurn != "" {
		host.server.Store.AppendEvent(host.session, "turn.completed", agentservice.TurnItem{Turn: host.trajectoryTurn, State: "uncertain", Item: &transcript.Item{Kind: "end", Reason: "runtime_lost"}})
		host.trajectoryTurn = ""
	}
	host.expireApprovalsLocked()
}

func nativeResponse(id any, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}

func sanitizedParams(host *Host, params any) json.RawMessage {
	return json.RawMessage(host.redact(string(payload(params))))
}

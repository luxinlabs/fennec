package fenbase

import (
	"encoding/json"
	"errors"
	"fennec/internal/board"
	"github.com/google/uuid"
	"time"
)

var operationsBoardMethods = []string{"board.knowledge.list", "board.knowledge.read", "board.knowledge.edit", "board.knowledge.changes", "board.monitor.list", "board.monitor.propose", "board.monitor.decide", "board.monitor.stop", "board.monitor.ledger", "board.monitor.status"}

func (server *Server) boardOperations(connection *peer, workspace Workspace, store board.Store, project string, message Message) (any, error) {
	var input struct {
		ID       string              `json:"id"`
		Action   string              `json:"action"`
		Body     string              `json:"body"`
		Decision string              `json:"decision"`
		Reason   string              `json:"reason"`
		Message  int                 `json:"message"`
		Offset   int                 `json:"offset"`
		Limit    int                 `json:"limit"`
		Edit     board.KnowledgeEdit `json:"edit"`
		Watcher  board.Watcher       `json:"watcher"`
	}
	if len(message.Data) != 0 {
		if err := json.Unmarshal(message.Data, &input); err != nil {
			return nil, err
		}
	}
	switch message.Type {
	case "board.knowledge.list":
		items, err := store.Knowledge(project)
		if err != nil {
			return nil, err
		}
		start := min(max(input.Offset, 0), len(items))
		limit := input.Limit
		if limit <= 0 || limit > 100 {
			limit = 100
		}
		end := min(start+limit, len(items))
		for index := start; index < end; index++ {
			items[index].Body = ""
			items[index].Changes = nil
		}
		return map[string]any{"items": items[start:end], "next": end, "total": len(items)}, nil
	case "board.knowledge.read":
		concept, text, err := store.KnowledgeDoc(project, input.ID)
		return map[string]any{"concept": concept, "text": text}, err
	case "board.knowledge.changes":
		return store.KnowledgeChanges(project, input.ID)
	case "board.knowledge.edit":
		input.Edit.By = connection.user.Name
		concept, change, err := store.EditKnowledge(project, input.Edit)
		return map[string]any{"concept": concept, "change": change}, err
	case "board.monitor.list":
		return store.Watchers(project)
	case "board.monitor.ledger":
		return store.WatcherBook(project)
	case "board.monitor.status":
		return store.Ingestions(project)
	case "board.monitor.propose":
		if connection.user.ID != workspace.Owner {
			return nil, errors.New("workspace owner required")
		}
		if input.Watcher.Watch.Dir != "" && input.Watcher.Watch.Dir != "." {
			return nil, errors.New("monitor commands run at the workspace root")
		}
		if err := server.enableMonitors(connection, workspace); err != nil {
			return nil, err
		}
		return store.ProposeWatcher(project, input.Action, input.Watcher, input.Body, 0)
	case "board.monitor.decide":
		if connection.user.ID != workspace.Owner {
			return nil, errors.New("workspace owner required")
		}
		return store.DecideWatcher(project, input.Message, input.Decision, connection.user.Name, input.Reason)
	case "board.monitor.stop":
		if connection.user.ID != workspace.Owner {
			return nil, errors.New("workspace owner required")
		}
		return nil, store.StopWatcher(project, input.ID, connection.user.Name)
	}
	return nil, errors.New("unknown board operation")
}

func (server *Server) enableMonitors(connection *peer, workspace Workspace) error {
	return server.Store.Update(func(state *State) error {
		config := state.Boards[workspace.ID]
		if config.MonitorSession == "" {
			config.MonitorSession = uuid.NewString()
			state.Sessions[config.MonitorSession] = Session{ID: config.MonitorSession, Workspace: workspace.ID, Owner: workspace.Owner, State: "monitor", Created: time.Now().UTC()}
		}
		config.MonitorEpoch = connection.epoch
		state.Boards[workspace.ID] = config
		return nil
	})
}

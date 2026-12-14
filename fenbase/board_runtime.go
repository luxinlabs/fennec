package fenbase

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agents/owner"
	"fennec/internal/agentservice"
	"fennec/internal/board"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
)

type boardOwnerRuntime struct {
	config BoardService
	cancel context.CancelFunc
	done   chan struct{}
}

type ownerBoard struct {
	board.Store
	authorize func() error
	previews  func([]board.PreviewReference) error
}

func (store ownerBoard) EditKnowledge(project string, edit board.KnowledgeEdit) (board.Concept, board.KnowledgeChange, error) {
	if err := store.authorize(); err != nil {
		return board.Concept{}, board.KnowledgeChange{}, err
	}
	return store.Store.EditKnowledge(project, edit)
}

func (store ownerBoard) ProposeWatcher(project, action string, watcher board.Watcher, body string, seen int) (board.MainMessage, error) {
	if err := store.authorize(); err != nil {
		return board.MainMessage{}, err
	}
	if watcher.Watch.Dir != "" && watcher.Watch.Dir != "." {
		return board.MainMessage{}, errors.New("monitor directory must be workspace root")
	}
	return store.Store.ProposeWatcher(project, action, watcher, body, seen)
}

func (store ownerBoard) PostMainReply(project string, reply board.MainReply) (board.MainMessage, error) {
	if err := store.authorize(); err != nil {
		return board.MainMessage{}, err
	}
	if len(reply.Previews) != 0 {
		if store.previews == nil {
			return board.MainMessage{}, errors.New("preview service unavailable")
		}
		if err := store.previews(reply.Previews); err != nil {
			return board.MainMessage{}, err
		}
	}
	return store.Store.PostMainReply(project, reply)
}

func (store ownerBoard) PostDecision(project string, number int, body string, decision board.Decision, seen int) (board.MainMessage, error) {
	if err := store.authorize(); err != nil {
		return board.MainMessage{}, err
	}
	if decision.Entry != nil {
		return board.MainMessage{}, errors.New("external actions are not enabled")
	}
	if len(decision.Previews) != 0 {
		if store.previews == nil {
			return board.MainMessage{}, errors.New("preview service unavailable")
		}
		if err := store.previews(decision.Previews); err != nil {
			return board.MainMessage{}, err
		}
	}
	return store.Store.PostDecision(project, number, body, decision, seen)
}

func (store ownerBoard) PostForm(project, question string, form board.MessageForm) (board.MainMessage, error) {
	if err := store.authorize(); err != nil {
		return board.MainMessage{}, err
	}
	if err := boardFormAllowed(form); err != nil {
		return board.MainMessage{}, err
	}
	if len(form.Previews) != 0 {
		if store.previews == nil {
			return board.MainMessage{}, errors.New("preview service unavailable")
		}
		if err := store.previews(form.Previews); err != nil {
			return board.MainMessage{}, err
		}
	}
	return store.Store.PostForm(project, question, form)
}

func (server *Server) ownerAuthorization(workspace Workspace, config BoardService) error {
	state := server.Store.Snapshot()
	current, ok := state.Users[workspace.Owner]
	if !ok || current.Epoch != config.OwnerEpoch || state.Boards[workspace.ID] != config || state.Workspaces[workspace.ID].Owner != current.ID || !canAccess(current, state.Workspaces[workspace.ID]) {
		return errors.New("owner authorization changed")
	}
	service, err := server.service(current.ID, workspace.ID)
	if err != nil {
		return err
	}
	profile, err := service.Profile(config.OwnerAgent)
	if err != nil {
		return err
	}
	if profile.Mode != "magpie" || profile.Revision != config.OwnerRevision || !slices.Contains(server.Config.Gateways, profile.Gateway) {
		return errors.New("owner account changed; configure owner again")
	}
	return nil
}

func (server *Server) startBoardOwner(ctx context.Context, workspace Workspace, config BoardService) (*boardOwnerRuntime, error) {
	if err := server.ownerAuthorization(workspace, config); err != nil {
		return nil, err
	}
	user := server.Store.Snapshot().Users[workspace.Owner]
	store, err := server.scopedBoard(user, workspace)
	if err != nil {
		return nil, err
	}
	service, err := server.service(user.ID, workspace.ID)
	if err != nil {
		return nil, err
	}
	profile, err := service.Profile(config.OwnerAgent)
	if err != nil {
		return nil, err
	}
	authorize := func() error { return server.ownerAuthorization(workspace, config) }
	magpie, err := owner.NewServiceMagpie(strings.TrimRight(profile.Gateway, "/")+"/v1", profile.Token, profile.Model, authorize)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	runtime := &boardOwnerRuntime{config: config, cancel: cancel, done: make(chan struct{})}
	tools := []string{"post", "thread", "form", "finish", "thread_search", "thread_list", "thread_read", "history_list", "history_read", "history_grep", "knowledge", "watcher", "ingestion"}
	runner := owner.Runner{Store: ownerBoard{Store: store, authorize: authorize, previews: func(refs []board.PreviewReference) error {
		return server.validatePreviews(&peer{user: user, epoch: config.OwnerEpoch}, workspace, refs)
	}}, Magpie: magpie, ToolNames: tools, Agenda: owner.AgendaConfig{Off: true}, AuthorizeTool: func(name string) error {
		if err := authorize(); err != nil {
			return err
		}
		if slices.Contains(tools, name) {
			return nil
		}
		return errors.New("this owner tool is not enabled in Fenbase")
	}}
	runner.Ingestions = scopedMonitorControl{server: server, workspace: workspace.ID, project: config.Project, authorize: authorize}
	go func() {
		defer close(runtime.done)
		if err := runner.Run(ctx); err != nil && ctx.Err() == nil {
			log.Printf("fenbase owner %s stopped", workspace.ID)
		}
	}()
	return runtime, nil
}

func (server *Server) maintainBoards(ctx context.Context) {
	owners := map[string]*boardOwnerRuntime{}
	defer func() {
		for _, runtime := range owners {
			runtime.cancel()
		}
		for _, runtime := range owners {
			<-runtime.done
		}
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		state := server.Store.Snapshot()
		for sessionID, binding := range state.BoardRuns {
			workspace, exists := state.Workspaces[binding.Workspace]
			if !exists {
				continue
			}
			store, err := server.scopedBoard(state.Users[workspace.Owner], workspace)
			if err != nil {
				continue
			}
			request, err := store.Request(binding.Project, binding.Number)
			if err != nil || request.Session == binding.Run {
				continue
			}
			server.mu.Lock()
			host := server.hosts[sessionID]
			server.mu.Unlock()
			if host != nil {
				host.Stop()
			}
		}
		for id, runtime := range owners {
			select {
			case <-runtime.done:
				runtime.cancel()
				delete(owners, id)
				continue
			default:
			}
			workspace, exists := state.Workspaces[id]
			if !exists || state.Boards[id] != runtime.config || server.ownerAuthorization(workspace, runtime.config) != nil {
				runtime.cancel()
				<-runtime.done
				delete(owners, id)
			}
		}
		for id, config := range state.Boards {
			workspace, exists := state.Workspaces[id]
			if !exists {
				continue
			}
			if config.OwnerAgent != "" && owners[id] == nil {
				if runtime, err := server.startBoardOwner(ctx, workspace, config); err == nil {
					owners[id] = runtime
				}
			}
			store, err := server.scopedBoard(state.Users[workspace.Owner], workspace)
			if err != nil {
				continue
			}
			requests, err := store.Requests(config.Project)
			if err != nil {
				continue
			}
			for _, summary := range requests {
				if ctx.Err() != nil {
					return
				}
				request, err := store.Request(config.Project, summary.Number)
				if err != nil || len(request.Runs) == 0 {
					continue
				}
				if request.Stop == nil && request.Status != board.Working && request.Status != board.Unknown && !request.Asking() {
					continue
				}
				if err := server.reconcileBoardRun(store, workspace, config.Project, request); err != nil && !errors.Is(err, board.ErrConflict) {
					log.Printf("fenbase board %s thread %d reconciliation pending", id, request.Number)
				}
			}
			_, _ = store.NoteMainEvents(config.Project)
		}
	}
}

func (server *Server) saveBoardRun(session string, binding BoardRun) error {
	return server.Store.Update(func(state *State) error {
		if state.BoardRuns == nil {
			state.BoardRuns = map[string]BoardRun{}
		}
		state.BoardRuns[session] = binding
		return nil
	})
}

func (server *Server) reconcileBoardRun(store board.Store, workspace Workspace, project string, request board.Request) error {
	run := request.Runs[len(request.Runs)-1]
	lock := server.workspaceLock("board-run/" + run.ID)
	lock.Lock()
	defer lock.Unlock()
	state := server.Store.Snapshot()
	user, ok := state.Users[run.Principal]
	server.mu.Lock()
	host := server.hosts[run.ID]
	server.mu.Unlock()
	if !ok || run.Epoch != user.Epoch || !canAccess(user, workspace) {
		if host != nil {
			host.Stop()
		}
		if request.Starting() {
			_, err := store.FailStart(project, request.Number, run.ID, "Run authorization expired")
			return err
		}
		_, err := store.StallWithReason(project, request.Number, run.ID, "Run authorization expired; retry with an authorized account")
		return err
	}
	if request.Stop != nil {
		if host != nil {
			host.Stop()
		}
		_, err := store.Stopped(project, request.Number, run.ID)
		return err
	}
	store.RunPrincipal, store.RunEpoch = user.ID, user.Epoch
	session, exists := state.Sessions[run.ID]
	if !exists {
		session = Session{ID: run.ID, Workspace: workspace.ID, Owner: user.ID, Harness: request.Agent, State: "created", Created: time.Now().UTC()}
		binding := BoardRun{Workspace: workspace.ID, Project: project, Number: request.Number, Run: run.ID, Epoch: user.Epoch}
		if err := server.Store.Update(func(next *State) error {
			if next.BoardRuns == nil {
				next.BoardRuns = map[string]BoardRun{}
			}
			next.Sessions[session.ID], next.BoardRuns[session.ID] = session, binding
			return nil
		}); err != nil {
			return err
		}
		state.BoardRuns = server.Store.Snapshot().BoardRuns
	}
	if session.Workspace != workspace.ID || session.Owner != user.ID {
		return errors.New("run session identity conflict")
	}
	binding := state.BoardRuns[session.ID]
	if binding.Run != run.ID || binding.Project != project || binding.Number != request.Number || binding.Epoch != user.Epoch {
		return errors.New("run binding conflict")
	}
	if err := store.BindSession(project, request.Number, run.ID, session.ID); err != nil {
		return err
	}
	server.mu.Lock()
	host = server.hosts[session.ID]
	var attachErr error
	if host == nil {
		_, attachErr = server.Store.Attach(session, binding.After, "")
	}
	server.mu.Unlock()
	if attachErr != nil {
		return attachErr
	}
	finished, err := server.projectBoardEvents(store, session, &binding)
	if err != nil || finished {
		return err
	}
	operation, err := server.Store.Operation(session, "board-"+run.ID)
	if err != nil {
		return err
	}
	if operation.ID != "" {
		if host == nil || operation.State == "uncertain" {
			if request.Status == board.Working {
				_, err = store.FailInput(project, request.Number, run.ID)
			}
		}
		return err
	}
	if host == nil {
		connection := &peer{user: user, epoch: user.Epoch, workspace: workspace.ID}
		if _, err := server.startHost(connection, session); err != nil {
			server.mu.Lock()
			running := server.hosts[session.ID] != nil
			server.mu.Unlock()
			if running {
				return nil
			}
			_, writeErr := store.FailStart(project, request.Number, run.ID, "The configured agent could not start")
			return writeErr
		}
		return nil
	}
	host.mu.Lock()
	ready := host.ready && host.trajectoryTurn == ""
	host.mu.Unlock()
	if !ready {
		return nil
	}
	projectInfo, err := store.Project(project)
	if err != nil {
		return err
	}
	prompt := fmt.Sprintf("Handle this request in workspace %s. Project instructions: %s\n%s\nUse only Fenbase remote tools. Your final response is posted to the thread for the person to review.\n", workspace.Name, projectInfo.Description, board.Thread(projectInfo, request))
	operation, fresh, err := server.Store.ReserveInput(session, "board-"+run.ID, prompt)
	if err != nil || !fresh {
		return err
	}
	if _, err := store.Reconcile(project, request.Number, run.ID, "live"); err != nil {
		return err
	}
	if err := host.Send(session.ID, prompt); err != nil {
		return err
	}
	operation.State = "submitted"
	if _, err := server.Store.AppendEvent(session, "operation.updated", operation); err != nil {
		return err
	}
	return nil
}

func (server *Server) projectBoardEvents(store board.Store, session Session, binding *BoardRun) (bool, error) {
	events, err := server.Store.Events(session, binding.After, 128)
	if err != nil {
		return false, err
	}
	for _, event := range events {
		if event.Kind == "request.pending" || event.Kind == "request.resolved" || event.Kind == "request.expired" {
			var pending agentservice.PendingRequest
			if err := json.Unmarshal(event.Data, &pending); err != nil {
				return false, err
			}
			request, err := store.Request(binding.Project, binding.Number)
			if err != nil {
				return false, err
			}
			if pending.State == "pending" && (request.Status == board.Working || request.Asking()) {
				if !request.Asking() {
					if _, err := store.Ask(binding.Project, binding.Number, binding.Run); err != nil {
						return false, err
					}
				}
				if _, err := store.SetQuestion(binding.Project, binding.Number, binding.Run, board.Question{ID: pending.ID, App: "fenbase", Kind: "permission", Text: pending.Method}); err != nil {
					return false, err
				}
			} else if (pending.State == "resolved" || pending.State == "expired") && request.Asking() && request.Question != nil && request.Question.ID == pending.ID {
				if _, err := store.ConfirmStarted(binding.Project, binding.Number, binding.Run); err != nil {
					return false, err
				}
			}
		}
		var item agentservice.TurnItem
		if event.Kind == "turn.started" || event.Kind == "turn.completed" {
			if err := json.Unmarshal(event.Data, &item); err != nil {
				return false, err
			}
			binding.Turn = item.Turn
		}
		if event.Kind == "turn.completed" {
			body, err := server.boardTurnText(session, item.Turn)
			if err != nil {
				return false, err
			}
			outcome := board.Resolved
			request, err := store.Request(binding.Project, binding.Number)
			if err != nil {
				return false, err
			}
			if request.Asking() && request.Question == nil {
				outcome = board.NeedsYou
			}
			channel, err := store.Main(binding.Project)
			if err != nil {
				return false, err
			}
			for _, message := range channel.Messages {
				if form := message.Form; form != nil && form.Number == binding.Number && form.Session == binding.Run && form.State == "pending" {
					outcome = board.NeedsYou
					if body == "" {
						body = "The agent is waiting for your form response."
					}
				}
			}
			if item.Item == nil || item.Item.Reason != "" || body == "" {
				outcome = board.NeedsYou
				if item.Item != nil && item.Item.Reason == "error" {
					outcome = board.Failed
				}
				if body == "" {
					body = "The agent turn ended without a final response. Inspect the session before continuing."
				}
			}
			_, err = store.CompleteWithKey(binding.Project, binding.Number, binding.Run, session.Harness, body, outcome, "fenbase-"+item.Turn)
			if err != nil {
				return false, err
			}
			binding.After = event.Sequence
			return true, server.saveBoardRun(session.ID, *binding)
		}
		binding.After = event.Sequence
	}
	if len(events) != 0 {
		return len(events) == 128, server.saveBoardRun(session.ID, *binding)
	}
	return false, nil
}

func (server *Server) boardTurnText(session Session, turn string) (string, error) {
	items := map[string]string{}
	order := []string{}
	var after uint64
	for {
		events, err := server.Store.Events(session, after, 128)
		if err != nil {
			return "", err
		}
		if len(events) == 0 {
			break
		}
		for _, event := range events {
			after = event.Sequence
			if event.Kind != "item.updated" {
				continue
			}
			var item agentservice.TurnItem
			if err := json.Unmarshal(event.Data, &item); err != nil {
				return "", err
			}
			if item.Turn != turn || item.Item == nil || item.Item.Kind != "agent" {
				continue
			}
			if _, ok := items[item.ItemID]; !ok {
				order = append(order, item.ItemID)
			}
			if item.Delta {
				items[item.ItemID] += item.Item.Text
			} else {
				items[item.ItemID] = item.Item.Text
			}
		}
	}
	parts := []string{}
	for _, id := range order {
		parts = append(parts, items[id])
	}
	body := strings.Join(parts, "\n\n")
	if len(body) > 60000 {
		body = string([]rune(body)[:min(len([]rune(body)), 15000)]) + "\nFull response is available in the session."
	}
	return body, nil
}

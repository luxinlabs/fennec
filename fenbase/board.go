package fenbase

import (
	"encoding/json"
	"errors"
	"fennec/internal/agentservice"
	"fennec/internal/board"
	"fennec/internal/preview"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

type BoardService struct {
	MonitorEpoch   uint64 `json:"monitor_epoch,omitempty"`
	MonitorSession string `json:"monitor_session,omitempty"`
	Project        string `json:"project"`
	OwnerAgent     string `json:"owner_agent,omitempty"`
	OwnerEpoch     uint64 `json:"owner_epoch,omitempty"`
	OwnerRevision  uint64 `json:"owner_revision,omitempty"`
}

var boardMethods = []string{"board.initialize", "board.read", "board.threads", "board.thread.read", "board.thread.create", "board.thread.reply", "board.thread.retry", "board.thread.stop", "board.thread.done", "board.thread.report", "board.channel.read", "board.channel.post", "board.form.post", "board.form.submit", "board.approvals", "board.approval.respond", "board.owner.configure"}

type BoardRun struct {
	Workspace string `json:"workspace"`
	Project   string `json:"project"`
	Number    int    `json:"number"`
	Run       string `json:"run"`
	Epoch     uint64 `json:"epoch"`
	After     uint64 `json:"after"`
	Turn      string `json:"turn,omitempty"`
}

func (server *Server) scopedBoard(user User, workspace Workspace) (board.Store, error) {
	service, err := server.service(user.ID, workspace.ID)
	if err != nil {
		return board.Store{}, err
	}
	return board.Store{Home: service.Scope.Home, PreviewHome: service.Scope.Storage, StorageRoot: filepath.Join(service.Scope.Storage, "board"), WorkspacePath: server.Store.WorkPath(workspace.ID), Role: "cloud", RunPrincipal: user.ID, RunEpoch: user.Epoch, Launch: func(board.Store, board.Project, board.Request) {}, CheckModel: func(home, agent, model string) error {
		profile, err := service.Profile(agent)
		if err != nil {
			return err
		}
		if model != profile.Model {
			return errors.New("configure the requested model through the scoped provider service first")
		}
		return nil
	}}, nil
}

func (server *Server) saveBoard(workspace string, config BoardService) error {
	return server.Store.Update(func(state *State) error {
		if state.Boards == nil {
			state.Boards = map[string]BoardService{}
		}
		state.Boards[workspace] = config
		return nil
	})
}

func (server *Server) boardOperation(connection *peer, workspace Workspace, message Message) (any, error) {
	lock := server.workspaceLock("board/" + workspace.ID)
	lock.Lock()
	defer lock.Unlock()
	if _, err := server.authorize(connection, workspace.ID); err != nil {
		return nil, err
	}
	store, err := server.scopedBoard(connection.user, workspace)
	if err != nil {
		return nil, err
	}
	var input struct {
		Number     int                      `json:"number"`
		Message    int                      `json:"message"`
		Title      string                   `json:"title"`
		Body       string                   `json:"body"`
		Agent      string                   `json:"agent"`
		Run        string                   `json:"run"`
		Outcome    string                   `json:"outcome"`
		Key        string                   `json:"operation_id"`
		Request    string                   `json:"request_id"`
		Session    string                   `json:"session_id"`
		Decision   string                   `json:"decision"`
		Form       board.MessageForm        `json:"form"`
		Submission board.FormSubmission     `json:"submission"`
		Previews   []board.PreviewReference `json:"previews"`
	}
	if err := json.Unmarshal(message.Data, &input); err != nil && len(message.Data) != 0 {
		return nil, err
	}
	config := server.Store.Snapshot().Boards[workspace.ID]
	if message.Type == "board.initialize" {
		if connection.user.ID != workspace.Owner {
			return nil, errors.New("workspace owner required")
		}
		if config.Project != "" {
			return config, nil
		}
		if !board.Agents[input.Agent] || !knownHarness(input.Agent) {
			return nil, errors.New("unsupported board agent")
		}
		projects, err := store.Projects()
		if err != nil {
			return nil, err
		}
		if len(projects) > 0 {
			config.Project = projects[0].ID
		} else {
			project, err := store.CreateProject(board.Project{Name: workspace.Name, Key: "FEN", Next: 1, Color: "#777777", Agent: input.Agent, Dispatch: board.DispatchSingle, Workers: []board.Worker{{Agent: input.Agent, On: true}}})
			if err != nil {
				return nil, err
			}
			config.Project = project.ID
		}
		return config, server.saveBoard(workspace.ID, config)
	}
	if config.Project == "" {
		return nil, errors.New("initialize this workspace's board first")
	}
	project := config.Project
	decodedBody, decodedRefs, err := preview.DecodeReply(input.Body)
	if err != nil {
		return nil, err
	}
	_, legacyRefs := preview.ExtractLegacy(decodedBody)
	if err := server.validatePreviews(connection, workspace, append(decodedRefs, legacyRefs...)); err != nil {
		return nil, err
	}
	if err := server.validatePreviews(connection, workspace, input.Previews); err != nil {
		return nil, err
	}
	if err := server.validatePreviews(connection, workspace, input.Form.Previews); err != nil {
		return nil, err
	}
	if strings.HasPrefix(message.Type, "board.knowledge.") || strings.HasPrefix(message.Type, "board.monitor.") {
		return server.boardOperations(connection, workspace, store, project, message)
	}
	switch message.Type {
	case "board.read":
		return store.Project(project)
	case "board.threads":
		return store.Requests(project)
	case "board.thread.read":
		return store.Request(project, input.Number)
	case "board.thread.create":
		return store.CreateRequestForAgent(project, connection.user.Name, input.Title, input.Body, nil, input.Agent)
	case "board.thread.reply":
		return store.FollowUp(project, input.Number, connection.user.Name, input.Body, nil)
	case "board.thread.retry":
		return store.Retry(project, input.Number)
	case "board.thread.stop":
		return store.Stop(project, input.Number, connection.user.Name, board.StopOnly)
	case "board.thread.done":
		return store.Stop(project, input.Number, connection.user.Name, board.StopDone)
	case "board.thread.report":
		if len(input.Previews) > 0 {
			input.Body = string(payload(map[string]any{"body": input.Body, "previews": input.Previews}))
		}
		if input.Outcome != board.Resolved && input.Outcome != board.NeedsYou && input.Outcome != board.Failed {
			return nil, board.ErrInvalid
		}
		request, err := store.Request(project, input.Number)
		if err != nil {
			return nil, err
		}
		if len(request.Runs) == 0 || request.Session != input.Run {
			return nil, board.ErrConflict
		}
		run := request.Runs[len(request.Runs)-1]
		if run.Principal != connection.user.ID || run.Epoch != connection.epoch {
			return nil, errors.New("run owner required")
		}
		if input.Key == "" {
			return nil, errors.New("operation_id required")
		}
		completed, err := store.CompleteWithKey(project, input.Number, input.Run, request.Agent, input.Body, input.Outcome, input.Key)
		if err == nil {
			server.notifyCanonicalAsync(workspace.Owner, workspace.ID, fmt.Sprintf("thread:%s:%d:%s:%s", project, input.Number, input.Outcome, input.Key), board.Notification{
				Title:   "Thread " + input.Outcome,
				Body:    input.Body,
				Project: project,
				Number:  input.Number,
			})
		}
		return completed, err
	case "board.channel.read":
		return store.Main(project)
	case "board.channel.post":
		attachments, err := board.PreviewAttachments(input.Previews)
		if err != nil {
			return nil, err
		}
		return store.PostMainWithClientID(project, connection.user.Name, input.Body, false, attachments, 0, input.Key)
	case "board.form.post":
		if err := boardFormAllowed(input.Form); err != nil {
			return nil, err
		}
		return store.PostForm(project, input.Body, input.Form)
	case "board.form.submit":
		input.Submission.Author = connection.user.Name
		if len(input.Submission.Secrets) != 0 {
			return nil, errors.New("secret delivery is not enabled")
		}
		return store.SubmitForm(project, input.Message, input.Submission)
	case "board.approvals":
		return server.boardApprovals(connection, workspace)
	case "board.approval.respond":
		return server.dispatch(connection, Message{Type: "session.respond", Workspace: workspace.ID, Session: input.Session, Data: payload(map[string]string{"request_id": input.Request, "decision": input.Decision})})
	case "board.owner.configure":
		if connection.user.ID != workspace.Owner {
			return nil, errors.New("workspace owner required")
		}
		if input.Agent != "" {
			service, err := server.service(connection.user.ID, workspace.ID)
			if err != nil {
				return nil, err
			}
			profile, err := service.Profile(input.Agent)
			if err != nil {
				return nil, err
			}
			if profile.Mode != "magpie" || !slices.Contains(server.Config.Gateways, profile.Gateway) {
				return nil, errors.New("owner requires a scoped approved Magpie profile")
			}
			config.OwnerRevision = profile.Revision
			if err := server.enableMonitors(connection, workspace); err != nil {
				return nil, err
			}
			monitor := server.Store.Snapshot().Boards[workspace.ID]
			config.MonitorSession, config.MonitorEpoch = monitor.MonitorSession, monitor.MonitorEpoch
		}
		config.OwnerAgent, config.OwnerEpoch = input.Agent, connection.epoch
		return config, server.saveBoard(workspace.ID, config)
	default:
		return nil, errors.New("unknown board method")
	}
}

func boardFormAllowed(form board.MessageForm) error {
	if form.Entry != nil || form.Outbound != "" {
		return errors.New("external actions are not enabled")
	}
	for _, field := range form.Fields {
		if field.Kind == "password" || field.Use != nil {
			return errors.New("secret delivery is not enabled")
		}
	}
	return nil
}

type ApprovalForm struct {
	Request agentservice.PendingRequest `json:"request"`
	Form    board.MessageForm           `json:"form"`
}

func (server *Server) boardApprovals(connection *peer, workspace Workspace) ([]ApprovalForm, error) {
	forms := []ApprovalForm{}
	for _, session := range server.Store.Snapshot().Sessions {
		if session.Workspace != workspace.ID || session.Owner != connection.user.ID {
			continue
		}
		server.mu.Lock()
		generation := ""
		if host := server.hosts[session.ID]; host != nil && host.authorized() == nil {
			generation = host.generation
		}
		attached, err := server.Store.Attach(session, 0, generation)
		server.mu.Unlock()
		if err != nil {
			return nil, err
		}
		for _, request := range attached.Pending {
			options := []board.FormOption{}
			for _, choice := range request.Choices {
				options = append(options, board.FormOption{ID: choice, Label: choice})
			}
			forms = append(forms, ApprovalForm{Request: request, Form: board.MessageForm{Kind: "form", Session: session.ID, QuestionID: request.ID, State: request.State, Fields: []board.FormField{{ID: "decision", Label: request.Method, Kind: "single", Required: true, Options: options}}}})
		}
	}
	return forms, nil
}

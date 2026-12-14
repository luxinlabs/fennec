package board

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/ingestion"
	"fennec/internal/telemetry"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type handlerKey struct {
	home      string
	role      string
	namespace string
}

var storeHandlers sync.Map // handlerKey -> http.Handler

// Handler serves the board API. It has no listener of its own: it is reached
// only through the authenticated resident `board` socket (Dial). Do not expose
// it via ingress.
func (s Store) Handler() http.Handler {
	if s.Now == nil && s.RunID == nil && s.FormSecrets == nil {
		key := handlerKey{home: s.Home, role: s.Role, namespace: s.Namespace}
		if h, ok := storeHandlers.Load(key); ok {
			return h.(http.Handler)
		}
		h := s.buildHandler()
		actual, _ := storeHandlers.LoadOrStore(key, h)
		return actual.(http.Handler)
	}
	return s.buildHandler()
}

type boardHandler struct {
	http.Handler
}

func (s Store) buildHandler() http.Handler {
	mux := http.NewServeMux()
	s.registerFormRoutes(mux)
	mux.HandleFunc("POST /v1/sync", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
		var in Exchange
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			writeError(w, ErrInvalid)
			return
		}
		// The stamp is taken before Sync so a change landing in between
		// still wakes the wait below.
		stamp := s.ChangeStamp()
		out, err := s.Sync(in)
		if err != nil {
			writeError(w, err)
			return
		}
		if in.Wait > 0 && len(in.Events) == 0 && len(out.Events) == 0 && !out.More {
			wait := min(time.Duration(in.Wait)*time.Millisecond, MaxSyncWait)
			if s.WaitChange(r.Context(), stamp, wait) != stamp {
				if out, err = s.Sync(Exchange{Seen: in.Seen}); err != nil {
					writeError(w, err)
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	})
	decode := func(w http.ResponseWriter, r *http.Request, value any) bool {
		r.Body = http.MaxBytesReader(w, r.Body, 2*maxIcon+maxBody+(16<<10))
		if err := json.NewDecoder(r.Body).Decode(value); err != nil {
			writeError(w, ErrInvalid)
			return false
		}
		return true
	}
	number := func(w http.ResponseWriter, r *http.Request) (int, bool) {
		n, err := strconv.Atoi(r.PathValue("n"))
		if err != nil || n < 1 {
			writeError(w, ErrNotFound)
			return 0, false
		}
		return n, true
	}
	reply := func(w http.ResponseWriter, value any, err error) {
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(value)
	}
	s.registerIOSUsageRoutes(mux, reply)
	mux.HandleFunc("GET /v1/telemetry/status", func(w http.ResponseWriter, r *http.Request) {
		reply(w, telemetry.CloudStatus(s.Home), nil)
	})
	mux.HandleFunc("POST /v1/telemetry/preferences", func(w http.ResponseWriter, r *http.Request) {
		var prefs telemetry.CloudPreferences
		if decode(w, r, &prefs) {
			reply(w, map[string]bool{"saved": true}, telemetry.SaveCloudPreferences(s.Home, prefs))
		}
	})
	mux.HandleFunc("GET /v1/projects", func(w http.ResponseWriter, r *http.Request) {
		projects, err := s.Projects()
		type row struct {
			Project
			SyncStatus string     `json:"sync_status"`
			SyncedAt   *time.Time `json:"synced_at,omitempty"`
			Open       int        `json:"open"`
			NeedsYou   int        `json:"needs_you"`
		}
		rows := []row{}
		status, synced := s.SyncStatus(), s.SyncedAt()
		for _, p := range projects {
			item := row{Project: p, SyncStatus: status}
			if !synced.IsZero() {
				item.SyncedAt = &synced
			}
			item.Open, item.NeedsYou, _ = s.requestCounts(p.ID)
			rows = append(rows, item)
		}
		reply(w, rows, err)
	})
	mux.HandleFunc("POST /v1/projects", func(w http.ResponseWriter, r *http.Request) {
		var p Project
		if decode(w, r, &p) {
			p, err := s.CreateProject(p)
			reply(w, p, err)
		}
	})
	// FEN-281: the project list in a new order (dragged in the desktop rail).
	mux.HandleFunc("POST /v1/projects/order", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Order []string `json:"order"`
		}
		if decode(w, r, &body) {
			projects, err := s.ReorderProjects(body.Order)
			reply(w, projects, err)
		}
	})
	mux.HandleFunc("GET /v1/projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.Project(r.PathValue("id"))
		reply(w, p, err)
	})
	mux.HandleFunc("DELETE /v1/projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		err := s.DeleteProject(r.PathValue("id"))
		reply(w, map[string]bool{"deleted": err == nil}, err)
	})
	mux.HandleFunc("POST /v1/projects/{id}/archive", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.ArchiveProject(r.PathValue("id"), true)
		reply(w, p, err)
	})
	mux.HandleFunc("POST /v1/projects/{id}/unarchive", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.ArchiveProject(r.PathValue("id"), false)
		reply(w, p, err)
	})
	mux.HandleFunc("PATCH /v1/projects/{id}", func(w http.ResponseWriter, r *http.Request) {
		var change json.RawMessage
		if decode(w, r, &change) {
			p, err := s.UpdateProject(r.PathValue("id"), change)
			reply(w, p, err)
		}
	})
	// FEN-469: a client reports the system time zone (an IANA name); every
	// project takes it, for the owner agent's times.
	mux.HandleFunc("POST /v1/time_zone", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			TimeZone string `json:"time_zone"`
		}
		if decode(w, r, &body) {
			changed, err := s.SetTimeZone(body.TimeZone)
			reply(w, map[string]int{"changed": changed}, err)
		}
	})
	// FEN-145: the agents the composer offers, with their models and
	// reasoning efforts, as this computer's agent configuration lists them.
	// FEN-472: what is left of each subscription the agents run on.
	mux.HandleFunc("GET /v1/usage", func(w http.ResponseWriter, r *http.Request) {
		reply(w, s.SubscriptionUsage(r.Context()), nil)
	})
	mux.HandleFunc("POST /v1/usage/reset", func(w http.ResponseWriter, r *http.Request) {
		var in UsageResetRequest
		if !decode(w, r, &in) {
			return
		}
		result, err := s.ResetSubscriptionUsage(r.Context(), in)
		reply(w, result, err)
	})
	// FEN-472 (#839): the same once an account is added or removed in
	// Magpie, or after 20 s (the desktop asks again while Usages shows).
	mux.HandleFunc("GET /v1/usage/wait/{stamp}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, s.WaitSubscriptionUsage(r.Context(), r.PathValue("stamp"), 20*time.Second), nil)
	})
	// FEN-650: the models the projects' assistant (owner agent) may run on,
	// in the order the person set in Settings, and the one in use.
	mux.HandleFunc("GET /v1/model_order", func(w http.ResponseWriter, r *http.Request) {
		reply(w, s.ModelOrderView(r.Context()), nil)
	})
	mux.HandleFunc("POST /v1/model_order", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Providers []string `json:"providers"`
		}
		if !decode(w, r, &body) {
			return
		}
		if err := s.SetModelOrder(body.Providers); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, s.ModelOrderView(r.Context()), nil)
	})
	mux.HandleFunc("GET /v1/agents", func(w http.ResponseWriter, r *http.Request) {
		if AgentModels == nil {
			writeError(w, ErrNotFound)
			return
		}
		reply(w, map[string]any{"agents": AgentModels(r.Context(), s.Home)}, nil)
	})
	// FEN-271: the same list with the project and agent in the path. The
	// desktop's daemon only forwards paths without a query string (cli
	// boardPath), so `/v1/skills?…` never reached the board from the app.
	mux.HandleFunc("GET /v1/projects/{id}/skills/{agent}", func(w http.ResponseWriter, r *http.Request) {
		if Skills == nil {
			writeError(w, ErrNotFound)
			return
		}
		agent := r.PathValue("agent")
		if !Agents[agent] {
			writeError(w, ErrInvalid)
			return
		}
		p, err := s.Project(r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		reply(w, map[string]any{"skills": Skills(r.Context(), s.Home, agent, p)}, nil)
	})
	// FEN-260: the skills `$` offers in the New Request box, for one agent
	// and (optionally) the project whose checkout adds its own skills.
	mux.HandleFunc("GET /v1/skills", func(w http.ResponseWriter, r *http.Request) {
		if Skills == nil {
			writeError(w, ErrNotFound)
			return
		}
		agent := r.URL.Query().Get("agent")
		if !Agents[agent] {
			writeError(w, ErrInvalid)
			return
		}
		var p Project
		if id := r.URL.Query().Get("project"); id != "" {
			var err error
			if p, err = s.Project(id); err != nil {
				writeError(w, err)
				return
			}
		}
		reply(w, map[string]any{"skills": Skills(r.Context(), s.Home, agent, p)}, nil)
	})
	mux.HandleFunc("GET /v1/projects/{id}/requests", func(w http.ResponseWriter, r *http.Request) {
		list, err := s.Requests(r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		query := r.URL.Query()
		mobile := query.Get("view") == "mobile"
		if query.Get("paged") == "1" {
			page, pageErr := paginateMobileRequests(list, query)
			if pageErr != nil {
				writeError(w, pageErr)
				return
			}
			if mobile {
				for index := range page.Items {
					page.Items[index].Request = requestForMobile(page.Items[index].Request)
				}
			}
			reply(w, page, nil)
			return
		}
		if mobile {
			for index := range list {
				list[index].Request = requestForMobile(list[index].Request)
			}
		}
		reply(w, list, nil)
	})
	mux.HandleFunc("GET /v1/projects/{id}/requests/index", func(w http.ResponseWriter, r *http.Request) {
		page, err := s.RequestIndex(r.PathValue("id"), 0, "", 0)
		reply(w, page, err)
	})
	mux.HandleFunc("GET /v1/projects/{id}/requests/index/{offset}/{revision}", func(w http.ResponseWriter, r *http.Request) {
		offset, err := strconv.Atoi(r.PathValue("offset"))
		if err != nil {
			writeError(w, ErrInvalid)
			return
		}
		page, err := s.RequestIndex(r.PathValue("id"), offset, r.PathValue("revision"), 0)
		reply(w, page, err)
	})
	mux.HandleFunc("GET /v1/projects/{id}/requests/changes/{at}", func(w http.ResponseWriter, r *http.Request) {
		at, err := strconv.ParseInt(r.PathValue("at"), 10, 64)
		if err != nil || at <= 0 {
			writeError(w, ErrInvalid)
			return
		}
		page, err := s.RequestIndex(r.PathValue("id"), 0, "", at)
		reply(w, page, err)
	})
	mux.HandleFunc("POST /v1/projects/{id}/requests", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			// Older clients still send "tag"/"tags"; they are ignored (FEN-326).
			Author, Title, Body string
			Attachments         []Attachment `json:"attachments"`
			// Agent is the agent that should take the request (FEN-110),
			// with the model and effort picked in the composer (FEN-145).
			Agent  string `json:"agent"`
			Model  string `json:"model"`
			Effort string `json:"effort"`
			// RunLocation overrides shared routing for this request only.
			RunLocation string `json:"run_location"`
		}
		if decode(w, r, &body) {
			req, err := s.CreateRequestWith(r.PathValue("id"), body.Author, body.Title, body.Body, body.Attachments, Choice{Agent: body.Agent, Model: body.Model, Effort: body.Effort, Location: body.RunLocation})
			reply(w, req, err)
		}
	})
	mux.HandleFunc("GET /v1/attachments/{id}/{offset}", func(w http.ResponseWriter, r *http.Request) {
		offset, err := strconv.ParseInt(r.PathValue("offset"), 10, 64)
		if err != nil {
			writeError(w, ErrInvalid)
			return
		}
		chunk, err := s.ReadAttachmentChunk(r.PathValue("id"), offset)
		reply(w, chunk, err)
	})
	mux.HandleFunc("POST /v1/attachments/{id}", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, AttachmentChunkBytes*2)
		var chunk AttachmentChunk
		if json.NewDecoder(r.Body).Decode(&chunk) != nil || chunk.Attachment.ID != r.PathValue("id") {
			writeError(w, ErrInvalid)
			return
		}
		err := s.WriteAttachmentChunk(chunk)
		reply(w, map[string]bool{"saved": err == nil}, err)
	})
	mux.HandleFunc("GET /v1/projects/{id}/requests/{n}", func(w http.ResponseWriter, r *http.Request) {
		if n, ok := number(w, r); ok {
			req, err := s.Request(r.PathValue("id"), n)
			if err == nil {
				req = s.RequestForUI(req)
				if r.URL.Query().Get("view") == "mobile" {
					req = requestForMobile(req)
				}
			}
			// THI-103: the thread carries its links and backlinks.
			related, _ := s.Related(r.PathValue("id"), n)
			reply(w, struct {
				Request
				Related []Related `json:"related"`
			}{req, related}, err)
		}
	})
	mux.HandleFunc("DELETE /v1/projects/{id}/requests/{n}", func(w http.ResponseWriter, r *http.Request) {
		if n, ok := number(w, r); ok {
			err := s.DeleteRequest(r.PathValue("id"), n)
			reply(w, map[string]bool{"deleted": err == nil}, err)
		}
	})
	mux.HandleFunc("PATCH /v1/projects/{id}/requests/{n}", func(w http.ResponseWriter, r *http.Request) {
		// Only "status" is read; older clients' "tag"/"tags" are ignored
		// (FEN-326).
		var body struct{ Status string }
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			var req Request
			var err error
			if body.Status == Resolved {
				req, err = s.Stop(r.PathValue("id"), n, "", StopDone)
			} else {
				req, err = s.Change(r.PathValue("id"), n, body.Status)
			}
			if r.URL.Query().Get("receipt") == "1" {
				reply(w, statusReceipt(req), err)
				return
			}
			reply(w, req, err)
		}
	})
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/stop", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Session, Author string }
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			scheduled, err := s.StopSession(r.PathValue("id"), n, body.Session, body.Author)
			reply(w, map[string]bool{"scheduled": scheduled}, err)
		}
	})
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/messages", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Author, Agent, Body string }
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			req, err := s.Reply(r.PathValue("id"), n, body.Author, body.Agent, body.Body)
			reply(w, req, err)
		}
	})
	// THI-176: answer the question an asking run's agent waits on in its
	// session. Body: {"author", "question" (its id), "picks": [[0], [1, 2]],
	// "allow": true|false (permission prompts), "text"}.
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/answer", func(w http.ResponseWriter, r *http.Request) {
		var body Answer
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			req, err := s.Answer(r.PathValue("id"), n, body)
			reply(w, req, err)
		}
	})
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/links", func(w http.ResponseWriter, r *http.Request) {
		// Body: {"number": 42, "kind": "related"|"duplicate"|		// Body: {"number": 42, "kind": "related"|"duplicate"|"" (removes), "author": "…"}.
		// An agent also sends its "agent" and run "session"; only the run
		// working on the request may change its links.
		var body struct {
			Number                       int
			Kind, Author, Session, Agent string
		}
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			req, err := s.SetLink(r.PathValue("id"), n, body.Number, body.Kind, body.Author, body.Session, body.Agent)
			reply(w, req, err)
		}
	})
	// The run working on request n files a new request for its person
	// (`thread new`); see Store.FileRequest.
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/file", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Session, Agent, Text string }
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			req, err := s.FileRequest(r.PathValue("id"), n, body.Session, body.Agent, body.Text)
			reply(w, req, err)
		}
	})
	// The run working on request n sets its project's description and/or icon
	// (`thread describe`, `thread icon`; FEN-267). The icon arrives rendered.
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/project", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Session, Agent    string
			Description, Icon *string
			IconDark          *string `json:"icon_dark"`
		}
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			p, err := s.SetProjectInfo(r.PathValue("id"), n, body.Session, body.Agent, body.Description, body.Icon, body.IconDark)
			reply(w, p, err)
		}
	})
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/continue", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Author, Body string
			Attachments  []Attachment
		}
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			value, err := s.FollowUp(r.PathValue("id"), n, body.Author, body.Body, body.Attachments)
			reply(w, value, err)
		}
	})
	// Fennec for iPhone registers where its notifications go (FEN-830, push.go).
	mux.HandleFunc("POST /v1/push/devices", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Device, Handle, Name string }
		if decode(w, r, &body) {
			reply(w, map[string]bool{"registered": true}, s.RegisterPushDevice(body.Device, body.Handle, body.Name))
		}
	})
	mux.HandleFunc("DELETE /v1/push/devices/{device}", func(w http.ResponseWriter, r *http.Request) {
		reply(w, map[string]bool{"removed": true}, s.RemovePushDevice(r.PathValue("device")))
	})
	mux.HandleFunc("GET /v1/push/devices", func(w http.ResponseWriter, r *http.Request) {
		reply(w, s.PushDeviceNames(), nil)
	})
	// A working agent records what it is waiting on without completing its run.
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/progress", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Session, Agent, Body, Key string }
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			value, err := s.ProgressWithKey(r.PathValue("id"), n, body.Session, body.Agent, body.Body, body.Key)
			reply(w, value, err)
		}
	})
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/complete", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Session, Agent, Body, Outcome, Reason, Key string }
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			var value Request
			var err error
			if body.Outcome == Done {
				value, err = s.CloseWithKey(r.PathValue("id"), n, body.Session, body.Agent, body.Body, body.Reason, body.Key)
			} else {
				value, err = s.CompleteWithKey(r.PathValue("id"), n, body.Session, body.Agent, body.Body, body.Outcome, body.Key)
			}
			reply(w, value, err)
		}
	})
	// An agent records the version it published for a Feedback request (FEN-230).
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/released", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Session, Agent, Version string }
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			value, err := s.RecordRelease(r.PathValue("id"), n, body.Session, body.Agent, body.Version)
			reply(w, value, err)
		}
	})
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/fail", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Session string }
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			value, err := s.Fail(r.PathValue("id"), n, body.Session)
			reply(w, value, err)
		}
	})
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/reconcile", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Session, State string }
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			value, err := s.Reconcile(r.PathValue("id"), n, body.Session, body.State)
			reply(w, value, err)
		}
	})
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/release", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Session string }
		if n, ok := number(w, r); ok && decode(w, r, &body) {
			req, err := s.Release(r.PathValue("id"), n, body.Session)
			reply(w, req, err)
		}
	})
	// The explicit retry of an unknown, failed or needs-you request; see Store.Retry.
	mux.HandleFunc("POST /v1/projects/{id}/requests/{n}/retry", func(w http.ResponseWriter, r *http.Request) {
		if n, ok := number(w, r); ok {
			req, err := s.Retry(r.PathValue("id"), n)
			reply(w, req, err)
		}
	})
	// FEN-291: the main channel, one per project since FEN-298. GET reads
	// it; /wait/{stamp} answers once it differs from that stamp (or after
	// 20 s); POST adds the person's message, which wakes the project's owner
	// agent.
	// FEN-376: each read also comes bare, under /main/bare/..., without
	// the images' thumbnails (MainChannel.Bare); a client reads those
	// separately from /main/thumbnails/{ids}. The plain routes still carry
	// them, for clients that predate it. FEN-665: bare thread events carry
	// only their headline (MainChannel.Headlines).
	for _, prefix := range []string{"/v1/projects/{id}/main", "/v1/projects/{id}/main/bare"} {
		bare := strings.HasSuffix(prefix, "/bare")
		send := func(w http.ResponseWriter, c MainChannel, err error) {
			c.ClientMessages = nil
			c.Messages = withoutAgendaEvents(c.Messages)
			if bare && err == nil {
				c = s.mainPreviews(c).Headlines()
			} else if err == nil {
				c = s.MainForUI(c)
			}
			reply(w, c, err)
		}
		mux.HandleFunc("GET "+prefix, func(w http.ResponseWriter, r *http.Request) {
			project := r.PathValue("id")
			c, err := s.Main(project)
			send(w, s.VisibleMain(project, c), err)
		})
		// FEN-322: only the messages newer than {after}, for a client that
		// keeps the channel it read (switching projects shows it at once).
		mux.HandleFunc("GET "+prefix+"/after/{after}", func(w http.ResponseWriter, r *http.Request) {
			after, err := strconv.Atoi(r.PathValue("after"))
			if err != nil {
				reply(w, nil, ErrInvalid)
				return
			}
			project := r.PathValue("id")
			c, err := s.Main(project)
			send(w, s.VisibleMainAfter(project, c, after), err)
		})
		// FEN-358: one page of the channel, the newest {limit} messages
		// (before message {before}, for the page above the one shown);
		// "older" says whether there is more history before it.
		mainPage := func(w http.ResponseWriter, r *http.Request, before string) {
			limit, err := strconv.Atoi(r.PathValue("limit"))
			b, berr := strconv.Atoi(before)
			if err != nil || berr != nil || limit < 1 || b < 0 {
				reply(w, nil, ErrInvalid)
				return
			}
			project := r.PathValue("id")
			c, err := s.Main(project)
			send(w, s.VisibleMainPage(project, c, b, limit), err)
		}
		mux.HandleFunc("GET "+prefix+"/last/{limit}", func(w http.ResponseWriter, r *http.Request) {
			mainPage(w, r, "0")
		})
		mux.HandleFunc("GET "+prefix+"/before/{before}/last/{limit}", func(w http.ResponseWriter, r *http.Request) {
			mainPage(w, r, r.PathValue("before"))
		})
		mux.HandleFunc("GET "+prefix+"/wait/{stamp}/after/{after}", func(w http.ResponseWriter, r *http.Request) {
			after, err := strconv.Atoi(r.PathValue("after"))
			if err != nil {
				reply(w, nil, ErrInvalid)
				return
			}
			project := r.PathValue("id")
			c, err := s.WaitMain(r.Context(), project, r.PathValue("stamp"), 20*time.Second)
			send(w, s.VisibleMainAfter(project, c, after), err)
		})
		mux.HandleFunc("GET "+prefix+"/wait/{stamp}", func(w http.ResponseWriter, r *http.Request) {
			project := r.PathValue("id")
			c, err := s.WaitMain(r.Context(), project, r.PathValue("stamp"), 20*time.Second)
			send(w, s.VisibleMain(project, c), err)
		})
	}
	// FEN-376: the thumbnails of some messages' images, by attachment ID.
	// {ids} are message ids joined by "." (the daemon's board paths allow
	// no "," or "?").
	mux.HandleFunc("GET /v1/projects/{id}/main/thumbnails/{ids}", func(w http.ResponseWriter, r *http.Request) {
		var ids []int
		for _, part := range strings.Split(r.PathValue("ids"), ".") {
			id, err := strconv.Atoi(part)
			if err != nil || id < 1 {
				reply(w, nil, ErrInvalid)
				return
			}
			ids = append(ids, id)
		}
		thumbnails, err := s.MainThumbnails(r.PathValue("id"), ids)
		reply(w, map[string]any{"thumbnails": thumbnails}, err)
	})
	// FEN-468: every project's channel head at once, held until one
	// changes (since: the stamp the caller has; wait_ms: at most
	// MaxHeadsWait). The desktop read each project's head every 10 s.
	mux.HandleFunc("GET /v1/main/heads", func(w http.ResponseWriter, r *http.Request) {
		wait, _ := strconv.Atoi(r.URL.Query().Get("wait_ms"))
		heads, err := s.WaitMainHeads(r.Context(), r.URL.Query().Get("since"), min(time.Duration(max(wait, 0))*time.Millisecond, MaxHeadsWait))
		reply(w, heads, err)
	})
	mux.HandleFunc("GET /v1/projects/{id}/main/head", func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("id")
		if _, err := s.Project(project); err != nil {
			reply(w, nil, err)
			return
		}
		c, err := s.Main(project)
		reply(w, c.Head(), err)
	})
	mux.HandleFunc("POST /v1/projects/{id}/main/messages", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ClientMessageID      string                      `json:"client_message_id"`
			TelemetryPreferences *telemetry.CloudPreferences `json:"telemetry_preferences"`
			Author, Body         string
			Attachments          []Attachment
			// FEN-366: the id of the message this one quotes.
			Quote int
		}
		if decode(w, r, &body) {
			if key := r.Header.Get("Idempotency-Key"); key != "" {
				if body.ClientMessageID != "" && body.ClientMessageID != key {
					reply(w, nil, ErrInvalid)
					return
				}
				body.ClientMessageID = key
			}
			project := r.PathValue("id")
			if _, err := s.Project(project); err != nil {
				reply(w, nil, err)
				return
			}
			if body.TelemetryPreferences != nil {
				_ = telemetry.SaveCloudPreferences(s.Home, *body.TelemetryPreferences)
			}
			m, err := s.PostMainWithClientID(project, body.Author, body.Body, false, body.Attachments, body.Quote, body.ClientMessageID)
			reply(w, m, err)
		}
	})
	// FEN-441: the person approves or rejects a watcher proposal card, or
	// (older clients) stops a watcher from its "started" notice ({msg} is its message id;
	// decision approve, reject or stop). A rejected card may get its reason later:
	// reject it again with the reason.
	mux.HandleFunc("POST /v1/projects/{id}/main/proposals/{msg}", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Decision, Reason, Author string }
		if decode(w, r, &body) {
			project := r.PathValue("id")
			if _, err := s.Project(project); err != nil {
				reply(w, nil, err)
				return
			}
			id, err := strconv.Atoi(r.PathValue("msg"))
			if err != nil || id < 1 {
				reply(w, nil, ErrInvalid)
				return
			}
			m, err := s.DecideWatcher(project, id, body.Decision, body.Author, body.Reason)
			reply(w, m, err)
		}
	})
	// FEN-441: a project's watchers (declarations, stats, rejections).
	mux.HandleFunc("GET /v1/projects/{id}/main/watchers", func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("id")
		if _, err := s.Project(project); err != nil {
			reply(w, nil, err)
			return
		}
		f, err := s.Watchers(project)
		reply(w, f, err)
	})
	// FEN-926: owner-agent wake records (7-day hourly heatmap + lazy-loaded timeline).
	mux.HandleFunc("GET /v1/projects/{id}/wakeups", func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("id")
		if _, err := s.Project(project); err != nil {
			reply(w, nil, err)
			return
		}
		q := r.URL.Query()
		tzOffset, _ := strconv.Atoi(q.Get("tz_offset"))
		limit, _ := strconv.Atoi(q.Get("limit"))
		includeHeatmap := q.Get("heatmap") != "0"
		var before time.Time
		if raw := strings.TrimSpace(q.Get("before")); raw != "" {
			if ns, err := strconv.ParseInt(raw, 10, 64); err == nil && ns > 0 {
				before = time.Unix(0, ns).UTC()
			} else if parsed, err := time.Parse(time.RFC3339Nano, raw); err == nil {
				before = parsed
			} else if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
				before = parsed
			}
		}
		resp, err := s.Wakeups(project, tzOffset, before, limit, includeHeatmap)
		reply(w, resp, err)
	})
	// FEN-334: a project's ingestions, their health and their events.
	mux.HandleFunc("GET /v1/projects/{id}/ingestions", func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("id")
		if _, err := s.Project(project); err != nil {
			reply(w, nil, err)
			return
		}
		f, err := s.Ingestions(project)
		wf, werr := s.Watchers(project)
		if werr == nil {
			stored := f
			f = f.Declared(project, wf)
			if r.URL.Query().Get("include_retired") == "1" {
				f = f.WithRetired(project, wf, stored)
			}
		}
		list := f.List()
		summary := r.URL.Query().Get("view") == "summary"
		if !summary {
			if b, e := s.WatcherBook(project); e == nil {
				list = list.WithLedger(b)
			}
		}
		if werr == nil {
			list = list.withFaces(wf, !summary)
		}
		if summary {
			reply(w, list.Summary(), err)
			return
		}
		reply(w, list, err)
	})
	// One ingestion, for its modal: its status with logs and runs, and its
	// events, newest page first (?before=<id>&limit=<n> for older ones).
	mux.HandleFunc("GET /v1/projects/{id}/ingestions/{name}", func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("id")
		if _, err := s.Project(project); err != nil {
			reply(w, nil, err)
			return
		}
		before, _ := strconv.Atoi(r.URL.Query().Get("before"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		f, err := s.Ingestions(project)
		if err != nil {
			reply(w, nil, err)
			return
		}
		wf, watcherErr := s.Watchers(project)
		if watcherErr == nil {
			f = f.Declared(project, wf).WithRetired(project, wf, f)
		}
		d, err := f.Detail(r.PathValue("name"), before, limit)
		if err == nil && watcherErr == nil {
			faces := (IngestionFeed{Ingestions: []ingestion.Status{d.Status}}).List().WithFaces(wf).Faces
			if face, ok := faces[d.Status.Name]; ok {
				d.Face = &face
			}
		}
		if b, e := s.WatcherBook(project); e == nil && err == nil {
			d = d.WithLedger(b)
		}
		reply(w, d, err)
	})
	mux.HandleFunc("POST /v1/projects/{id}/ingestions/{name}/{action}", func(w http.ResponseWriter, r *http.Request) {
		project := r.PathValue("id")
		if _, err := s.Project(project); err != nil {
			reply(w, nil, err)
			return
		}
		// FEN-456: Stop, from a trigger's detail page, retires it at once.
		if r.PathValue("action") == "stop" {
			var body struct{ Author string }
			if decode(w, r, &body) {
				err := s.StopWatcher(project, r.PathValue("name"), body.Author)
				reply(w, map[string]bool{"stopped": err == nil}, err)
			}
			return
		}
		err := s.RequestIngestion(project, r.PathValue("name"), r.PathValue("action"))
		reply(w, map[string]bool{"queued": err == nil}, err)
	})
	mux.HandleFunc("GET /v1/running", func(w http.ResponseWriter, r *http.Request) {
		running, err := s.Running()
		reply(w, running, err)
	})
	return &boardHandler{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		if r.Method != http.MethodHead && acceptsGzip(r.Header) {
			compressed := &compressedResponse{ResponseWriter: w}
			defer compressed.close()
			w = compressed
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Only the resident socket's in-memory client calls this; refuse
		// anything that looks like a browser.
		if r.Header.Get("Origin") != "" || (r.Host != "board.fennec" && r.Host != "") {
			http.Error(w, "board access denied", http.StatusForbidden)
			return
		}
		if err := s.Recover(); err != nil {
			writeError(w, err)
			return
		}
		if r.URL != nil && (r.URL.Path == "/v1/workspaces" || strings.HasPrefix(r.URL.Path, "/v1/workspaces/") || (r.URL.Path == "/v1/skills" && r.URL.Query().Get("workspace") != "" && r.URL.Query().Get("project") == "")) {
			r = r.Clone(r.Context())
			rewritten := NormalizeWorkspacePath(r.URL.RequestURI())
			base, query, _ := strings.Cut(rewritten, "?")
			r.URL.Path = base
			r.URL.RawPath = ""
			r.URL.RawQuery = query
		}
		mux.ServeHTTP(w, r)
	})}
}

func writeError(w http.ResponseWriter, err error) {
	code, message := http.StatusInternalServerError, "board unavailable"
	var choice *ChoiceError
	if errors.As(err, &choice) {
		// FEN-743: say why the model was refused, never "invalid".
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": choice.Reason, "code": ModelRefused})
		return
	}
	if errors.Is(err, ErrKeyTaken) {
		// FEN-960: the app says the key is taken, not "try again".
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"error": "another workspace already uses this key", "code": KeyTaken})
		return
	}
	if errors.Is(err, ErrNameTaken) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		json.NewEncoder(w).Encode(map[string]string{"error": "another workspace already uses this name", "code": NameTaken})
		return
	}
	switch {
	case errors.Is(err, ErrNotFound):
		code, message = http.StatusNotFound, "not found"
	case errors.Is(err, ErrInvalid):
		code, message = http.StatusBadRequest, "invalid"
	case errors.Is(err, ErrConflict):
		code, message = http.StatusConflict, "conflict"
	case errors.Is(err, ErrOwnerRequest):
		code, message = http.StatusConflict, "only requests from a channel can be closed by an agent; report resolved so the owner marks it done"
	case errors.Is(err, ErrFeedbackPending):
		code, message = http.StatusConflict, "a Feedback request needs a release (thread released) and a reply to its feedback authors before resolved"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

// Dial runs HTTP over an in-memory connection. There is no listening TCP port
// and closing or cancelling the resident stream tears its HTTP connection down.
func (s Store) Dial(ctx context.Context) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, server := net.Pipe()
	listener := &oneConn{conn: server, done: make(chan struct{})}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, WriteTimeout: time.Minute, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	srv.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			listener.Close()
		}
	}
	stop := context.AfterFunc(ctx, func() { srv.Close(); server.Close(); client.Close(); listener.Close() })
	go func() { defer stop(); srv.Serve(listener) }()
	return client, nil
}

type oneConn struct {
	mu   sync.Mutex
	conn net.Conn
	done chan struct{}
	once sync.Once
}

func (l *oneConn) Accept() (net.Conn, error) {
	l.mu.Lock()
	conn := l.conn
	l.conn = nil
	l.mu.Unlock()
	if conn != nil {
		return conn, nil
	}
	<-l.done
	return nil, io.EOF
}

func (l *oneConn) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *oneConn) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "board" }

// ModelRefused is the error code of a refused agent and model choice.
const ModelRefused = "unsupported_model"

// KeyTaken is the error code of a project key another project, live or
// deleted, already has (ErrKeyTaken).
const KeyTaken = "key_taken"

// AgentModels lists the agents requests can ask for on this computer, with
// their models and efforts (FEN-145). The program sets it; the board has no
// access to agent configuration of its own.
var AgentModels func(ctx context.Context, home string) any

// Skills lists the skills an agent can load on this computer, with the
// project's own when it has a checkout here (FEN-260). The program sets it.
var Skills func(ctx context.Context, home, agent string, p Project) any

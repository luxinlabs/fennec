package owner

import (
	"context"
	"time"

	"fennec/internal/board"
	"fennec/internal/ingestion"
)

// Board is everything the owner agent reads from and does on the board:
// the data and actions the thread service exposes to it (FEN-443). The
// owner agent sees the board only through this; the thread service's own
// scheduling (jobs, sessions, executors, patrols) stays out of reach.
// board.Store is the implementation; a test can stand in a fake.
//
// Adding a board call to the owner agent means adding its method here.
type Board interface {
	ChannelBoard
	ThreadBoard
	IngestionBoard
	WatcherBoard
	KnowledgeBoard
	UsageBoard
	ModelBoard
}

// ChannelBoard is the project's main channel: the messages the person and
// the owner agent exchange, the thread events posted into it, and its
// history records.
type ChannelBoard interface {
	// MainProjects lists the projects with a channel.
	MainProjects() ([]string, error)
	MainProjectsDir() string
	MainDir(project string) string
	// MainWorkDir is where the channel's history files are provisioned.
	MainWorkDir(project string) string
	Main(project string) (board.MainChannel, error)
	NeedsYouContext(project string, now time.Time) (string, error)
	NeedsYouContextIn(project string, channel board.MainChannel, now time.Time) (string, error)
	// ChangeStamp changes on every board write, from any process.
	ChangeStamp() string
	// NoteMainEvents posts the thread events (run ends, questions) that
	// happened since the last look into the channel.
	NoteMainEvents(project string) (int, error)
	TakeMainThrough(project string, id int, working bool) ([]board.MainMessage, error)
	ReleaseMain(project string, handled, through int) error
	SetMainWorking(project string, working bool) error
	SetMainModelAvailable(project string) error
	PostMain(project, author, body string, agent bool) (board.MainMessage, error)
	PostMainReply(project string, r board.MainReply) (board.MainMessage, error)
	MainAttachment(project, id string) (board.Attachment, error)
	MainOrigin(project string, ids []int) (*board.Origin, error)
	ProvisionMainHistory(project, dir string) (board.Provisioned, error)
	// ExternalHistoryDir holds the outside channels' day files, and
	// RecordExternal adds to them (FEN-795): the replies the owner agent
	// sends there.
	ExternalHistoryDir(project string) string
	RecordExternal(project string, msgs ...board.ExternalMessage) (int, error)

	// Upkeep when the owner agent starts.
	MigrateMain() (string, error)
	ImportMainArchive(project string) error
	LinkMainReviews(project string) (int, error)
	AnchorMainItems(project string) (int, error)
}

// ThreadBoard is the project's threads: what the owner agent looks up, and
// the actions its thread tool takes for the person.
type ThreadBoard interface {
	Projects() ([]board.Project, error)
	Project(id string) (board.Project, error)
	// ProjectStamp changes when the project's threads change.
	ProjectStamp(project string) string
	Find(ref string) (board.Project, int, error)
	FindIn(project, ref string) (board.Project, int, error)
	Requests(project string) ([]board.Summary, error)
	Request(project string, n int) (board.Request, error)
	SearchThreads(project string, q board.ThreadQuery) ([]board.ThreadHit, int, error)

	CreateRequestFrom(project, author, title string, body string, images []board.Attachment, choice board.Choice, origin *board.Origin) (board.Request, error)
	CreateRequestDispatched(project, author, title, body string, images []board.Attachment, origin *board.Origin, asked board.Choice, choose func(board.Project, map[string]board.AgentLoad) string) (board.Request, error)
	// SetRequestTrigger records which trigger opened a thread (#570).
	SetRequestTrigger(project string, n int, trigger string) error
	Change(project string, n int, status string) (board.Request, error)
	Retry(project string, n int) (board.Request, error)
	// Stop stops a running thread's session, then leaves it needs-you,
	// done or retried (FEN-615).
	Stop(project string, n int, by, then string) (board.Request, error)
	FollowUp(project string, n int, author, body string, attachments []board.Attachment) (board.Request, error)
	Answer(project string, n int, a board.Answer) (board.Request, error)
	// PostDecision puts a needs-you thread's decision to the person, with
	// Approve / Disagree (FEN-545).
	PostDecision(project string, n int, body string, d board.Decision, seen int) (board.MainMessage, error)
	PostForm(project, question string, form board.MessageForm) (board.MainMessage, error)
	UseFormSecret(project string, message int, field, reference string, number int, session string) (int, error)
	AttachMain(project string, id int, images []board.Attachment) error

	HasAttachment(a board.Attachment) bool
	AttachmentPath(a board.Attachment) string
}

// IngestionBoard is the project's Ingestions feed (Watchers in the UI):
// the stored state the ingestion tool reads, and where it notes what the
// owner agent did. Live control of the ingestions is IngestionControl.
type IngestionBoard interface {
	Ingestions(project string) (board.IngestionFeed, error)
	AddIngestionEvent(project string, e board.IngestionEvent) (board.IngestionEvent, error)
	SetIngestionStatus(project string, st ingestion.Status) error
}

// WatcherBoard is the project's watchers (FEN-441): the ones the owner agent
// declared, the proposal cards the person approves or rejects, and the
// ledger the watcher review keeps (FEN-442).
type WatcherBoard interface {
	Watchers(project string) (board.WatcherFile, error)
	// TriggerDir is a script trigger's folder on the cloud computer (FEN-458).
	TriggerDir(project, name string) string
	ProposeWatcher(project, action string, w board.Watcher, body string, seen int) (board.MainMessage, error)
	UpdateWatcher(project, name string, change func(*board.Watcher)) (board.Watcher, error)
	DecideWatcher(project string, id int, decision, by, reason string) (board.MainMessage, error)

	// The watchers' ledger.
	WatcherBook(project string) (board.WatcherBook, error)
	ChangeLedger(project string, change func(*board.WatcherBook) error) (board.WatcherBook, error)
	LedgerActed(project, watcher string, acted bool) error
	// Demand proposals and daily summaries (FEN-451).
	ChangeDemand(project string, change func(*board.DemandBook) error) (board.DemandBook, error)
	ProposeDemand(project string, idea board.DemandIdea, body string, seen int) (board.MainMessage, error)
	// FEN-471: the work sessions and the weekly agenda card.
	ChangeAgenda(project string, change func(*board.AgendaBook) error) (board.AgendaBook, error)
	FinishAgendaSession(project string, actions []string) error
	// WakeOwner posts a quiet message that wakes the owner agent.
	WakeOwner(project string, w board.OwnerWake, body string) (board.MainMessage, error)
}

// KnowledgeBoard is the project's knowledge, TASTE.md and AGENDA.md
// included: what the knowledge tool reads and edits.
type KnowledgeBoard interface {
	Knowledge(project string) ([]board.Concept, error)
	KnowledgeDoc(project, id string) (board.Concept, string, error)
	KnowledgeChanges(project, id string) ([]board.KnowledgeChange, error)
	EditKnowledge(project string, e board.KnowledgeEdit) (board.Concept, board.KnowledgeChange, error)
	// KnowledgePath is the directory of the project's knowledge notes.
	KnowledgePath(project string) string
}

// UsageBoard is what is left of the subscriptions the agents run on
// (FEN-472), as the local Magpie reads them; cached, so cheap to ask.
type UsageBoard interface {
	SubscriptionUsage(ctx context.Context) board.Usage
}

// ModelBoard is the model order the person sets in Settings and the model
// in use it shows (FEN-650).
type ModelBoard interface {
	ModelOrder() []string
	SetModelInUse(model, why string) error
}

var _ Board = board.Store{}

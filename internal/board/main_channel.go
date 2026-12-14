package board

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fennec/internal/filewatch"
	"fennec/internal/telemetry"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// The main channel (FEN-291) is the person's asynchronous line to Fennec,
// not an agent session. Each message the person posts wakes a fresh owner
// agent on the cloud computer; messages posted while it works interrupt it
// and are handed to it, and it answers in the channel. The channel lives on
// the cloud computer only (like knowledge): it is not replicated, and the
// Mac's daemon forwards /v1/projects/{id}/main to the cloud board.
//
// Since FEN-298 every project has its own channel and owner agent, with its
// own history, and the agent sees only its project's threads.

// MainMessage is one line of the main channel.
type MainMessage struct {
	ClientMessageID string             `json:"client_message_id,omitempty"`
	Trace           telemetry.Trace    `json:"trace,omitempty"`
	Traces          []telemetry.Trace  `json:"traces,omitempty"`
	Previews        []PreviewReference `json:"previews,omitempty"`
	Computer        *ComputerMessage   `json:"computer,omitempty"`
	ID              int                `json:"id"`
	Author          string             `json:"author"`
	// Agent marks a message the owner agent wrote; the others are the
	// person's.
	Agent bool `json:"agent,omitempty"`
	// Notify asks clients to play a notification sound when this owner
	// agent message arrives (FEN-550). False/omitted is silent.
	Notify bool `json:"notify,omitempty"`
	// NotifyRev is the channel's monotonic notify revision when this message
	// was last notified, including an in-place edit that added new items
	// requiring the person's attention (FEN-688).
	NotifyRev int `json:"notify_rev,omitempty"`
	// EditedAt records the last in-place edit of this message (FEN-688).
	EditedAt *time.Time `json:"edited_at,omitempty"`
	// Model is the model an owner agent's message was written on, a
	// Magpie id such as codex/gpt-6-astra (FEN-485).
	Model  string `json:"model,omitempty"`
	Notice string `json:"notice,omitempty"`
	// System marks a thread event (FEN-312, see main_events.go): neither the
	// person's nor the owner agent's. Like a person's message it starts an
	// owner agent; Event says what happened.
	System bool       `json:"system,omitempty"`
	Event  *MainEvent `json:"event,omitempty"`
	// Quiet marks an ingestion's wake-up of the owner agent (FEN-334, see
	// ingestions.go): System too, it starts a run, but clients never see
	// it (Visible); Wake says what it is about.
	Quiet bool `json:"quiet,omitempty"`
	// Hidden marks a superseded message (such as an older review checklist
	// replaced by a fresh one at the bottom, FEN-1139) that is omitted from
	// visible channel reads and reported in MainChannel.Removed so clients
	// drop it if already cached.
	Hidden bool       `json:"hidden,omitempty"`
	Wake   *OwnerWake `json:"wake,omitempty"`
	Body   string     `json:"body"`
	// Attachments are the images the person pasted with the message
	// (FEN-294). Their files are on the cloud computer before the message
	// is: the Mac's daemon uploads them first.
	Attachments []Attachment `json:"attachments,omitempty"`
	At          time.Time    `json:"at"`
	// Reviews are the threads (request numbers) an owner agent's reply asks
	// the person to accept: it reports their "→ review" event (FEN-338).
	// Clients show Mark done for these only, never for a thread the text
	// merely names.
	Reviews []int `json:"reviews,omitempty"`
	// ReplyTo are the ids of the thread events an owner agent's reply
	// answers (FEN-338).
	ReplyTo []int `json:"reply_to,omitempty"`
	// ReviewItems anchor some of Reviews inside Body (FEN-338): a list of
	// threads to accept, one item each, gets each item's Mark done right
	// after that item instead of under the message.
	ReviewItems []ReviewItem `json:"review_items,omitempty"`
	// Quote is the earlier message the person replied to (FEN-366, a
	// quote reply like Grok Bot's): its id and a copy of its start, taken
	// when the reply was posted, so clients can draw the quote and the
	// owner agent can read it even when the original is not loaded.
	Quote *MainQuote `json:"quote,omitempty"`
	// Watchers name the ingestions whose findings alone woke the run that
	// posted this owner agent reply (FEN-410), e.g. ["board-patrol"]:
	// retained for trigger history and feedback attribution.
	Watchers []string `json:"watchers,omitempty"`
	// Proposal makes an owner agent's message a watcher proposal card
	// (FEN-441): Body says why; the person approves or rejects it.
	Proposal *WatcherProposal `json:"proposal,omitempty"`
	Form     *MessageForm     `json:"form,omitempty"`
}

// MainQuote is the message a reply quotes (FEN-366).
type MainQuote struct {
	ID     int    `json:"id"`
	Author string `json:"author"`
	// Agent: the quoted message is the owner agent's.
	Agent bool `json:"agent,omitempty"`
	// Body is the start of the quoted message, at most MainQuoteRunes.
	Body string `json:"body"`
	// Images is how many images the quoted message carries.
	Images int `json:"images,omitempty"`
}

// MainQuoteRunes caps the copy of a quoted message kept with the reply:
// enough for the owner agent to know what is being answered (the whole
// message is in the channel's history), small for clients.
const MainQuoteRunes = 1000

// quoteBody trims and caps quoted text to MainQuoteRunes.
func quoteBody(body string) string {
	body = strings.TrimSpace(body)
	if r := []rune(body); len(r) > MainQuoteRunes {
		body = strings.TrimSpace(string(r[:MainQuoteRunes])) + "…"
	}
	return body
}

// quoteOf copies the start of m for a reply that quotes it.
func quoteOf(m MainMessage) *MainQuote {
	return &MainQuote{ID: m.ID, Author: m.Author, Agent: m.Agent, Body: quoteBody(m.Body), Images: len(m.Attachments)}
}

// ReviewItem is one item of a review list in an owner agent's reply: its
// thread, and the byte offset in Body where the item's text ends (the
// button goes there). Items are in Body order; a client that doesn't know
// them shows the whole Body and Reviews under it.
type ReviewItem struct {
	Number int `json:"number"`
	End    int `json:"end"`
	// Reopen marks a self-accepted summary item (FEN-688): clients show a
	// one-click Reopen button while the thread is resolved instead of Mark done.
	Reopen bool `json:"reopen,omitempty"`
}

// MainChannel is the channel as clients read it.
type MainChannel struct {
	ClientMessages map[string]string        `json:"client_messages,omitempty"`
	SignInNoticed  *bool                    `json:"sign_in_noticed,omitempty"`
	TelemetryID    string                   `json:"telemetry_id,omitempty"`
	Messages       []MainMessage            `json:"messages"`
	NeedsFollowups map[string]NeedsFollowup `json:"needs_followups,omitempty"`
	// Working: an owner agent is handling the channel right now.
	Working bool `json:"working"`
	// Handled is the last person's message an owner agent was given.
	Handled  int  `json:"handled"`
	InFlight *int `json:"in_flight,omitempty"`
	// Next numbers the next message.
	Next int `json:"next"`
	// Revision increments whenever an existing message is edited in place
	// (FEN-688), so WaitMain wakes and clients pick up the updated content.
	Revision int `json:"revision,omitempty"`
	// NotifyRev increments whenever an in-place edit adds a new item that
	// needs the person's attention and requests a notification sound (FEN-688).
	NotifyRev int `json:"notify_rev,omitempty"`
	// Ends is where each thread's latest run ended when events were last
	// noted (request number → runEnd), so each end is posted once (FEN-312).
	// Null until the first look; an empty map after it (so no omitempty).
	Ends map[string]string `json:"ends"`
	// ReviewsLinked: the replies posted before FEN-338 have been linked to
	// the review events they answer (LinkMainReviews), once.
	ReviewsLinked bool `json:"reviews_linked,omitempty"`
	// ItemsAnchored: review-list items dropped before FEN-412 (their thread
	// was already done when the list was posted) have been anchored
	// (AnchorMainItems), once.
	ItemsAnchored bool `json:"items_anchored,omitempty"`
	// Older is set only on a page read (FEN-358, Page): the channel has
	// messages before the first one returned. Never stored.
	Older bool `json:"older,omitempty"`
	// Removed lists IDs of hidden/superseded messages omitted from Messages
	// (FEN-1139) so clients that cached them remove them immediately on merge.
	// Never stored.
	Removed []int `json:"removed,omitempty"`
}

// MainKeep is how many messages the channel keeps.
const MainKeep = 500

// MainMaxBody caps one message.
const MainMaxBody = 16000

// MainDir is where a project's channel and its owner agents' working
// directory live.
func (s Store) MainDir(project string) string {
	return filepath.Join(s.root(), "main", "projects", project)
}

func (s Store) mainPath(project string) string {
	return filepath.Join(s.MainDir(project), "channel.json")
}

// legacyMainPath is the one channel of the whole board before FEN-298.
func (s Store) legacyMainPath() string { return filepath.Join(s.root(), "main", "channel.json") }

func checkMainProject(project string) error {
	if !projectID.MatchString(project) {
		return ErrInvalid
	}
	return nil
}

// mainLock serializes a channel's writers: the board API, the runner and
// the owner agent's tool. It is separate from the board lock, so a busy
// board never delays the channel.
func (s Store) mainLock(project string) (func(), error) {
	dir := s.MainDir(project)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX); err != nil {
		file.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(file.Fd()), syscall.LOCK_UN); file.Close() }, nil
}

// Main reads a project's channel; an empty one before the first message.
func (s Store) Main(project string) (MainChannel, error) {
	entry, err := s.resolveMainEntry(project)
	if err != nil {
		return MainChannel{}, err
	}
	return entry.mainChannel(), nil
}

func (s Store) readMain(project string) (MainChannel, error) {
	entry, err := s.cachedMainEntry(project)
	if err != nil {
		return MainChannel{}, err
	}
	return cloneMainChannel(entry.channel), nil
}

func (s Store) readMainUncached(project string) (MainChannel, error) {
	var c MainChannel
	if err := checkMainProject(project); err != nil {
		return c, err
	}
	err := readJSON(s.mainPath(project), &c)
	if errors.Is(err, ErrNotFound) {
		err = nil
	}
	if err == nil && c.NeedsFollowups == nil {
		if stateErr := readJSON(filepath.Join(s.MainDir(project), "needs-followups.json"), &c.NeedsFollowups); stateErr != nil && !errors.Is(stateErr, ErrNotFound) {
			return c, stateErr
		}
	}
	if c.Messages == nil {
		c.Messages = []MainMessage{}
	}
	if c.Next < 1 {
		c.Next = 1
	}
	if err == nil {
		err = s.readComputers(project, &c)
	}
	return c, err
}

func (s Store) changeMain(project string, change func(*MainChannel) error) (MainChannel, error) {
	if err := checkMainProject(project); err != nil {
		return MainChannel{}, err
	}
	unlock, err := s.mainLock(project)
	if err != nil {
		return MainChannel{}, err
	}
	defer unlock()
	c, err := s.readMainUncached(project)
	if err != nil {
		return c, err
	}
	if err = change(&c); err != nil {
		return c, err
	}
	finishAnsweredComputers(&c)
	all := c.Messages
	c.trackNeedsMentions()
	if len(c.Messages) > MainKeep {
		c.Messages = append([]MainMessage(nil), c.Messages[len(c.Messages)-MainKeep:]...)
	}
	if err = s.writeMain(project, &c); err != nil {
		return c, err
	}
	// Every message also goes into its day's record (FEN-310), which keeps
	// what channel.json drops. A failure there never loses the post: the
	// next change, or the runner's start, stores what is missing.
	logArchive(project, s.archiveMessages(project, all))
	notifyChanged()
	return c, nil
}

func (s Store) writeMain(project string, channel *MainChannel) error {
	for _, message := range channel.Messages {
		for _, attachment := range message.Attachments {
			if attachment.Thumbnail == "" {
				continue
			}
			if !attachmentID.MatchString(attachment.ID) {
				return ErrInvalid
			}
			if err := writeJSON(s.thumbnailPath(attachment.ID), attachment.Thumbnail); err != nil {
				return err
			}
		}
	}
	bare := channel.Bare()
	if err := s.writeComputers(project, bare); err != nil {
		return err
	}
	if err := writeJSON(s.mainPath(project), bare); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(s.MainDir(project), "needs-followups.json"), bare.NeedsFollowups); err != nil {
		return err
	}
	invalidateMainCache(s.MainDir(project))
	*channel = bare
	return nil
}

func (s Store) MainForUI(channel MainChannel) MainChannel {
	channel.ClientMessages = nil
	channel = s.mainPreviews(channel)
	for index := range channel.Messages {
		for image := range channel.Messages[index].Attachments {
			attachment := &channel.Messages[index].Attachments[image]
			attachment.Thumbnail = s.RefreshThumbnail(*attachment)
		}
	}
	return channel
}

// PostMain adds a message to a project's channel: the person's (agent
// false), which wakes its owner agent, or the owner agent's answer.
func (s Store) PostMain(project, author, body string, agent bool) (MainMessage, error) {
	return s.PostMainWith(project, author, body, agent, nil)
}

// PostMainWith is PostMain with images (FEN-294). Each must already be on
// this computer; a message may be only images.
func (s Store) PostMainWith(project, author, body string, agent bool, images []Attachment) (MainMessage, error) {
	return s.PostMainQuoting(project, author, body, agent, images, 0)
}

// PostMainQuoting is PostMainWith for a reply that quotes message quote
// (FEN-366; 0 quotes nothing). The quoted message must be in the channel
// and must not be a quiet wake-up.
func (s Store) PostMainQuoting(project, author, body string, agent bool, images []Attachment, quote int) (MainMessage, error) {
	return s.PostMainWithClientID(project, author, body, agent, images, quote, "")
}

func (s Store) PostMainWithClientID(project, author, body string, agent bool, images []Attachment, quote int, clientID string) (MainMessage, error) {
	if len(clientID) > 128 || !utf8.ValidString(clientID) {
		return MainMessage{}, ErrInvalid
	}
	body = strings.TrimSpace(body)
	author = strings.TrimSpace(author)
	if err := checkMainProject(project); err != nil {
		return MainMessage{}, err
	}
	if author == "" {
		author = "you"
		if agent {
			author = "owner"
		}
	}
	var m MainMessage
	replayed := errors.New("message already received")
	digest := sha256.Sum256([]byte(fmt.Sprintf("%t\x00%s", agent, clientID)))
	key := hex.EncodeToString(digest[:])
	_, err := s.changeMain(project, func(c *MainChannel) error {
		if clientID != "" {
			if day, exists := c.ClientMessages[key]; exists {
				for _, existing := range c.Messages {
					if existing.ClientMessageID == clientID && existing.Agent == agent {
						m = existing
						return replayed
					}
				}
				record, err := s.readDay(project, day)
				if err != nil {
					return err
				}
				for _, existing := range record.Messages {
					if existing.ClientMessageID == clientID && existing.Agent == agent {
						m = existing
						return replayed
					}
				}
				return ErrNotFound
			}
		}
		if (body == "" && len(images) == 0) || len(body) > MainMaxBody || !utf8.ValidString(body) || len(author) > 80 {
			return ErrInvalid
		}
		var attachments []Attachment
		if len(images) > 0 {
			valid, err := s.validateAttachments(images)
			if err != nil {
				return err
			}
			attachments = valid
		}
		m = MainMessage{ID: c.Next, ClientMessageID: clientID, Author: author, Agent: agent, Body: body, Attachments: attachments, At: s.now()}
		m.Trace = telemetry.NewTrace(c.TelemetryID)
		c.TelemetryID = m.Trace.ProjectID
		if quote > 0 {
			i := sort.Search(len(c.Messages), func(i int) bool { return c.Messages[i].ID >= quote })
			if i == len(c.Messages) || c.Messages[i].ID != quote || c.Messages[i].Quiet || isHiddenMainMessage(c.Messages[i]) {
				return ErrInvalid
			}
			m.Quote = quoteOf(c.Messages[i])
		}
		c.Next++
		c.Messages = append(c.Messages, m)
		if clientID != "" {
			if c.ClientMessages == nil {
				c.ClientMessages = make(map[string]string)
			}
			c.ClientMessages[key] = dayOf(m)
		}
		return nil
	})
	if err == replayed {
		err = nil
	}
	return m, err
}

// MainHead is what clients poll to tell that a channel has news without
// reading all of it (FEN-312: the desktop's unread dot).
type MainHead struct {
	Next    int  `json:"next"`
	Working bool `json:"working"`
	// Agent is the id of the owner agent's newest message; 0 before one.
	Agent int `json:"agent"`
	// Notify is the id of the owner agent's newest message that requested a
	// notification sound (FEN-550); 0 before one.
	Notify int `json:"notify,omitempty"`
	// NotifyRev is the channel's monotonic notify revision for in-place edits
	// that introduce new actionable items (FEN-688).
	NotifyRev int `json:"notify_rev,omitempty"`
	// Preview is the start of the newest message from the person or the
	// owner agent (not a thread event), markdown as written, for the desktop
	// sidebar's second line (FEN-318), which shows its first line; empty
	// before one.
	Preview string `json:"preview,omitempty"`
	Notice  string `json:"notice,omitempty"`
}

// headPreviewRunes caps Head's Preview: the sidebar shows one line of it.
const headPreviewRunes = 200

// Head summarizes a channel for MainHead.
func (c MainChannel) Head() MainHead {
	c = c.Visible()
	h := MainHead{Next: c.Next, Working: c.Working, NotifyRev: c.NotifyRev}
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if c.Messages[i].Agent {
			if h.Agent == 0 {
				h.Agent = c.Messages[i].ID
			}
			if c.Messages[i].Notify && h.Notify == 0 {
				h.Notify = c.Messages[i].ID
			}
			if h.Agent > 0 && h.Notify > 0 {
				break
			}
		}
	}
	for i := len(c.Messages) - 1; i >= 0; i-- {
		m := c.Messages[i]
		if m.System || strings.TrimSpace(m.Body) == "" {
			continue
		}
		body := []rune(strings.TrimSpace(m.Body))
		if len(body) > headPreviewRunes {
			body = body[:headPreviewRunes]
		}
		h.Preview = string(body)
		if m.Agent && m.Author == "owner" {
			h.Notice = m.Notice
		}
		break
	}
	return h
}

// MainAttachment finds an image posted in a project's channel, for its
// owner agent to pass on to a thread.
func (s Store) MainAttachment(project, id string) (Attachment, error) {
	c, err := s.Main(project)
	if err != nil {
		return Attachment{}, err
	}
	for _, m := range s.mainPreviews(c).Messages {
		for _, a := range m.Attachments {
			if a.ID == id && s.HasAttachment(a) {
				return a, nil
			}
		}
	}
	return Attachment{}, ErrNotFound
}

// MainPending lists the messages no owner agent was given yet: the
// person's, and thread events.
func (c MainChannel) MainPending() []MainMessage {
	var out []MainMessage
	for _, m := range c.Messages {
		if !m.Agent && m.ID > c.Handled {
			out = append(out, m)
		}
	}
	return out
}

// HasPersonMessage reports whether any of messages is the person's (not a
// thread event).
func HasPersonMessage(messages []MainMessage) bool {
	for _, m := range messages {
		if !m.Agent && !m.System {
			return true
		}
	}
	return false
}

// TakeMainThrough is TakeMain for the messages up to and including id: the
// owner agent's runner already read them (FEN-314) and starts on them
// while this write runs; anything posted since stays pending. working
// turns Working on when something is taken; false leaves it as it is
// (FEN-346: thread events handed to a run that already replied).
func (s Store) TakeMainThrough(project string, id int, working bool) ([]MainMessage, error) {
	var taken []MainMessage
	_, err := s.changeMain(project, func(c *MainChannel) error {
		for _, m := range c.MainPending() {
			if m.ID <= id {
				taken = append(taken, m)
			}
		}
		if len(taken) > 0 {
			if c.InFlight == nil {
				previous := c.Handled
				c.InFlight = &previous
			}
			c.Handled = taken[len(taken)-1].ID
			c.Working = c.Working || working
		}
		return nil
	})
	return taken, err
}

// ReleaseMain gives back messages an owner agent couldn't start on (its
// model gateway was unavailable, FEN-314): the ones after handled, up to
// through, are pending again, unless something was handled since.
func (s Store) ReleaseMain(project string, handled, through int) error {
	_, err := s.changeMain(project, func(c *MainChannel) error {
		if c.Handled == through {
			c.Handled = handled
			c.InFlight = nil
		}
		c.Working = false
		return nil
	})
	return err
}

// MainProjectsDir holds every project's channel directory.
func (s Store) MainProjectsDir() string { return filepath.Join(s.root(), "main", "projects") }

// MainChannelFile is the name of a project's channel file in its MainDir.
const MainChannelFile = "channel.json"

// TakeMain hands the pending messages to the owner agent: they
// count as handled, and the channel shows it working.
func (s Store) TakeMain(project string) ([]MainMessage, error) {
	var taken []MainMessage
	_, err := s.changeMain(project, func(c *MainChannel) error {
		taken = c.MainPending()
		if len(taken) > 0 {
			c.Handled = taken[len(taken)-1].ID
			c.Working = true
		}
		return nil
	})
	return taken, err
}

// SetMainWorking records whether an owner agent is running.
func (s Store) SetMainWorking(project string, working bool) error {
	c, err := s.Main(project)
	if err == nil && c.Working == working && (working || c.InFlight == nil) {
		return nil
	}
	_, err = s.changeMain(project, func(c *MainChannel) error {
		c.Working = working
		if !working {
			c.InFlight = nil
		}
		return nil
	})
	return err
}

func (s Store) SetMainModelAvailable(project string) error {
	channel, err := s.Main(project)
	if err != nil {
		return err
	}
	if channel.SignInNoticed != nil && !*channel.SignInNoticed {
		return nil
	}
	_, err = s.changeMain(project, func(channel *MainChannel) error {
		noticed := false
		channel.SignInNoticed = &noticed
		return nil
	})
	return err
}

// mainWatchPoll is the fallback stat interval for WaitMain when kernel
// notifications are unavailable or a watched directory has not been created yet.
const mainWatchPoll = 2 * time.Second

// WaitMain returns the channel once it differs from what since names (its
// Next and Working, as MainStamp prints them), or after wait.
func (s Store) WaitMain(ctx context.Context, project, since string, wait time.Duration) (MainChannel, error) {
	entry, err := s.resolveMainEntry(project)
	if err != nil {
		return MainChannel{}, err
	}
	if entry.stamp != since || wait <= 0 {
		return entry.mainChannel(), nil
	}
	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()
	watchPaths := []string{
		s.mainPath(project),
		filepath.Join(s.MainDir(project), "computers.json"),
		s.MainDir(project),
		filepath.Join(s.root(), "replica-applied.json"),
	}
	changes := filewatch.Watch(watchCtx, watchPaths, mainWatchPoll)
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		signal := changedSignal()
		entry, err = s.resolveMainEntry(project)
		if err != nil {
			return MainChannel{}, err
		}
		if entry.stamp != since {
			return entry.mainChannel(), nil
		}
		select {
		case <-ctx.Done():
			return entry.mainChannel(), nil
		case <-deadline.C:
			return s.Main(project)
		case <-signal:
		case <-changes:
		}
	}
}

// After keeps only the messages newer than id (FEN-322): a client that
// already has the channel up to id asks for the rest. Working and Next stay,
// so the stamp is the whole channel's.
func (c MainChannel) After(id int) MainChannel {
	if id <= 0 {
		return c
	}
	i := sort.Search(len(c.Messages), func(i int) bool { return c.Messages[i].ID > id })
	messages := make([]MainMessage, 0, len(c.Messages)-i)
	for _, message := range c.Messages[:i] {
		if message.Computer != nil || message.Proposal != nil || message.Form != nil || message.EditedAt != nil || isHiddenMainMessage(message) {
			messages = append(messages, message)
		}
	}
	c.Messages = append(messages, c.Messages[i:]...)
	c.Ends = nil
	return c
}

// Bare is c without its images' thumbnails (FEN-376): each attachment keeps
// its ID and size, so a client reserves the image's place, and reads the
// thumbnails it draws separately (MainThumbnails). Inline, they were most
// of a page's bytes (~500 KB of an 864 KB channel), while the desktop draws
// only a grid's tiles from them; a lone image comes from its file.
func (c MainChannel) Bare() MainChannel {
	messages := make([]MainMessage, len(c.Messages))
	copy(messages, c.Messages)
	for i := range messages {
		if len(messages[i].Attachments) == 0 {
			continue
		}
		list := make([]Attachment, len(messages[i].Attachments))
		copy(list, messages[i].Attachments)
		for j := range list {
			list[j].Thumbnail = ""
		}
		messages[i].Attachments = list
	}
	c.Messages = messages
	return c
}

// Headlines is c with each thread event cut to what a channel row draws
// (FEN-665): number, ref, status, title, state, trigger. The bare routes
// send it. An event's Summary is the agent's whole final reply (up to ~5 KB),
// and with Failure, Reason and Question it was about half a page's bytes.
// Neither the Desktop nor iOS reads them from the channel (a row links to the
// thread, which has them), and from the Mac a 30-message page took over 1 s
// on the paced cloud link. The stored channel keeps them for agents.
func (c MainChannel) Headlines() MainChannel {
	messages := make([]MainMessage, len(c.Messages))
	copy(messages, c.Messages)
	for i := range messages {
		event := messages[i].Event
		if event == nil || event.Summary == "" && event.Failure == "" && event.Reason == "" && event.Question == nil && event.Previews == nil {
			continue
		}
		headline := *event
		headline.Summary, headline.Failure, headline.Reason, headline.Question, headline.Previews = "", "", "", nil, nil
		messages[i].Event = &headline
	}
	c.Messages = messages
	return c
}

// MainThumbnailsMax caps how many messages one thumbnail read names.
const MainThumbnailsMax = 50

// MainThumbnails returns the thumbnails of the images of the channel's
// messages ids, by attachment ID (FEN-376), brought up to date like a
// thread's (RefreshThumbnail). Ids the channel no longer has are skipped.
func (s Store) MainThumbnails(project string, ids []int) (map[string]string, error) {
	if len(ids) == 0 || len(ids) > MainThumbnailsMax {
		return nil, ErrInvalid
	}
	c, err := s.Main(project)
	if err != nil {
		return nil, err
	}
	want := map[int]bool{}
	for _, id := range ids {
		want[id] = true
	}
	out := map[string]string{}
	for _, m := range c.Messages {
		if !want[m.ID] {
			continue
		}
		m = s.mainPreviews(MainChannel{Messages: []MainMessage{m}}).Messages[0]
		for _, a := range m.Attachments {
			if !a.IsImage() {
				continue
			}
			if _, done := out[a.ID]; !done {
				out[a.ID] = s.RefreshThumbnail(a)
			}
		}
	}
	return out, nil
}

// MainPageMax caps a page read (FEN-358).
const MainPageMax = 200

// Page keeps only the newest limit messages older than before (FEN-358):
// a client opening the channel reads the last page (before 0), then each
// earlier page as the person scrolls up, instead of the whole history.
// Older says whether anything is left before the page. Working, Handled
// and Next stay, so the stamp is the whole channel's and the client's
// delta reads (After) go on from the page's newest message.
func (c MainChannel) Page(before, limit int) MainChannel {
	limit = max(1, min(limit, MainPageMax))
	end := len(c.Messages)
	if before > 0 {
		end = sort.Search(len(c.Messages), func(i int) bool { return c.Messages[i].ID >= before })
	}
	start := max(0, end-limit)
	c.Messages = append([]MainMessage{}, c.Messages[start:end]...)
	c.Older = start > 0
	c.Ends = nil
	return c
}

// Stamp names the channel's state for WaitMain.
func (c MainChannel) Stamp() string {
	w := "0"
	if c.Working {
		w = "1"
	}
	if c.Revision > 0 {
		return strconv.Itoa(c.Next) + "-" + w + "-" + strconv.Itoa(c.Revision)
	}
	return strconv.Itoa(c.Next) + "-" + w
}

// MainProjects lists the projects that have a channel.
func (s Store) MainProjects() ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(s.root(), "main", "projects"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && projectID.MatchString(e.Name()) {
			if _, err := os.Stat(s.mainPath(e.Name())); err == nil {
				out = append(out, e.Name())
			}
		}
	}
	return out, err
}

// MainChanged is closed by the next change this process makes to the board
// or a channel. Writes from other processes are not signalled; poll too.
func MainChanged() <-chan struct{} { return changedSignal() }

// MigrateMain moves the board-wide channel of before FEN-298 into the
// project it talked about most (by thread references), else the first one,
// unless that project already has a channel. It reports the project.
func (s Store) MigrateMain() (string, error) {
	var c MainChannel
	if err := readJSON(s.legacyMainPath(), &c); err != nil {
		if errors.Is(err, ErrNotFound) {
			err = nil
		}
		return "", err
	}
	projects, err := s.Projects()
	if err != nil || len(projects) == 0 {
		return "", err
	}
	best, most := projects[0], -1
	for _, p := range projects {
		n := 0
		for _, m := range c.Messages {
			n += strings.Count(m.Body, p.Key+"-")
		}
		if n > most {
			best, most = p, n
		}
	}
	unlock, err := s.mainLock(best.ID)
	if err != nil {
		return "", err
	}
	defer unlock()
	if _, err := os.Stat(s.mainPath(best.ID)); err == nil {
		return "", nil
	}
	c.Working = false
	if err := s.writeMain(best.ID, &c); err != nil {
		return "", err
	}
	if err := os.Rename(s.legacyMainPath(), s.legacyMainPath()+".migrated"); err != nil {
		return "", err
	}
	notifyChanged()
	return best.ID, nil
}

// MaxHeadsWait caps how long WaitMainHeads holds its answer.
const MaxHeadsWait = 20 * time.Second

// MainHeads is every project's channel head, and a stamp naming them.
type MainHeads struct {
	Stamp string              `json:"stamp"`
	Heads map[string]MainHead `json:"heads"`
}

type projectHeadCache struct {
	key                   fileKey
	head                  MainHead
	hasPendingInteractive bool
	ok                    bool
}

func (s Store) mainHeadsWatchPaths(projects []string) []string {
	paths := make([]string, 0, 2+len(projects)*2)
	paths = append(paths,
		filepath.Join(s.root(), "replica-applied.json"),
		s.MainProjectsDir(),
	)
	for _, id := range projects {
		paths = append(paths, s.mainPath(id), s.MainDir(id))
	}
	return paths
}

// WaitMainHeads returns every project's channel head as soon as they differ
// from since (a stamp it returned), or after wait. It caches each project's
// head by channel file identity so changing one project re-reads only that
// project, and sleeps on filewatch until a file changes.
func (s Store) WaitMainHeads(ctx context.Context, since string, wait time.Duration) (MainHeads, error) {
	projectHeads := map[string]projectHeadCache{}
	var lastHeads MainHeads
	var lastProjects []string
	var lastKey string

	refresh := func() (MainHeads, []string, error) {
		projects, err := s.Projects()
		if err != nil {
			return MainHeads{}, nil, err
		}
		var b strings.Builder
		ids := make([]string, len(projects))
		seen := make(map[string]bool, len(projects))
		recompute := lastHeads.Heads == nil || len(projects) != len(lastProjects)
		for i, p := range projects {
			ids[i] = p.ID
			seen[p.ID] = true
			if !recompute && lastProjects[i] != p.ID {
				recompute = true
			}
			key, _ := statKeyOrZero(s.mainPath(p.ID))
			fmt.Fprintf(&b, "%s:%d:%d:%d;", p.ID, key.size, key.mtime, key.inode)
			cached, ok := projectHeads[p.ID]
			if !ok || cached.key != key || cached.hasPendingInteractive {
				head, pending, err := s.mainHead(p.ID)
				next := projectHeadCache{key: key, head: head, hasPendingInteractive: pending, ok: err == nil}
				if !ok || cached.ok != next.ok || cached.head != next.head {
					recompute = true
				}
				projectHeads[p.ID] = next
			}
		}
		for id := range projectHeads {
			if !seen[id] {
				delete(projectHeads, id)
				recompute = true
			}
		}
		files := b.String()
		if recompute || files != lastKey {
			lastKey = files
			lastProjects = ids
			heads := MainHeads{Heads: make(map[string]MainHead, len(projects))}
			for _, p := range projects {
				if cached := projectHeads[p.ID]; cached.ok {
					heads.Heads[p.ID] = cached.head
				}
			}
			data, _ := json.Marshal(heads.Heads)
			sum := sha256.Sum256(data)
			heads.Stamp = hex.EncodeToString(sum[:12])
			lastHeads = heads
		}
		return lastHeads, ids, nil
	}

	heads, ids, err := refresh()
	if err != nil {
		return MainHeads{}, err
	}
	if heads.Stamp != since || wait <= 0 {
		return heads, nil
	}

	var cancelWatch context.CancelFunc
	var changes <-chan struct{}
	var watchedIDs []string
	armWatch := func(nextIDs []string) {
		if cancelWatch != nil && slices.Equal(watchedIDs, nextIDs) {
			return
		}
		if cancelWatch != nil {
			cancelWatch()
		}
		var watchCtx context.Context
		watchCtx, cancelWatch = context.WithCancel(ctx)
		watchedIDs = slices.Clone(nextIDs)
		changes = filewatch.Watch(watchCtx, s.mainHeadsWatchPaths(watchedIDs), headsWatchPoll)
	}
	armWatch(ids)
	defer func() {
		if cancelWatch != nil {
			cancelWatch()
		}
	}()

	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		signal := changedSignal()
		heads, ids, err = refresh()
		if err != nil {
			return MainHeads{}, err
		}
		if heads.Stamp != since {
			return heads, nil
		}
		armWatch(ids)
		select {
		case <-ctx.Done():
			return heads, nil
		case <-deadline.C:
			if next, _, err := refresh(); err == nil {
				return next, nil
			}
			return heads, nil
		case <-signal:
		case <-changes:
		}
	}
}

// headsPoll is the legacy poll bound referenced by wake-latency tests;
// headsWatchPoll is the fallback stat interval when OS watchers are unavailable.
const (
	headsPoll      = 500 * time.Millisecond
	headsWatchPoll = 2 * time.Second
)

package board

import (
	"errors"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// A project's channel record (channel.json) keeps only its last MainKeep
// messages, which is what clients load. The board also keeps every message,
// grouped by UTC day, as records in the channel's directory (FEN-310):
//
//	~/.fen/board/main/projects/<project>/messages/2026-12-01.json
//
// These records are the source of truth for the channel's history. They
// are written with channel.json, under the channel's lock, by every change
// to the channel (posts by the person, the owner agent and thread events).
//
// An owner agent reads the history as plain text: when it starts, and when
// new messages are handed to it, ProvisionMainHistory renders the records
// into one file per day (YYYY-MM-DD, no extension) in its working
// directory. Those days are the person's (FEN-473): a file holds the
// messages of one date in the project's time zone, gathered from the UTC
// records it overlaps, so the records never need migrating when the zone
// changes. Those files are a disposable copy: only days whose record
// changed are rendered again, and nothing ever reads them back.

// MainArchiveDir is where a project's daily message records are.
func (s Store) MainArchiveDir(project string) string {
	return filepath.Join(s.MainDir(project), "messages")
}

// MainWorkDir is the owner agents' working directory, where the history
// is provisioned.
func (s Store) MainWorkDir(project string) string {
	return filepath.Join(s.MainDir(project), "work")
}

// MainHistoryFile names the provisioned text file of a day in the person's
// time zone ("2026-12-01"): the day itself, with no extension (the person
// asked).
func MainHistoryFile(day string) string { return day }

var historyDay = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// mainDay is one day's record.
type mainDay struct {
	Messages []MainMessage `json:"messages"`
}

func dayOf(m MainMessage) string { return m.At.UTC().Format("2006-01-02") }

// archiveDays lists the days that have a record, oldest first.
func (s Store) archiveDays(project string) ([]string, error) {
	entries, err := os.ReadDir(s.MainArchiveDir(project))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var days []string
	for _, e := range entries {
		if day, ok := strings.CutSuffix(e.Name(), ".json"); ok && historyDay.MatchString(day) && e.Type().IsRegular() {
			days = append(days, day)
		}
	}
	sort.Strings(days)
	return days, err
}

func (s Store) readDay(project, day string) (mainDay, error) {
	var d mainDay
	err := readJSON(filepath.Join(s.MainArchiveDir(project), day+".json"), &d)
	if errors.Is(err, ErrNotFound) {
		err = nil
	}
	return d, err
}

// archiveMessages stores the messages the records lack: those newer than
// the newest record's last one. Storing is by id, so doing it again (after
// a crash between channel.json and here) never stores a message twice, and
// each message is in the record of its own day only. The caller holds the
// channel's lock; messages are the channel's before trimming.
func (s Store) archiveMessages(project string, messages []MainMessage) error {
	if len(messages) == 0 {
		return nil
	}
	days, err := s.archiveDays(project)
	if err != nil {
		return err
	}
	newest := 0
	// FEN-600: the newest record is read once; a post used to parse it
	// twice (here and to append to it), and today's record grows to a few
	// MB, so a send took longer as the day went on.
	read := map[string]mainDay{}
	if len(days) > 0 {
		last := days[len(days)-1]
		d, err := s.readDay(project, last)
		if err != nil {
			return err
		}
		for _, m := range d.Messages {
			newest = max(newest, m.ID)
		}
		read[last] = d
	}
	var add []MainMessage
	for _, m := range messages {
		if m.ID > newest {
			add = append(add, m)
		}
	}
	return s.upsertArchiveRead(project, add, read)
}

// upsertArchive writes messages into their days' records, replacing the
// ones with the same id.
func (s Store) upsertArchive(project string, messages []MainMessage) error {
	return s.upsertArchiveRead(project, messages, nil)
}

// upsertArchiveRead is upsertArchive with some days' records already read.
func (s Store) upsertArchiveRead(project string, messages []MainMessage, read map[string]mainDay) error {
	byDay := map[string][]MainMessage{}
	for _, m := range messages {
		byDay[dayOf(m)] = append(byDay[dayOf(m)], m)
	}
	for day, add := range byDay {
		d, ok := read[day]
		if !ok {
			var err error
			if d, err = s.readDay(project, day); err != nil {
				return err
			}
		}
		have := map[int]int{}
		for i, m := range d.Messages {
			have[m.ID] = i
		}
		for _, m := range add {
			if i, ok := have[m.ID]; ok {
				d.Messages[i] = m
			} else {
				d.Messages = append(d.Messages, m)
			}
		}
		sort.SliceStable(d.Messages, func(i, j int) bool { return d.Messages[i].ID < d.Messages[j].ID })
		if err := writeJSON(filepath.Join(s.MainArchiveDir(project), day+".json"), d); err != nil {
			return err
		}
	}
	return nil
}

// MainHistory reads a day's messages from the records.
func (s Store) MainHistory(project, day string) ([]MainMessage, error) {
	if err := checkMainProject(project); err != nil {
		return nil, err
	}
	if !historyDay.MatchString(day) {
		return nil, ErrInvalid
	}
	d, err := s.readDay(project, day)
	return withoutAgendaEvents(d.Messages), err
}

// ImportMainArchive fills the records from channel.json: the channels of
// before the records, and anything a failed write left out. The runner
// calls it at start. The text files 19e46ec/24ab773 kept in channel/ held
// nothing the channel did not (no channel had dropped a message yet), so
// they are removed once the channel still starts at its first message;
// otherwise they are kept and logged, for a person to look at.
func (s Store) ImportMainArchive(project string) error {
	if err := checkMainProject(project); err != nil {
		return err
	}
	unlock, err := s.mainLock(project)
	if err != nil {
		return err
	}
	defer unlock()
	c, err := s.readMain(project)
	if err != nil {
		return err
	}
	if err := s.archiveMessages(project, c.Messages); err != nil {
		return err
	}
	legacy := filepath.Join(s.MainDir(project), "channel")
	if _, err := os.Stat(legacy); err == nil {
		if len(c.Messages) == 0 || c.Messages[0].ID == 1 {
			return os.RemoveAll(legacy)
		}
		log.Printf("main channel %s: kept %s: the channel no longer has its first messages", project, legacy)
	}
	return nil
}

// FormatMainMessage writes a message the way the owner agent reads it, in
// its prompt and in the history files; who names the author, and the time
// is in loc, the person's time zone (FEN-469).
func FormatMainMessage(b *strings.Builder, m MainMessage, who string, loc *time.Location) {
	fmt.Fprintf(b, "[%s] %s:\n", LocalTime(m.At, loc, "2006-01-02 15:04"), who)
	// FEN-366 / FEN-728: a quote reply says what it answers, and quotes it.
	if q := m.Quote; q != nil {
		if q.ID > 0 {
			quoted := q.Author
			if q.Agent {
				quoted = "the owner agent"
			}
			fmt.Fprintf(b, "(Replying to message #%d by %s:)\n", q.ID, quoted)
		} else {
			b.WriteString("(Quoting:)\n")
		}
		if q.Body != "" {
			for _, line := range strings.Split(q.Body, "\n") {
				b.WriteString(strings.TrimRight("> "+line, " ") + "\n")
			}
		}
		if q.Images > 0 {
			fmt.Fprintf(b, "> [%d image(s)]\n", q.Images)
		}
	}
	b.WriteString(m.Body + "\n")
	if m.Computer != nil {
		fmt.Fprintf(b, "[computer screen: %s; entry.computer_message=%d; attach the login confirmation to this screen, do not refer the person to another message]\n", m.Computer.State, m.ID)
	}
	if p := m.Proposal; p != nil && p.Demand != nil {
		refs := make([]string, 0, len(p.Demand.Evidence))
		for _, e := range p.Demand.Evidence {
			refs = append(refs, e.Ref)
		}
		outcome := proposalOutcome(p)
		if p.Demand.Thread > 0 {
			outcome += fmt.Sprintf(", filed #%d", p.Demand.Thread)
		}
		fmt.Fprintf(b, "[proposal: a thread %q (%s), from %s — %s]\n", p.Demand.Title, p.Demand.Key, strings.Join(refs, ", "), outcome)
	} else if p != nil && p.Decision != nil {
		outcome := proposalOutcome(p)
		if p.State == ProposalClosed {
			outcome = "no longer waiting; nothing sent"
		}
		if p.Decision.IsAction() {
			fmt.Fprintf(b, "[action request for %s, I did it sends: %q — %s]\n", p.Decision.Ref, oneLine(decisionReply(*p.Decision), 200), outcome)
		} else {
			fmt.Fprintf(b, "[decision for %s, Approve sends: %q — %s]\n", p.Decision.Ref, oneLine(decisionReply(*p.Decision), 200), outcome)
		}
	} else if p != nil {
		fmt.Fprintf(b, "[watcher proposal: %s %q (%s), every %s, retires %s — %s]\n", p.Action, p.Watcher.Name, p.Watcher.WatchLine(), p.Watcher.Every, p.Watcher.RetireLine(loc), proposalOutcome(p))
	}
	for _, a := range m.Attachments {
		fmt.Fprintf(b, "[image %s, %d×%d]\n", a.ID, a.Width, a.Height)
	}
	b.WriteString("\n")
}

// historyAuthor is how a message's author shows in the history files.
func historyAuthor(m MainMessage) string {
	switch {
	case m.Agent:
		return "owner agent"
	case m.Quiet && m.Event != nil:
		return "system (routine thread event, not shown to the person)"
	case m.Quiet:
		return "system (ingestion finding, not shown to the person)"
	case m.System:
		return "system"
	}
	return m.Author
}

// Provisioned reports what ProvisionMainHistory did.
type Provisioned struct {
	Days, Written, Removed int
	Took                   time.Duration
}

// provisionedName is the manifest ProvisionMainHistory keeps in dir: for
// each local day, the size and modification time of the UTC records it was
// rendered from and of its file.
const provisionedName = ".provisioned"

type stamp struct {
	Size  int64 `json:"size"`
	MTime int64 `json:"mtime"`
}

func stampOf(info os.FileInfo) stamp { return stamp{info.Size(), info.ModTime().UnixNano()} }

type provisionedDay struct {
	// Sources are the UTC records the day overlaps, by their day.
	Sources map[string]stamp `json:"sources"`
	File    stamp            `json:"file"`
	// Empty: none of the sources' messages fall on the day, so it has no
	// file (a UTC record's edge can touch a local day without a message).
	Empty bool `json:"empty,omitempty"`
	// Zone is the time zone the file's times are in (FEN-469): a day is
	// rendered again when the person's changes.
	Zone string `json:"zone,omitempty"`
}

// ProvisionMainHistory renders a project's records into dir as one text
// file per day. A day is rendered again only when its record or its file
// differs from what the manifest noted (a record's mtime alone is not
// enough: two writes within one clock tick share it, so its size counts
// too); files of days with no record, and anything else in dir, are
// removed, so dir holds exactly the records' days. It reads the records
// without the channel's lock: they are replaced whole, never in place.
func (s Store) ProvisionMainHistory(project, dir string) (Provisioned, error) {
	start := time.Now()
	var p Provisioned
	if err := checkMainProject(project); err != nil {
		return p, err
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return p, err
	}
	days, err := s.archiveDays(project)
	if err != nil {
		return p, err
	}
	loc := time.UTC
	if proj, err := s.Project(project); err == nil {
		loc = proj.Location()
	}
	zone := loc.String()
	// Each UTC record covers [00:00, 24:00) UTC, which falls on two (or,
	// around a DST change, three) dates in loc; hourly samples find them.
	sources := map[string]map[string]stamp{}
	for _, d := range days {
		record, err := os.Stat(filepath.Join(s.MainArchiveDir(project), d+".json"))
		if err != nil {
			return p, err
		}
		midnight, err := time.Parse("2006-01-02", d)
		if err != nil {
			continue
		}
		for h := 0; h <= 24; h++ {
			at := midnight.Add(time.Duration(h) * time.Hour)
			if h == 24 {
				at = at.Add(-time.Nanosecond)
			}
			on := at.In(loc).Format("2006-01-02")
			if sources[on] == nil {
				sources[on] = map[string]stamp{}
			}
			sources[on][d] = stampOf(record)
		}
	}
	local := slices.Sorted(maps.Keys(sources))
	var before map[string]provisionedDay
	if err := readJSON(filepath.Join(dir, provisionedName), &before); err != nil && !errors.Is(err, ErrNotFound) {
		before = nil // a damaged manifest: render every day
	}
	after := map[string]provisionedDay{}
	keep := map[string]bool{provisionedName: true}
	read := map[string][]MainMessage{}
	for _, day := range local {
		name := MainHistoryFile(day)
		target := filepath.Join(dir, name)
		was, ok := before[day]
		ok = ok && was.Zone == zone && maps.Equal(was.Sources, sources[day])
		f, ferr := os.Lstat(target)
		switch {
		case ok && was.Empty && errors.Is(ferr, os.ErrNotExist):
			after[day] = was
			continue
		case ok && !was.Empty && ferr == nil && f.Mode().IsRegular() && was.File == stampOf(f):
			keep[name] = true
			after[day] = was
			continue
		}
		var b strings.Builder
		for _, src := range slices.Sorted(maps.Keys(sources[day])) {
			if _, done := read[src]; !done {
				d, err := s.readDay(project, src)
				if err != nil {
					return p, err
				}
				read[src] = d.Messages
			}
			for _, m := range read[src] {
				if !isHiddenMainMessage(m) && m.At.In(loc).Format("2006-01-02") == day {
					FormatMainMessage(&b, m, historyAuthor(m), loc)
				}
			}
		}
		if b.Len() == 0 {
			after[day] = provisionedDay{Sources: sources[day], Empty: true, Zone: zone}
			continue
		}
		keep[name] = true
		if err := writeText(target, b.String()); err != nil {
			return p, err
		}
		f, err := os.Lstat(target)
		if err != nil {
			return p, err
		}
		after[day] = provisionedDay{Sources: sources[day], File: stampOf(f), Zone: zone}
		p.Written++
	}
	p.Days = len(keep) - 1
	if p.Written > 0 || !maps.EqualFunc(after, before, func(a, b provisionedDay) bool {
		return a.Zone == b.Zone && a.Empty == b.Empty && a.File == b.File && maps.Equal(a.Sources, b.Sources)
	}) {
		if err := writeJSON(filepath.Join(dir, provisionedName), after); err != nil {
			return p, err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return p, err
	}
	for _, e := range entries {
		if !keep[e.Name()] {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
				return p, err
			}
			p.Removed++
		}
	}
	p.Took = time.Since(start)
	return p, nil
}

// writeText replaces path with text whole.
func writeText(path, text string) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.WriteString(text); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	if err = os.Chmod(temp.Name(), 0600); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func logArchive(project string, err error) {
	if err != nil {
		log.Printf("main channel %s: message records: %v", project, err)
	}
}

// proposalOutcome is a proposal card's state, for the history files.
func proposalOutcome(p *WatcherProposal) string {
	switch p.State {
	case ProposalApproved:
		return "approved by " + p.By
	case ProposalRejected:
		if p.Reason != "" {
			return "rejected by " + p.By + ": " + p.Reason
		}
		return "rejected by " + p.By
	case ProposalIgnored:
		return "ignored by " + p.By + " (not approved)"
	case ProposalStarted:
		return "started at once (no approval needed); the person can stop it from the Triggers tab"
	case ProposalStopped:
		if p.Reason != "" {
			return "stopped by " + p.By + ": " + p.Reason
		}
		return "stopped by " + p.By
	case ProposalAuto:
		return "created directly (low risk)"
	case ProposalSuperseded:
		return "replaced by a newer proposal"
	case ProposalClosed:
		return "no longer needed"
	}
	return "waiting for the person"
}

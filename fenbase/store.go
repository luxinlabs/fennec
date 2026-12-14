package fenbase

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fennec/internal/agentservice"
	"fennec/internal/servicescope"
	"fennec/internal/sessionid"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
)

const NominalQuota int64 = 100 << 30

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

func validName(name string) bool { return namePattern.MatchString(name) }

type User struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Admin    bool     `json:"admin"`
	Verifier Verifier `json:"verifier"`
	Epoch    uint64   `json:"epoch"`
}
type Workspace struct {
	ID     string          `json:"id"`
	Name   string          `json:"name"`
	Owner  string          `json:"owner"`
	Grants map[string]bool `json:"grants"`
	Quota  int64           `json:"nominal_quota_bytes"`
}
type Session = agentservice.Session

func (store *Store) LoadSession(ctx context.Context, scope servicescope.Scope, id string) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	session, exists := store.Snapshot().Sessions[id]
	if !exists || session.Owner != scope.User || session.Workspace != scope.Workspace {
		return Session{}, errors.New("session outside service scope")
	}
	return session, nil
}

func (store *Store) UpdateSession(ctx context.Context, scope servicescope.Scope, id string, change func(*Session) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return store.Update(func(state *State) error {
		session, exists := state.Sessions[id]
		if !exists || session.Owner != scope.User || session.Workspace != scope.Workspace {
			return errors.New("session outside service scope")
		}
		origin, err := json.Marshal(session.Origin)
		if err != nil {
			return err
		}
		if err := change(&session); err != nil {
			return err
		}
		if string(origin) != "null" {
			updated, err := json.Marshal(session.Origin)
			if err != nil || string(origin) != string(updated) {
				return errors.New("session origin is immutable")
			}
		}
		if session.ID != id || session.Owner != scope.User || session.Workspace != scope.Workspace {
			return errors.New("session identity is immutable")
		}
		state.Sessions[id] = session
		return nil
	})
}

type AgentPreference struct {
	Location string `json:"location"`
}

type State struct {
	AgentPreferences map[string]map[string]AgentPreference `json:"agent_preferences,omitempty"`
	Machines         map[string]PairedMachine              `json:"machines,omitempty"`
	Jobs             map[string]ExecutionRecord            `json:"jobs,omitempty"`
	Boards           map[string]BoardService               `json:"boards,omitempty"`
	BoardRuns        map[string]BoardRun                   `json:"board_runs,omitempty"`
	Computers        map[string]ComputerSurface            `json:"computers,omitempty"`
	Users            map[string]User                       `json:"users"`
	Workspaces       map[string]Workspace                  `json:"workspaces"`
	Sessions         map[string]Session                    `json:"sessions"`
	Leases           map[string]Lease                      `json:"leases"`
	// DeletedSessions counts deleted sessions so the administrator's
	// cumulative session total survives deletion.
	DeletedSessions uint64 `json:"deleted_sessions,omitempty"`
}
type record struct {
	Version  int             `json:"v"`
	Sequence uint64          `json:"seq"`
	CRC      uint32          `json:"crc32c"`
	Data     json.RawMessage `json:"data"`
}
type Event = agentservice.SessionEvent
type Store struct {
	mu             sync.Mutex
	Directory      string
	state          State
	sequence       uint64
	log            *os.File
	lock           *os.File
	eventSequences map[string]uint64
	eventIndexes   map[string][]int64
}

func OpenStore(directory string) (*Store, error) {
	directory, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	info, err := os.Stat(directory)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("data directory must be private (mode 0700)")
	}
	lock, err := lockDirectory(directory)
	if err != nil {
		return nil, err
	}
	journal, err := os.OpenFile(filepath.Join(directory, "state.log"), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		lock.Close()
		return nil, err
	}
	store := &Store{Directory: directory, state: State{Users: map[string]User{}, Workspaces: map[string]Workspace{}, Sessions: map[string]Session{}, Leases: map[string]Lease{}}, log: journal, lock: lock, eventSequences: map[string]uint64{}}
	// Every record is a full snapshot. Decode each into an empty State:
	// decoding into the previous one merges map keys, so a session, lease or
	// user deleted by a later record came back after a restart.
	sequence, err := replay(journal, func(data []byte) error {
		var next State
		if err := json.Unmarshal(data, &next); err != nil {
			return err
		}
		store.state = next
		return nil
	})
	if err != nil {
		store.Close()
		return nil, err
	}
	if store.state.Users == nil {
		store.state.Users = map[string]User{}
	}
	if store.state.Workspaces == nil {
		store.state.Workspaces = map[string]Workspace{}
	}
	if store.state.Sessions == nil {
		store.state.Sessions = map[string]Session{}
	}
	if store.state.Leases == nil {
		store.state.Leases = map[string]Lease{}
	}
	store.sequence = sequence
	needsRecovery := false
	for _, session := range store.state.Sessions {
		needsRecovery = needsRecovery || session.State == "running" || session.State == "starting"
	}
	if needsRecovery {
		err = store.Update(func(state *State) error {
			for id, session := range state.Sessions {
				if session.State == "running" || session.State == "starting" {
					session.State = "stopped"
					session.Error = "server restarted; start the session to resume"
					state.Sessions[id] = session
				}
			}
			return nil
		})
		if err != nil {
			store.Close()
			return nil, err
		}
	}
	return store, nil
}

func (store *Store) Close() error { store.log.Close(); return store.lock.Close() }

func replay(file *os.File, apply func([]byte) error) (uint64, error) {
	return replayFrom(file, 0, 0, func(data []byte, _ int64) error { return apply(data) })
}

func replayFrom(file *os.File, offset int64, sequence uint64, apply func([]byte, int64) error) (uint64, error) {
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return 0, err
	}
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadBytes('\n')
		if err == io.EOF {
			if len(line) > 0 {
				if err = file.Truncate(offset); err != nil {
					return sequence, err
				}
				if err = file.Sync(); err != nil {
					return sequence, err
				}
			}
			return sequence, nil
		}
		if err != nil {
			return sequence, err
		}
		var entry record
		if json.Unmarshal(line, &entry) != nil || entry.Version != 1 || entry.Sequence != sequence+1 || crc32.Checksum(entry.Data, crc32.MakeTable(crc32.Castagnoli)) != entry.CRC {
			return sequence, fmt.Errorf("corrupt journal at byte %d", offset)
		}
		if err = apply(entry.Data, offset); err != nil {
			return sequence, err
		}
		sequence = entry.Sequence
		offset += int64(len(line))
	}
}

func appendRecord(file *os.File, sequence uint64, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	line, err := json.Marshal(record{1, sequence, crc32.Checksum(data, crc32.MakeTable(crc32.Castagnoli)), data})
	if err != nil {
		return err
	}
	line = append(line, '\n')
	before, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	written, err := file.Write(line)
	if err == nil && written != len(line) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = file.Sync()
	}
	if err != nil {
		file.Truncate(before)
		file.Sync()
	}
	return err
}

func (store *Store) Update(change func(*State) error) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	encoded, err := json.Marshal(store.state)
	if err != nil {
		return err
	}
	var next State
	if err = json.Unmarshal(encoded, &next); err != nil {
		return err
	}
	if err = change(&next); err != nil {
		return err
	}
	if err = appendRecord(store.log, store.sequence+1, next); err != nil {
		return err
	}
	store.state = next
	store.sequence++
	return nil
}

func (store *Store) Snapshot() State {
	store.mu.Lock()
	defer store.mu.Unlock()
	encoded, _ := json.Marshal(store.state)
	var state State
	json.Unmarshal(encoded, &state)
	return state
}

func (store *Store) AddUser(name, password string, admin bool) error {
	if !validName(name) {
		return errors.New("invalid username")
	}
	verifier, err := NewVerifier(password)
	if err != nil {
		return err
	}
	return store.Update(func(state *State) error {
		for _, user := range state.Users {
			if user.Name == name {
				return errors.New("user already exists")
			}
		}
		id := uuid.NewString()
		state.Users[id] = User{id, name, admin, verifier, 1}
		return nil
	})
}

func workspaceByName(state State, name string) (Workspace, bool) {
	for _, workspace := range state.Workspaces {
		if workspace.Name == name {
			return workspace, true
		}
	}
	return Workspace{}, false
}
func userByName(state State, name string) (User, bool) {
	for _, user := range state.Users {
		if user.Name == name {
			return user, true
		}
	}
	return User{}, false
}
func canAccess(user User, workspace Workspace) bool {
	return user.Admin || workspace.Owner == user.ID || workspace.Grants[user.ID]
}

func (store *Store) CreateWorkspace(user User, name string) (Workspace, error) {
	if !validName(name) {
		return Workspace{}, errors.New("invalid workspace name")
	}
	workspace := Workspace{uuid.NewString(), name, user.ID, map[string]bool{}, NominalQuota}
	err := store.Update(func(state *State) error {
		if _, exists := workspaceByName(*state, name); exists {
			return errors.New("workspace name already exists")
		}
		if err := os.MkdirAll(store.WorkPath(workspace.ID), 0700); err != nil {
			return err
		}
		state.Workspaces[workspace.ID] = workspace
		return nil
	})
	return workspace, err
}

func (store *Store) WorkPath(id string) string {
	return filepath.Join(store.Directory, "workspaces", id, "work")
}
func (store *Store) SessionPath(workspace, id string) string {
	return filepath.Join(store.Directory, "workspaces", workspace, "sessions", id)
}

func (store *Store) AppendEvent(session Session, kind string, value any) (Event, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.appendEvent(session, kind, value)
}

func (store *Store) appendEvent(session Session, kind string, value any) (Event, error) {
	directory := store.SessionPath(session.Workspace, session.ID)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return Event{}, err
	}
	file, err := os.OpenFile(filepath.Join(directory, "trajectory.log"), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return Event{}, err
	}
	defer file.Close()
	index, err := store.eventIndex(session, file)
	if err != nil {
		return Event{}, err
	}
	sequence := uint64(len(index))
	when := time.Now().UTC()
	if projection, ok := value.(agentservice.TurnItem); ok && projection.Item != nil {
		if projection.Item.ID == 0 {
			projection.Item.ID = int64(sequence + 1)
		}
		if projection.Item.Time == 0 {
			projection.Item.Time = when.UnixMilli()
		}
	}
	data, err := json.Marshal(value)
	if err != nil {
		return Event{}, err
	}
	event := Event{Sequence: sequence + 1, Time: when, Kind: kind, Data: data}
	offset, err := file.Seek(0, io.SeekEnd)
	if err != nil {
		return Event{}, err
	}
	err = appendRecord(file, sequence+1, event)
	if err == nil {
		store.eventSequences[session.ID] = sequence + 1
		store.eventIndexes[session.ID] = append(index, offset)
	}
	return event, err
}

func (store *Store) Events(session Session, after uint64, limit int) ([]Event, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	return store.events(session, after, limit)
}

func (store *Store) events(session Session, after uint64, limit int) ([]Event, error) {
	if sequence, cached := store.eventSequences[session.ID]; cached && after >= sequence {
		return []Event{}, nil
	}
	file, err := os.OpenFile(filepath.Join(store.SessionPath(session.Workspace, session.ID), "trajectory.log"), os.O_RDWR, 0600)
	if os.IsNotExist(err) {
		return []Event{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	index, err := store.eventIndex(session, file)
	if err != nil {
		return nil, err
	}
	if after >= uint64(len(index)) {
		return []Event{}, nil
	}
	events := []Event{}
	bytes := 0
	full := errors.New("page full")
	_, err = replayFrom(file, index[after], after, func(data []byte, _ int64) error {
		var event Event
		if err := json.Unmarshal(data, &event); err != nil {
			return err
		}
		if len(events) >= limit || (bytes > 0 && bytes+len(data) >= 4<<20) {
			return full
		}
		events = append(events, event)
		bytes += len(data)
		return nil
	})
	if errors.Is(err, full) {
		err = nil
	}
	return events, err
}

func (store *Store) eventIndex(session Session, file *os.File) ([]int64, error) {
	if index, exists := store.eventIndexes[session.ID]; exists {
		return index, nil
	}
	index := []int64{}
	sequence, err := replayFrom(file, 0, 0, func(data []byte, offset int64) error {
		var event Event
		if json.Unmarshal(data, &event) != nil || event.Sequence != uint64(len(index)+1) {
			return errors.New("invalid session event sequence")
		}
		index = append(index, offset)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if store.eventIndexes == nil {
		store.eventIndexes = map[string][]int64{}
	}
	store.eventIndexes[session.ID] = index
	store.eventSequences[session.ID] = sequence
	return index, nil
}

func (store *Store) SnapshotWorkspaceSessions(workspaceID string) ([]Session, map[string][]byte, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	sessions := []Session{}
	for _, session := range store.state.Sessions {
		if session.Workspace == workspaceID && !session.Spare {
			encoded, err := json.Marshal(session)
			if err != nil {
				return nil, nil, err
			}
			var cloned Session
			if err := json.Unmarshal(encoded, &cloned); err != nil {
				return nil, nil, err
			}
			sessions = append(sessions, cloned)
		}
	}
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].ID < sessions[j].ID })
	trajectories := make(map[string][]byte, len(sessions))
	for _, session := range sessions {
		logPath := filepath.Join(store.SessionPath(workspaceID, session.ID), "trajectory.log")
		data, err := os.ReadFile(logPath)
		if err == nil {
			trajectories[session.ID] = data
		} else if !os.IsNotExist(err) {
			return nil, nil, err
		}
	}
	return sessions, trajectories, nil
}

func (store *Store) ResetSessionCache(sessionID string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	delete(store.eventSequences, sessionID)
	delete(store.eventIndexes, sessionID)
}

func digest(data []byte) string { sum := sha256.Sum256(data); return hex.EncodeToString(sum[:]) }

// newSessionID returns an unused session ID in the format the rest of Fennec
// (previews, session names) accepts. Call it inside Store.Update.
// createdByRequest finds the session one owner's creation request made in a
// workspace. An empty request identifier never matches.
func createdByRequest(state State, workspace, owner, request string) (Session, bool) {
	if request == "" {
		return Session{}, false
	}
	for _, session := range state.Sessions {
		if session.CreateRequest == request && session.Workspace == workspace && session.Owner == owner {
			return session, true
		}
	}
	return Session{}, false
}

func newSessionID(state *State) (string, error) {
	for {
		id, err := sessionid.Random()
		if err != nil {
			return "", err
		}
		if _, taken := state.Sessions[id]; !taken {
			return id, nil
		}
	}
}

package fenbase

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/agentservice"
	"fennec/internal/servicescope"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

var _ agentservice.SessionLifecycle = (*Store)(nil)

var lifecycleMethods = []string{
	"session.archive",
	"session.unarchive",
	"session.delete",
	"session.fork",
	"session.retention",
	"lifecycle.status",
	"retention.run",
}

type LifecycleConfig struct {
	IdleUnloadSeconds    int `json:"idle_unload_seconds,omitempty"`
	MaxActiveHosts       int `json:"max_active_hosts,omitempty"`
	MaxHostMemoryMB      int `json:"max_host_memory_mb,omitempty"`
	ArchiveRetentionDays int `json:"archive_retention_days,omitempty"`
}

func (store *Store) Archive(ctx context.Context, scope servicescope.Scope, id string) error {
	session, err := store.LoadSession(ctx, scope, id)
	if err != nil {
		return err
	}
	if session.State == "archived" {
		return nil
	}
	now := time.Now().UTC()
	if err := store.UpdateSession(ctx, scope, id, func(current *Session) error {
		current.State = "archived"
		current.ArchivedAt = &now
		current.LastActivity = now
		return nil
	}); err != nil {
		return err
	}
	_, err = store.AppendEvent(session, "session.archived", map[string]any{"archived_at": now})
	return err
}

func (store *Store) Unarchive(ctx context.Context, scope servicescope.Scope, id string) error {
	session, err := store.LoadSession(ctx, scope, id)
	if err != nil {
		return err
	}
	if session.State != "archived" {
		return errors.New("session is not archived")
	}
	now := time.Now().UTC()
	if err := store.UpdateSession(ctx, scope, id, func(current *Session) error {
		current.State = "stopped"
		current.ArchivedAt = nil
		current.LastActivity = now
		return nil
	}); err != nil {
		return err
	}
	_, err = store.AppendEvent(session, "session.unarchived", map[string]any{"unarchived_at": now})
	return err
}

func (store *Store) Delete(ctx context.Context, scope servicescope.Scope, id string) error {
	session, err := store.LoadSession(ctx, scope, id)
	if err != nil {
		return err
	}
	if session.State == "running" || session.State == "starting" {
		return errors.New("unload or stop the session before deleting it")
	}
	if err := store.Update(func(state *State) error {
		current, exists := state.Sessions[id]
		if !exists || current.Owner != scope.User || current.Workspace != scope.Workspace {
			return errors.New("session outside service scope")
		}
		delete(state.Sessions, id)
		state.DeletedSessions++
		return nil
	}); err != nil {
		return err
	}
	store.mu.Lock()
	delete(store.eventSequences, id)
	delete(store.eventIndexes, id)
	store.mu.Unlock()
	if err := os.RemoveAll(store.SessionPath(scope.Workspace, id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (store *Store) Fork(ctx context.Context, scope servicescope.Scope, parent Session, boundary uint64, turn string) (Session, error) {
	if err := ctx.Err(); err != nil {
		return Session{}, err
	}
	if parent.Workspace != scope.Workspace {
		return Session{}, errors.New("parent session outside workspace")
	}
	if !agentservice.AdapterCapabilities(parent.Harness).Fork {
		return Session{}, errors.New("adapter does not support session fork")
	}
	store.mu.Lock()
	var copied []Event
	var maxSeq uint64
	var detectedTurn string
	_, err := store.scanSession(parent, func(event Event) error {
		maxSeq = event.Sequence
		if boundary == 0 || event.Sequence <= boundary {
			if event.Kind == "turn.started" || event.Kind == "turn.completed" {
				var item agentservice.TurnItem
				if json.Unmarshal(event.Data, &item) == nil && item.Turn != "" {
					detectedTurn = item.Turn
				}
			}
			copied = append(copied, event)
		}
		return nil
	})
	store.mu.Unlock()
	if err != nil {
		return Session{}, err
	}
	if boundary > maxSeq {
		return Session{}, errors.New("fork sequence is ahead of the parent session log")
	}
	if boundary == 0 {
		boundary = maxSeq
	}
	if turn == "" {
		turn = detectedTurn
	}
	now := time.Now().UTC()
	child := Session{
		Workspace:    scope.Workspace,
		Harness:      parent.Harness,
		Owner:        scope.User,
		State:        "created",
		Created:      now,
		LastActivity: now,
		ParentID:     parent.ID,
		ForkSequence: boundary,
		ForkTurn:     turn,
	}
	if err := store.Update(func(state *State) error {
		if _, exists := state.Sessions[parent.ID]; !exists {
			return errors.New("parent session no longer exists")
		}
		id, err := newSessionID(state)
		if err != nil {
			return err
		}
		child.ID = id
		state.Sessions[child.ID] = child
		return nil
	}); err != nil {
		return Session{}, err
	}
	for _, event := range copied {
		kind := event.Kind
		var value any = event.Data
		if kind == "request.pending" {
			var req agentservice.PendingRequest
			if json.Unmarshal(event.Data, &req) == nil {
				req.State = "expired"
				kind = "request.expired"
				value = req
			}
		}
		if _, err := store.AppendEvent(child, kind, value); err != nil {
			return Session{}, err
		}
	}
	if _, err := store.AppendEvent(child, "session.forked", map[string]any{
		"parent_id":     parent.ID,
		"fork_sequence": boundary,
		"fork_turn":     turn,
	}); err != nil {
		return Session{}, err
	}
	return child, nil
}

func (server *Server) hasPendingOrUncertainJobs(sessionID string) bool {
	server.jobsMu.Lock()
	for _, job := range server.jobs {
		if job.record.Session == sessionID {
			server.jobsMu.Unlock()
			return true
		}
	}
	server.jobsMu.Unlock()
	for _, job := range server.Store.Snapshot().Jobs {
		if job.Session == sessionID && (job.State == "reserved" || job.State == "running" || job.State == "unknown") {
			return true
		}
	}
	return false
}

func (server *Server) archiveSession(connection *peer, session Session, releaseLease bool) (Session, error) {
	service, err := server.service(session.Owner, session.Workspace)
	if err != nil {
		return Session{}, err
	}
	if server.hasPendingOrUncertainJobs(session.ID) {
		return Session{}, errors.New("cannot archive session with active or unreconciled executions")
	}
	server.mu.Lock()
	host := server.hosts[session.ID]
	server.mu.Unlock()
	if host != nil {
		if err := host.Unload(session.ID); err != nil {
			return Session{}, err
		}
		<-host.done
	}
	if err := server.Store.Archive(context.Background(), service.Scope, session.ID); err != nil {
		return Session{}, err
	}
	if releaseLease || !server.workspaceHasActiveSessions(session.Workspace) {
		server.releaseIdleWorkspaceLeases(session.Workspace)
	}
	return server.Store.LoadSession(context.Background(), service.Scope, session.ID)
}

func (server *Server) unarchiveSession(connection *peer, session Session) (Session, error) {
	service, err := server.service(session.Owner, session.Workspace)
	if err != nil {
		return Session{}, err
	}
	if err := server.Store.Unarchive(context.Background(), service.Scope, session.ID); err != nil {
		return Session{}, err
	}
	return server.Store.LoadSession(context.Background(), service.Scope, session.ID)
}

func (server *Server) deleteSession(connection *peer, session Session) error {
	service, err := server.service(session.Owner, session.Workspace)
	if err != nil {
		return err
	}
	server.mu.Lock()
	running := server.hosts[session.ID] != nil
	server.mu.Unlock()
	if running {
		return errors.New("unload or archive the session before deleting it")
	}
	if server.hasPendingOrUncertainJobs(session.ID) {
		return errors.New("cannot delete session with active or unreconciled executions")
	}
	return server.Store.Delete(context.Background(), service.Scope, session.ID)
}

func (server *Server) forkSession(connection *peer, parent Session, boundary uint64, turn string) (Session, error) {
	service, err := server.service(connection.user.ID, parent.Workspace)
	if err != nil {
		return Session{}, err
	}
	return server.Store.Fork(context.Background(), service.Scope, parent, boundary, turn)
}

func (server *Server) workspaceHasActiveSessions(workspaceID string) bool {
	server.mu.Lock()
	for _, host := range server.hosts {
		// A runtime prepared ahead is nobody's session yet.
		if host.session.Workspace == workspaceID && !host.spare.Load() {
			server.mu.Unlock()
			return true
		}
	}
	server.mu.Unlock()
	server.jobsMu.Lock()
	for _, job := range server.jobs {
		if job.record.Workspace == workspaceID {
			server.jobsMu.Unlock()
			return true
		}
	}
	server.jobsMu.Unlock()
	return false
}

func (server *Server) releaseIdleWorkspaceLeases(workspaceID string) {
	if server.workspaceHasActiveSessions(workspaceID) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, lease := range server.Store.Snapshot().Leases {
		if lease.Workspace == workspaceID && lease.State == "ready" && lease.Provider == "connected" {
			_ = server.releaseLease(ctx, lease)
		}
	}
}

func (host *Host) touchActivity() {
	now := time.Now().UTC()
	host.mu.Lock()
	host.lastActive = now
	host.mu.Unlock()
}

func (host *Host) lastActiveTime() time.Time {
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.lastActive.IsZero() {
		return host.session.Created
	}
	return host.lastActive
}

func (host *Host) hasPendingApprovals() bool {
	host.mu.Lock()
	defer host.mu.Unlock()
	for _, approval := range host.approvals {
		if approval.Request.State == "pending" || approval.Request.State == "uncertain" {
			return true
		}
	}
	return false
}

func (server *Server) hostCanEvict(host *Host) bool {
	if host.currentTurn() != "" {
		return false
	}
	if host.hasPendingApprovals() {
		return false
	}
	if server.hasPendingOrUncertainJobs(host.session.ID) {
		return false
	}
	return true
}

func processRSSBytes(pid int) int64 {
	if pid <= 0 {
		return 0
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || pages < 0 {
		return 0
	}
	return pages * int64(os.Getpagesize())
}

func (server *Server) maintainLifecycle(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			server.reconcileLifecycle()
		}
	}
}

func (server *Server) reconcileLifecycle() {
	cfg := server.Config.Lifecycle
	now := time.Now().UTC()

	server.mu.Lock()
	loaded := make([]*Host, 0, len(server.hosts))
	for _, host := range server.hosts {
		loaded = append(loaded, host)
	}
	server.mu.Unlock()

	if cfg.IdleUnloadSeconds > 0 {
		idleCutoff := time.Duration(cfg.IdleUnloadSeconds) * time.Second
		for _, host := range loaded {
			if now.Sub(host.lastActiveTime()) >= idleCutoff && server.hostCanEvict(host) {
				if err := host.Unload(host.session.ID); err == nil {
					_, _ = server.Store.AppendEvent(host.session, "runtime.unloaded", map[string]any{"reason": "idle"})
				}
			}
		}
	}

	if cfg.MaxActiveHosts > 0 || cfg.MaxHostMemoryMB > 0 {
		server.mu.Lock()
		remaining := make([]*Host, 0, len(server.hosts))
		for _, host := range server.hosts {
			remaining = append(remaining, host)
		}
		server.mu.Unlock()

		sort.Slice(remaining, func(i, j int) bool {
			return remaining[i].lastActiveTime().Before(remaining[j].lastActiveTime())
		})

		totalMem := func(hosts []*Host) int64 {
			var sum int64
			for _, h := range hosts {
				if h.command != nil && h.command.Process != nil {
					sum += processRSSBytes(h.command.Process.Pid)
				}
			}
			return sum
		}

		maxMemBytes := int64(cfg.MaxHostMemoryMB) << 20
		for len(remaining) > 0 {
			overCount := cfg.MaxActiveHosts > 0 && len(remaining) > cfg.MaxActiveHosts
			overMem := maxMemBytes > 0 && totalMem(remaining) > maxMemBytes
			if !overCount && !overMem {
				break
			}
			evicted := false
			for idx, host := range remaining {
				if !server.hostCanEvict(host) {
					continue
				}
				if err := host.Unload(host.session.ID); err == nil {
					_, _ = server.Store.AppendEvent(host.session, "runtime.unloaded", map[string]any{"reason": "eviction"})
				}
				remaining = append(remaining[:idx], remaining[idx+1:]...)
				evicted = true
				break
			}
			if !evicted {
				break
			}
		}
	}

	if cfg.ArchiveRetentionDays > 0 {
		_, _ = server.sweepRetention("")
	}
}

func (server *Server) sweepRetention(workspaceID string) ([]string, error) {
	days := server.Config.Lifecycle.ArchiveRetentionDays
	if days <= 0 {
		return []string{}, nil
	}
	cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
	now := time.Now().UTC()
	purged := []string{}
	for _, session := range server.Store.Snapshot().Sessions {
		if workspaceID != "" && session.Workspace != workspaceID {
			continue
		}
		if session.State != "archived" || session.ArchivedAt == nil || session.ArchivedAt.After(cutoff) {
			continue
		}
		if session.RetainUntil != nil && now.Before(*session.RetainUntil) {
			continue
		}
		server.mu.Lock()
		running := server.hosts[session.ID] != nil
		server.mu.Unlock()
		if running || server.hasPendingOrUncertainJobs(session.ID) {
			continue
		}
		service, err := server.service(session.Owner, session.Workspace)
		if err != nil {
			continue
		}
		if err := server.Store.Delete(context.Background(), service.Scope, session.ID); err == nil {
			purged = append(purged, session.ID)
		}
	}
	return purged, nil
}

func (server *Server) lifecycleOperation(connection *peer, workspace Workspace, message Message) (any, error) {
	if _, err := server.authorize(connection, workspace.ID); err != nil {
		return nil, err
	}
	switch message.Type {
	case "lifecycle.status":
		server.mu.Lock()
		hosts := []map[string]any{}
		var totalRSS int64
		for _, host := range server.hosts {
			if host.session.Workspace != workspace.ID {
				continue
			}
			var rss int64
			if host.command != nil && host.command.Process != nil {
				rss = processRSSBytes(host.command.Process.Pid)
			}
			totalRSS += rss
			hosts = append(hosts, map[string]any{
				"session":     host.session.ID,
				"harness":     host.session.Harness,
				"last_active": host.lastActiveTime(),
				"evictable":   server.hostCanEvict(host),
				"rss_bytes":   rss,
			})
		}
		server.mu.Unlock()
		return map[string]any{
			"policy":          server.Config.Lifecycle,
			"loaded_hosts":    hosts,
			"total_rss_bytes": totalRSS,
		}, nil

	case "retention.run":
		if connection.user.ID != workspace.Owner {
			return nil, errors.New("workspace owner required to run retention")
		}
		purged, err := server.sweepRetention(workspace.ID)
		return map[string]any{"purged": purged}, err

	default:
		return nil, errors.New("unknown lifecycle operation")
	}
}

func (store *Store) BackupPath(workspaceID string) string {
	return filepath.Join(store.Directory, "workspaces", workspaceID, "backups")
}

package fenbase

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// AdminStatus is the server administrator's view of one Fenbase instance. The
// admin.status protocol operation (fen admin) and the built-in dashboard's
// /admin/api/status endpoint both return exactly this value from
// Server.AdminStatus, so the two never disagree. Fields that the platform
// cannot measure (for example /proc figures on macOS) are omitted.
type AdminStatus struct {
	GeneratedAt time.Time           `json:"generated_at"`
	Server      AdminServer         `json:"server"`
	Host        AdminHost           `json:"host"`
	Service     AdminProcess        `json:"service"`
	Disk        AdminDisk           `json:"disk"`
	Counts      AdminCounts         `json:"counts"`
	Active      []AdminSession      `json:"active_sessions"`
	Workspaces  []AdminWorkspaceUse `json:"workspaces"`
}

type AdminServer struct {
	Protocol  string    `json:"protocol"`
	PID       int       `json:"pid"`
	StartedAt time.Time `json:"started_at"`
	Uptime    float64   `json:"uptime_seconds"`
	Listen    string    `json:"listen"`
	Data      string    `json:"data_directory"`
	OS        string    `json:"os"`
	Arch      string    `json:"arch"`
}

type AdminHost struct {
	CPUs        int      `json:"cpus"`
	CPUPercent  *float64 `json:"cpu_percent,omitempty"`
	Load1       *float64 `json:"load1,omitempty"`
	MemoryTotal *uint64  `json:"memory_total_bytes,omitempty"`
	MemoryUsed  *uint64  `json:"memory_used_bytes,omitempty"`
}

// AdminProcess sums a process and all of its descendants: for the service that
// is the supervisor plus every confined session host, network helper and
// sidecar it started.
type AdminProcess struct {
	Processes  int      `json:"processes"`
	CPUPercent *float64 `json:"cpu_percent,omitempty"`
	RSS        *uint64  `json:"rss_bytes,omitempty"`
}

type AdminDisk struct {
	Path           string    `json:"path"`
	FilesystemSize uint64    `json:"filesystem_bytes"`
	FilesystemUsed uint64    `json:"filesystem_used_bytes"`
	FilesystemFree uint64    `json:"filesystem_available_bytes"`
	Data           uint64    `json:"data_bytes"`
	Workspaces     uint64    `json:"workspace_files_bytes"`
	Sessions       uint64    `json:"session_state_bytes"`
	MeasuredAt     time.Time `json:"measured_at"`
}

type AdminCounts struct {
	Users           int    `json:"users"`
	Admins          int    `json:"admins"`
	Workspaces      int    `json:"workspaces"`
	SessionsRunning int    `json:"sessions_running"`
	SessionsStored  int    `json:"sessions_stored"`
	SessionsDeleted uint64 `json:"sessions_deleted"`
	SessionsTotal   uint64 `json:"sessions_total"`
	SessionsBytes   uint64 `json:"sessions_bytes"`
	Connections     int    `json:"connections"`
	Workers         int    `json:"workers"`
}

type AdminSession struct {
	ID string `json:"id"`
	// Title is the session's first prompt, cut to one line of at most
	// adminTitleRunes; empty until the session has been sent one.
	Title         string     `json:"title,omitempty"`
	Harness       string     `json:"harness"`
	State         string     `json:"state"`
	Ready         bool       `json:"ready"`
	WorkspaceID   string     `json:"workspace_id"`
	Workspace     string     `json:"workspace"`
	OwnerID       string     `json:"owner_id"`
	Owner         string     `json:"owner"`
	Created       time.Time  `json:"created"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	LastActivity  *time.Time `json:"last_activity,omitempty"`
	PID           int        `json:"pid,omitempty"`
	Processes     int        `json:"processes,omitempty"`
	CPUPercent    *float64   `json:"cpu_percent,omitempty"`
	RSS           *uint64    `json:"rss_bytes,omitempty"`
	StorageBytes  uint64     `json:"storage_bytes"`
	ControlledNow bool       `json:"controlled"`
}

type AdminWorkspaceUse struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Owner    string `json:"owner"`
	Sessions int    `json:"sessions"`
	Running  int    `json:"running"`
	Files    uint64 `json:"files_bytes"`
	State    uint64 `json:"session_state_bytes"`
}

// adminMetrics keeps the previous CPU sample so percentages are deltas
// between two status reads, and caches the data-directory walk.
type adminMetrics struct {
	mu        sync.Mutex
	started   time.Time
	sampledAt time.Time
	hostTotal uint64
	hostIdle  uint64
	ticks     map[int]uint64
	percent   map[int]float64
	hostPct   *float64

	titleMu sync.Mutex
	titles  map[string]string

	diskMu    sync.Mutex
	diskAt    time.Time
	diskUsage dataUsage
}

type dataUsage struct {
	total      uint64
	workspaces map[string]uint64
	sessions   map[string]uint64
	sessionSum map[string]uint64
}

const diskCacheTTL = 15 * time.Second

type procEntry struct {
	ppid  int
	ticks uint64
	rss   uint64
}

func newAdminMetrics() *adminMetrics {
	return &adminMetrics{started: time.Now().UTC(), ticks: map[int]uint64{}, percent: map[int]float64{}, titles: map[string]string{}}
}

func (server *Server) adminState() *adminMetrics {
	server.mu.Lock()
	defer server.mu.Unlock()
	if server.admin == nil {
		server.admin = newAdminMetrics()
	}
	return server.admin
}

// AdminStatus collects the administrator status. Callers must already have
// checked that the requester is a server administrator.
func (server *Server) AdminStatus() AdminStatus {
	metrics := server.adminState()
	state := server.Store.Snapshot()
	now := time.Now().UTC()
	status := AdminStatus{GeneratedAt: now, Active: []AdminSession{}, Workspaces: []AdminWorkspaceUse{}}
	status.Server = AdminServer{Protocol: "fenbase/1", PID: os.Getpid(), StartedAt: metrics.started, Uptime: now.Sub(metrics.started).Seconds(), Listen: server.Config.Listen, Data: server.Store.Directory, OS: runtime.GOOS, Arch: runtime.GOARCH}

	type running struct {
		session    Session
		pid        int
		started    time.Time
		lastActive time.Time
		ready      bool
	}
	// Copy the host pointers under server.mu, then read each host under its
	// own lock, so this never holds both locks at once.
	server.mu.Lock()
	loaded := make(map[string]*Host, len(server.hosts))
	for id, host := range server.hosts {
		loaded[id] = host
	}
	controlled := map[string]bool{}
	for id := range server.controllers {
		controlled[id] = true
	}
	status.Counts.Connections = len(server.peers)
	status.Counts.Workers = len(server.workers)
	server.mu.Unlock()
	hosts := make([]running, 0, len(loaded))
	for id, host := range loaded {
		host.mu.Lock()
		item := running{session: host.session, started: host.started, lastActive: host.lastActive, ready: host.ready}
		host.mu.Unlock()
		if host.command != nil && host.command.Process != nil {
			item.pid = host.command.Process.Pid
		}
		if current, exists := state.Sessions[id]; exists {
			item.session = current
		}
		hosts = append(hosts, item)
	}

	pids := []int{os.Getpid()}
	for _, host := range hosts {
		if host.pid > 0 {
			pids = append(pids, host.pid)
		}
	}
	table := readProcessTable()
	tree := map[int][]int{}
	for pid, entry := range table {
		tree[entry.ppid] = append(tree[entry.ppid], pid)
	}
	cpu, hostPct := metrics.sample(table, now)
	status.Host = hostFigures(hostPct)
	family := func(root int) (int, *float64, *uint64) {
		if table == nil {
			return 0, nil, nil
		}
		if _, exists := table[root]; !exists {
			return 0, nil, nil
		}
		count, percent, rss := 0, 0.0, uint64(0)
		pending := []int{root}
		for len(pending) > 0 {
			pid := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			count++
			rss += table[pid].rss
			percent += cpu[pid]
			pending = append(pending, tree[pid]...)
		}
		percent = roundPercent(percent)
		return count, &percent, &rss
	}
	status.Service.Processes, status.Service.CPUPercent, status.Service.RSS = family(os.Getpid())
	if table == nil {
		status.Service.Processes = 1
		var memory runtime.MemStats
		runtime.ReadMemStats(&memory)
		sys := memory.Sys
		status.Service.RSS = &sys
	}

	usage, measured := metrics.dataUsage(server.Store.Directory, now)
	status.Disk = filesystemFigures(server.Store.Directory)
	status.Disk.Data = usage.total
	status.Disk.MeasuredAt = measured
	for _, bytes := range usage.workspaces {
		status.Disk.Workspaces += bytes
	}
	for _, bytes := range usage.sessions {
		status.Disk.Sessions += bytes
	}

	for _, user := range state.Users {
		status.Counts.Users++
		if user.Admin {
			status.Counts.Admins++
		}
	}
	status.Counts.Workspaces = len(state.Workspaces)
	status.Counts.SessionsStored = len(state.Sessions)
	status.Counts.SessionsDeleted = state.DeletedSessions
	status.Counts.SessionsTotal = uint64(len(state.Sessions)) + state.DeletedSessions
	status.Counts.SessionsBytes = status.Disk.Sessions
	status.Counts.SessionsRunning = len(hosts)

	userName := func(id string) string {
		if user, exists := state.Users[id]; exists {
			return user.Name
		}
		return ""
	}
	for _, host := range hosts {
		session := host.session
		item := AdminSession{ID: session.ID, Title: metrics.title(server.Store, session), Harness: session.Harness, State: session.State, Ready: host.ready, WorkspaceID: session.Workspace, Workspace: state.Workspaces[session.Workspace].Name, OwnerID: session.Owner, Owner: userName(session.Owner), Created: session.Created, PID: host.pid, StorageBytes: usage.sessions[session.ID], ControlledNow: controlled[session.ID]}
		if !host.started.IsZero() {
			started := host.started
			item.StartedAt = &started
		}
		if !host.lastActive.IsZero() {
			last := host.lastActive
			item.LastActivity = &last
		}
		if host.pid > 0 {
			item.Processes, item.CPUPercent, item.RSS = family(host.pid)
		}
		if session.Spare {
			// Prepared ahead for the next launch; shown for what it uses.
			item.State = "standby"
		}
		status.Active = append(status.Active, item)
	}
	sort.Slice(status.Active, func(i, j int) bool {
		left, right := status.Active[i].StartedAt, status.Active[j].StartedAt
		if left == nil || right == nil || left.Equal(*right) {
			return status.Active[i].ID < status.Active[j].ID
		}
		return left.Before(*right)
	})

	perWorkspace := map[string]*AdminWorkspaceUse{}
	for id, workspace := range state.Workspaces {
		perWorkspace[id] = &AdminWorkspaceUse{ID: id, Name: workspace.Name, Owner: userName(workspace.Owner), Files: usage.workspaces[id], State: usage.sessionSum[id]}
	}
	for _, session := range state.Sessions {
		if use := perWorkspace[session.Workspace]; use != nil && !session.Spare {
			use.Sessions++
		}
	}
	for _, host := range hosts {
		if use := perWorkspace[host.session.Workspace]; use != nil {
			use.Running++
		}
	}
	for _, use := range perWorkspace {
		status.Workspaces = append(status.Workspaces, *use)
	}
	sort.Slice(status.Workspaces, func(i, j int) bool { return status.Workspaces[i].Name < status.Workspaces[j].Name })
	return status
}

func roundPercent(value float64) float64 { return float64(int64(value*10+0.5)) / 10 }

// sample returns each process's CPU percentage (100 = one full core) and the
// host's busy percentage since the previous sample. The first read takes a
// short second sample so it never reports a meaningless zero.
func (metrics *adminMetrics) sample(table map[int]procEntry, now time.Time) (map[int]float64, *float64) {
	metrics.mu.Lock()
	defer metrics.mu.Unlock()
	if table == nil {
		return map[int]float64{}, nil
	}
	if metrics.sampledAt.IsZero() || now.Sub(metrics.sampledAt) > time.Minute {
		metrics.record(table, now)
		metrics.mu.Unlock()
		time.Sleep(250 * time.Millisecond)
		metrics.mu.Lock()
		now = time.Now().UTC()
		table = readProcessTable()
		if table == nil {
			return map[int]float64{}, nil
		}
	}
	elapsed := now.Sub(metrics.sampledAt).Seconds()
	if elapsed < 0.2 {
		return metrics.percent, metrics.hostPct
	}
	percent := map[int]float64{}
	for pid, entry := range table {
		if before, exists := metrics.ticks[pid]; exists && entry.ticks >= before {
			percent[pid] = float64(entry.ticks-before) / clockTicks / elapsed * 100
		}
	}
	total, idle, ok := readHostCPU()
	var hostPct *float64
	if ok && total > metrics.hostTotal {
		busy := roundPercent(100 * (1 - float64(idle-metrics.hostIdle)/float64(total-metrics.hostTotal)))
		hostPct = &busy
	}
	metrics.record(table, now)
	metrics.percent = percent
	metrics.hostPct = hostPct
	return percent, hostPct
}

func (metrics *adminMetrics) record(table map[int]procEntry, now time.Time) {
	metrics.ticks = make(map[int]uint64, len(table))
	for pid, entry := range table {
		metrics.ticks[pid] = entry.ticks
	}
	metrics.hostTotal, metrics.hostIdle, _ = readHostCPU()
	metrics.sampledAt = now
}

// clockTicks is USER_HZ, which Linux fixes at 100 for /proc on every
// architecture Fenbase supports.
const clockTicks = 100.0

// readProcessTable reads every process from /proc. It returns nil where /proc
// does not exist (macOS), and the caller omits the figures.
func readProcessTable() map[int]procEntry {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	page := uint64(os.Getpagesize())
	table := map[int]procEntry{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		end := bytes.LastIndexByte(data, ')')
		if end < 0 {
			continue
		}
		fields := strings.Fields(string(data[end+1:]))
		if len(fields) < 22 {
			continue
		}
		ppid, _ := strconv.Atoi(fields[1])
		user, _ := strconv.ParseUint(fields[11], 10, 64)
		system, _ := strconv.ParseUint(fields[12], 10, 64)
		pages, _ := strconv.ParseUint(fields[21], 10, 64)
		table[pid] = procEntry{ppid: ppid, ticks: user + system, rss: pages * page}
	}
	if len(table) == 0 {
		return nil
	}
	return table
}

func readHostCPU() (total, idle uint64, ok bool) {
	file, err := os.Open("/proc/stat")
	if err != nil {
		return 0, 0, false
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		return 0, 0, false
	}
	fields := strings.Fields(scanner.Text())
	if len(fields) < 5 || fields[0] != "cpu" {
		return 0, 0, false
	}
	for index, field := range fields[1:] {
		if index >= 8 {
			break
		}
		value, _ := strconv.ParseUint(field, 10, 64)
		total += value
		if index == 3 || index == 4 {
			idle += value
		}
	}
	return total, idle, true
}

func hostFigures(cpu *float64) AdminHost {
	host := AdminHost{CPUs: runtime.NumCPU(), CPUPercent: cpu}
	if data, err := os.ReadFile("/proc/loadavg"); err == nil {
		if fields := strings.Fields(string(data)); len(fields) > 0 {
			if load, err := strconv.ParseFloat(fields[0], 64); err == nil {
				host.Load1 = &load
			}
		}
	}
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		values := map[string]uint64{}
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				value, _ := strconv.ParseUint(fields[1], 10, 64)
				values[strings.TrimSuffix(fields[0], ":")] = value * 1024
			}
		}
		if total, available := values["MemTotal"], values["MemAvailable"]; total > 0 && available <= total {
			used := total - available
			host.MemoryTotal, host.MemoryUsed = &total, &used
		}
	}
	return host
}

func filesystemFigures(directory string) AdminDisk {
	disk := AdminDisk{Path: directory}
	var stat syscall.Statfs_t
	if syscall.Statfs(directory, &stat) == nil {
		block := uint64(stat.Bsize)
		disk.FilesystemSize = uint64(stat.Blocks) * block
		disk.FilesystemFree = uint64(stat.Bavail) * block
		free := uint64(stat.Bfree) * block
		if disk.FilesystemSize >= free {
			disk.FilesystemUsed = disk.FilesystemSize - free
		}
	}
	return disk
}

// dataUsage walks the data directory at most once per diskCacheTTL. Sizes are
// allocated blocks, like du, so sparse files and journals count what they use.
func (metrics *adminMetrics) dataUsage(directory string, now time.Time) (dataUsage, time.Time) {
	metrics.diskMu.Lock()
	defer metrics.diskMu.Unlock()
	if !metrics.diskAt.IsZero() && now.Sub(metrics.diskAt) < diskCacheTTL {
		return metrics.diskUsage, metrics.diskAt
	}
	usage := dataUsage{workspaces: map[string]uint64{}, sessions: map[string]uint64{}, sessionSum: map[string]uint64{}}
	filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if entry != nil && entry.IsDir() && path != directory {
				return fs.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		size := uint64(info.Size())
		if stat, ok := info.Sys().(*syscall.Stat_t); ok {
			size = uint64(stat.Blocks) * 512
		}
		usage.total += size
		relative, err := filepath.Rel(directory, path)
		if err != nil {
			return nil
		}
		parts := strings.Split(relative, string(filepath.Separator))
		if len(parts) >= 3 && parts[0] == "workspaces" {
			switch parts[2] {
			case "work":
				usage.workspaces[parts[1]] += size
			case "sessions":
				if len(parts) >= 4 {
					usage.sessions[parts[3]] += size
					usage.sessionSum[parts[1]] += size
				}
			}
		}
		return nil
	})
	metrics.diskUsage = usage
	metrics.diskAt = now
	return usage, now
}

const (
	adminTitleRunes  = 80
	adminTitleEvents = 256
)

// title finds the session's first user prompt in its trajectory. A found
// title never changes, so it is cached; a session without a prompt yet is
// looked up again on the next read, within its first adminTitleEvents events.
func (metrics *adminMetrics) title(store *Store, session Session) string {
	metrics.titleMu.Lock()
	cached, found := metrics.titles[session.ID]
	metrics.titleMu.Unlock()
	if found {
		return cached
	}
	after := uint64(0)
	for after < adminTitleEvents {
		events, err := store.Events(session, after, 128)
		if err != nil || len(events) == 0 {
			return ""
		}
		for _, event := range events {
			after = event.Sequence
			if event.Kind != "turn.started" {
				continue
			}
			var turn struct {
				Item *struct {
					Kind string `json:"kind"`
					Text string `json:"text"`
				} `json:"item"`
			}
			if json.Unmarshal(event.Data, &turn) != nil || turn.Item == nil || turn.Item.Kind != "user" {
				continue
			}
			title := oneLineTitle(turn.Item.Text)
			if title == "" {
				continue
			}
			metrics.titleMu.Lock()
			metrics.titles[session.ID] = title
			metrics.titleMu.Unlock()
			return title
		}
	}
	return ""
}

// oneLineTitle keeps the first non-empty line, collapses its whitespace and
// cuts it to adminTitleRunes with an ellipsis.
func oneLineTitle(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		if runes := []rune(line); len(runes) > adminTitleRunes {
			line = strings.TrimSpace(string(runes[:adminTitleRunes-1])) + "…"
		}
		return line
	}
	return ""
}

var errAdminRequired = errors.New("server administrator required")

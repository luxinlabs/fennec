package fenbase

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

type sandboxProfile struct {
	Root            string
	Command         []string
	Directory       string
	ReadOnly        []string
	Writable        []string
	Environment     []string
	NetworkAllow    []string
	ProxyExecutable string
	DiagnosticLog   string
	Sidecar         []string
	SidecarReady    string
	// Shell (FEN-1235): Binds mounts host paths read-only at other sandbox
	// paths (the allowlisted tools at /usr/bin/<name>, the session's
	// ssh-agent socket), Files writes small files into the sandbox root and
	// Links creates symlinks there (/bin -> usr/bin).
	Binds map[string]string
	Files map[string]string
	Links map[string]string
}

func landlock(profile sandboxProfile) error {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, 1)
	if errno == unix.ENOSYS || errno == unix.EOPNOTSUPP || (errno == 0 && abi < 3) {
		return nil
	}
	if errno != 0 {
		return fmt.Errorf("Landlock required: %w", errno)
	}
	if abi < 3 {
		return errors.New("Landlock ABI >=3 required")
	}
	const readRights = uint64((1 << 2) | (1 << 3))
	const allRights = uint64((1 << 15) - 1)
	ruleset := struct{ Handled uint64 }{allRights}
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&ruleset)), unsafe.Sizeof(ruleset), 0)
	if errno != 0 {
		return errno
	}
	defer unix.Close(int(fd))
	add := func(name string, rights uint64) error {
		pathFD, err := unix.Open(name, unix.O_PATH|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		defer unix.Close(pathFD)
		info, err := os.Stat(name)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			rights &= uint64((1 << 0) | (1 << 1) | (1 << 2) | (1 << 14))
		}
		rule := struct {
			Allowed uint64
			Parent  int32
			Padding uint32
		}{rights, int32(pathFD), 0}
		_, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, fd, 1, uintptr(unsafe.Pointer(&rule)), 0, 0, 0)
		if errno != 0 {
			return errno
		}
		return nil
	}
	for _, name := range profile.ReadOnly {
		if err := add(name, readRights); err != nil {
			return err
		}
	}
	for _, name := range profile.Writable {
		if err := add(name, allRights&^1); err != nil {
			return err
		}
	}
	if err := add(profile.Command[0], 1|readRights); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return err
	}
	_, _, errno = unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, fd, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func mountSandbox(profile sandboxProfile) error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return err
	}
	if err := unix.Mount("tmpfs", profile.Root, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV, "mode=0700,size=16m"); err != nil {
		return err
	}
	for _, directory := range []string{"tmp", "proc", "etc"} {
		if err := os.MkdirAll(filepath.Join(profile.Root, directory), 0700); err != nil {
			return err
		}
	}
	if err := unix.Mount("tmpfs", filepath.Join(profile.Root, "tmp"), "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=1777,size=64m"); err != nil {
		return err
	}
	if err := unix.Mount("proc", filepath.Join(profile.Root, "proc"), "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC|unix.MS_RDONLY, ""); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(profile.Root, "etc", "hosts"), []byte(networkHosts(profile.NetworkAllow)), 0644); err != nil {
		return err
	}
	// A private devpts instance: some harnesses run their shell tool in a
	// pseudo-terminal (agy).
	if err := os.MkdirAll(filepath.Join(profile.Root, "dev", "pts"), 0755); err != nil {
		return err
	}
	if err := unix.Mount("devpts", filepath.Join(profile.Root, "dev", "pts"), "devpts", unix.MS_NOSUID|unix.MS_NOEXEC, "newinstance,ptmxmode=0666,mode=0620"); err != nil {
		return err
	}
	if err := os.Symlink("pts/ptmx", filepath.Join(profile.Root, "dev", "ptmx")); err != nil {
		return err
	}
	for name, content := range profile.Files {
		target := filepath.Join(profile.Root, name)
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if err := os.WriteFile(target, []byte(content), 0644); err != nil {
			return err
		}
	}
	for name, destination := range profile.Links {
		target := filepath.Join(profile.Root, name)
		if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if err := os.Symlink(destination, target); err != nil {
			return err
		}
	}
	type binding struct {
		source   string
		target   string
		writable bool
	}
	bindings := []binding{}
	seen := map[string]bool{}
	for _, source := range append(append([]string{}, profile.ReadOnly...), profile.Command[0]) {
		if !seen[source] {
			bindings = append(bindings, binding{source, source, false})
			seen[source] = true
		}
	}
	for _, source := range profile.Writable {
		bindings = append(bindings, binding{source, source, true})
	}
	for target, source := range profile.Binds {
		if !filepath.IsAbs(target) || filepath.Clean(target) != target || target == "/" {
			return errors.New("invalid sandbox mount")
		}
		bindings = append(bindings, binding{source, target, false})
	}
	for _, item := range bindings {
		if !filepath.IsAbs(item.source) || filepath.Clean(item.source) != item.source || item.source == "/" {
			return errors.New("invalid sandbox mount")
		}
		info, err := os.Stat(item.source)
		if err != nil {
			return err
		}
		target := filepath.Join(profile.Root, item.target)
		if info.IsDir() {
			err = os.MkdirAll(target, 0700)
		} else {
			err = os.MkdirAll(filepath.Dir(target), 0700)
			if err == nil {
				var file *os.File
				file, err = os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err == nil {
					file.Close()
				}
			}
		}
		if err != nil && !os.IsExist(err) {
			return err
		}
	}
	for _, item := range bindings {
		target := filepath.Join(profile.Root, item.target)
		if err := unix.Mount(item.source, target, "", unix.MS_BIND, ""); err != nil {
			return err
		}
		// Writable mounts (workspace, session home) are never executable:
		// the only programs that run are the read-only, allowlisted ones.
		flags := uintptr(unix.MS_BIND | unix.MS_REMOUNT | unix.MS_NOSUID)
		if item.writable {
			flags |= unix.MS_NOEXEC | unix.MS_NODEV
		} else {
			flags |= unix.MS_RDONLY
		}
		if err := unix.Mount("", target, "", flags, ""); err != nil {
			return err
		}
	}
	if err := unix.Mount("", profile.Root, "tmpfs", unix.MS_REMOUNT|unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV, ""); err != nil {
		return err
	}
	if err := unix.Chroot(profile.Root); err != nil {
		return err
	}
	if err := os.Chdir(profile.Directory); err != nil {
		return err
	}
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	data := [2]unix.CapUserData{}
	return unix.Capset(&header, &data[0])
}

// executionFilter keeps the kernel attack surface small. Processes may fork
// and exec (FEN-1235: the harness's own shell runs the allowlisted tools), but
// not create namespaces, load modules, trace other processes, or exec through
// a file descriptor (execveat), so only files reachable on the read-only
// mounts can run.
func executionFilter() error {
	if runtime.GOARCH != "amd64" {
		return errors.New("strict sandbox currently requires Linux amd64")
	}
	const namespaces = unix.CLONE_NEWNS | unix.CLONE_NEWCGROUP | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC | unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET
	filter := []unix.SockFilter{
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 4},
		{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jt: 1, K: unix.AUDIT_ARCH_X86_64},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 0},
		{Code: unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K, Jf: 1, K: 0x40000000},
		{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_KILL_PROCESS},
	}
	filter = append(filter, unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jf: 1, K: 435}, unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)})
	filter = append(filter, unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jf: 4, K: 56}, unix.SockFilter{Code: unix.BPF_LD | unix.BPF_W | unix.BPF_ABS, K: 16}, unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K, Jf: 1, K: namespaces}, unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)}, unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW})
	for _, number := range []uint32{101, 155, 161, 165, 166, 169, 175, 176, 246, 248, 249, 250, 272, 298, 303, 304, 308, 310, 311, 313, 321, 322, 323, 425, 426, 427} {
		filter = append(filter, unix.SockFilter{Code: unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K, Jf: 1, K: number}, unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)})
	}
	filter = append(filter, unix.SockFilter{Code: unix.BPF_RET | unix.BPF_K, K: unix.SECCOMP_RET_ALLOW})
	program := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]}
	_, _, errno := unix.Syscall(unix.SYS_SECCOMP, unix.SECCOMP_SET_MODE_FILTER, 0, uintptr(unsafe.Pointer(&program)))
	if errno != 0 {
		return errno
	}
	return nil
}

func SandboxMain() bool {
	if len(os.Args) != 2 || (os.Args[1] != "_sandbox" && os.Args[1] != "_sidecar") {
		return false
	}
	runtime.LockOSThread()
	var diagnostics *os.File
	if os.Args[1] == "_sandbox" {
		diagnostics = os.NewFile(5, "background-diagnostics")
		defer diagnostics.Close()
	}
	file := os.NewFile(3, "sandbox-profile")
	var profile sandboxProfile
	err := json.NewDecoder(file).Decode(&profile)
	file.Close()
	if err == nil && os.Args[1] == "_sandbox" {
		err = startNetworkProxy(&profile)
	}
	if err == nil && os.Args[1] == "_sandbox" {
		err = mountSandbox(profile)
	}
	if err == nil {
		err = unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
	}
	if err == nil && os.Args[1] == "_sandbox" {
		err = launchNetworkProxy(&profile, diagnostics)
	}
	if err == nil && len(profile.Sidecar) > 0 && os.Args[1] == "_sandbox" {
		err = launchSidecar(profile, diagnostics)
	}
	if err == nil {
		err = landlock(profile)
	}
	if err == nil {
		err = unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0)
	}
	if err == nil {
		err = executionFilter()
	}
	if err == nil {
		if diagnostics != nil {
			diagnostics.Close() // Do not pass the background writer to the agent.
		}
		err = syscall.Exec(profile.Command[0], profile.Command, profile.Environment)
	}
	fmt.Fprintln(os.Stderr, "sandbox:", err)
	os.Exit(126)
	return true
}

func sandboxCommand(profile sandboxProfile) (*exec.Cmd, func(), error) {
	if len(profile.Command) == 0 {
		return nil, nil, errors.New("missing harness executable")
	}
	root, err := os.MkdirTemp("", "fenbase-sandbox-")
	if err != nil {
		return nil, nil, err
	}
	profile.Root = root
	executable, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	profile.ProxyExecutable = executable
	profile.ReadOnly = append(profile.ReadOnly, executable)
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	networkPair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		reader.Close()
		writer.Close()
		os.RemoveAll(root)
		return nil, nil, err
	}
	// Open outside the sandbox; only background helpers inherit this writer.
	// Startup failures still return to the caller before the TUI starts.
	logPath := profile.DiagnosticLog
	if logPath == "" {
		logPath = filepath.Join(root, "diagnostics.log")
	}
	diagnostics, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		reader.Close()
		writer.Close()
		unix.Close(networkPair[0])
		unix.Close(networkPair[1])
		os.RemoveAll(root)
		return nil, nil, fmt.Errorf("open session diagnostics: %w", err)
	}
	networkChild := os.NewFile(uintptr(networkPair[1]), "network-control")
	command := exec.Command(executable, "_sandbox")
	command.ExtraFiles = []*os.File{reader, networkChild, diagnostics}
	command.Env = []string{"GODEBUG=asyncpreemptoff=1", startCollected}
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL, Cloneflags: syscall.CLONE_NEWUSER | syscall.CLONE_NEWPID | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS | syscall.CLONE_NEWNS | syscall.CLONE_NEWNET, UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}}, GidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getgid(), Size: 1}}, GidMappingsEnableSetgroups: false}
	cleanup := func() {
		reader.Close()
		writer.Close()
		networkChild.Close()
		diagnostics.Close()
		unix.Shutdown(networkPair[0], unix.SHUT_RDWR)
		os.RemoveAll(root)
	}
	go networkBroker(networkPair[0], profile.NetworkAllow)
	go func() { json.NewEncoder(writer).Encode(profile); writer.Close() }()
	return command, cleanup, nil
}

func launchSidecar(profile sandboxProfile, diagnostics *os.File) error {
	reader, writer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer reader.Close()
	defer writer.Close()
	command := exec.Command(profile.ProxyExecutable, "_sidecar")
	command.ExtraFiles = []*os.File{reader}
	command.Env = []string{"GODEBUG=asyncpreemptoff=1", startCollected}
	command.Stderr = diagnostics
	profile.Command = profile.Sidecar
	profile.Sidecar = nil
	if err = command.Start(); err != nil {
		return err
	}
	if err = json.NewEncoder(writer).Encode(profile); err != nil {
		return err
	}
	writer.Close()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		connection, err := net.DialTimeout("tcp", profile.SidecarReady, 100*time.Millisecond)
		if err == nil {
			connection.Close()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("trusted service did not become ready")
}

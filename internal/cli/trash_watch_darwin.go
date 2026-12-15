//go:build darwin

package cli

import (
	"bytes"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// liveExecutablePath queries the kernel's live vnode path for this process on
// macOS; os.Executable() returns the static startup exec_path and misses .Trash.
func liveExecutablePath() string {
	var buf [4096]byte
	if _, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, 2, uintptr(os.Getpid()), 11, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); errno == 0 {
		if n := bytes.IndexByte(buf[:], 0); n > 0 {
			return string(buf[:n])
		}
	}
	exe, _ := os.Executable()
	return exe
}

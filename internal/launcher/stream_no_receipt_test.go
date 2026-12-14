package launcher

import (
	"encoding/json"
	cloudruntime "fennec/internal/runtime"
	"fennec/internal/terminalstream"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// A stream on a Fenbase server has no Fennec cloud computer to name: the
// viewer shows it without keeping a launch receipt (FEN-1395).
func TestStreamWithoutReceiptNeedsNoRuntime(t *testing.T) {
	for _, resume := range []bool{false, true} {
		home, err := os.MkdirTemp("/tmp", "fn-stream-plain-")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(home)
		directory := filepath.Join(home, ".config/fennec/ipc")
		if err := os.MkdirAll(directory, 0700); err != nil {
			t.Fatal(err)
		}
		id := "amber-falcon"
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(directory, "terminal-"+id), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			defer listener.Close()
			conn, err := listener.AcceptUnix()
			if err != nil {
				return
			}
			defer conn.Close()
			var hello terminalstream.Frame
			if json.NewDecoder(conn).Decode(&hello) != nil {
				return
			}
			encoder := json.NewEncoder(conn)
			encoder.Encode(terminalstream.Frame{Type: "receipt", ID: id, Terminal: &cloudruntime.LocalTerminal{ID: id, Agent: "codex", Address: "t8", State: "live"}})
			encoder.Encode(terminalstream.Frame{Type: "data", ID: id, Data: []byte("ready")})
			encoder.Encode(terminalstream.Frame{Type: "exit", ID: id, Code: 0})
		}()
		plan := LaunchPlan{StreamID: id, StreamPath: filepath.Join(directory, "terminal-"+id), SessionID: id, Agent: "codex", Resume: resume, NoReceipt: true}
		shown := false
		if err := ExecuteStream(plan, LaunchIntent{RequestID: id, Agent: "codex"}, home, func() { shown = true }); err != nil || !shown {
			t.Fatalf("resume=%v: shown=%v err=%v", resume, shown, err)
		}
		if entries, _ := os.ReadDir(filepath.Join(home, ".config/fennec/launches")); len(entries) != 0 {
			t.Fatalf("resume=%v: a receipt was kept", resume)
		}
	}
}

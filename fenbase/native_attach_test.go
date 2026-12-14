package fenbase

import (
	"encoding/json"
	"testing"
)

func TestNativeTurnIsRetainedWithoutFenbaseSend(t *testing.T) {
	store, server, session, _ := recoveryFixture(t)
	host := &Host{server: server, session: session, protocol: "codex", remote: "thread-a"}
	line := `{"method":"turn/started","params":{"threadId":"thread-a","turn":{"id":"native-turn","status":"inProgress","items":[]}}}`
	var message map[string]any
	if err := json.Unmarshal([]byte(line), &message); err != nil {
		t.Fatal(err)
	}
	if err := host.recordTrajectory(line, message); err != nil {
		t.Fatal(err)
	}
	prompted, err := store.SessionPrompted(session)
	if err != nil || !prompted {
		t.Fatalf("native turn lost on resume: prompted=%v err=%v", prompted, err)
	}
	if host.currentTurn() != "native-turn" {
		t.Fatal("native turn cannot be interrupted")
	}
	// Repeated notifications must not create a second logical turn.
	if err := host.recordTrajectory(line, message); err != nil {
		t.Fatal(err)
	}
	events, err := store.Events(session, 0, 128)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, event := range events {
		if event.Kind == "turn.started" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("recorded %d turns", count)
	}
}

func TestTerminalAgentsDoNotLaunchHeadlessProtocols(t *testing.T) {
	for id, launch := range installedLaunches {
		if id == "codex" {
			continue
		}
		before := append([]string{"/pinned/agent"}, launch.arguments...)
		got := nativeTerminalCommand(id, before)
		if len(got) == 0 || got[0] != "/pinned/agent" {
			t.Fatalf("lost pinned executable for %s: %v", id, got)
		}
		for _, arg := range got {
			if arg == "--print" || arg == "acp" || arg == "app-server" || arg == "rpc" || arg == "stdio" {
				t.Fatalf("%s still starts a headless protocol: %v", id, got)
			}
		}
	}
}

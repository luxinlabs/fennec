package fenbase

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fennec/internal/board"
	"fennec/internal/preview"
)

func TestOperationsPreviewUsesWorkspaceAndRejectsForeignSession(t *testing.T) {
	store, server, session, connection := recoveryFixture(t)
	workspace := store.Snapshot().Workspaces[session.Workspace]
	file := filepath.Join(store.WorkPath(workspace.ID), "report.txt")
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	value, err := server.dispatch(connection, Message{Type: "preview.register", Session: session.ID, Data: payload(map[string]string{"path": "report.txt"})})
	if err != nil {
		t.Fatal(err)
	}
	ref := value.(preview.Reference)
	if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	value, err = server.dispatch(connection, Message{Type: "preview.read", Session: session.ID, Data: payload(map[string]string{"ref": ref.Ref})})
	if err != nil || string(value.(map[string]any)["data"].([]byte)) != "original" {
		t.Fatalf("snapshot changed: %v %v", value, err)
	}
	other, err := store.CreateWorkspace(connection.user, "other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.dispatch(connection, Message{Type: "preview.metadata", Workspace: other.ID, Session: session.ID, Data: payload(map[string]string{"ref": ref.Ref})}); err == nil {
		t.Fatal("foreign workspace preview accepted")
	}
	if _, err := server.dispatch(connection, Message{Type: "preview.register", Session: session.ID, Data: payload(map[string]string{"path": "../outside"})}); err == nil {
		t.Fatal("preview path escaped workspace")
	}
}

func TestOperationsUnsubmittedExecutionDoesNotReplayOrExecuteLocally(t *testing.T) {
	store, server, session, connection := recoveryFixture(t)
	sentinel := filepath.Join(t.TempDir(), "must-not-exist")
	message := Message{Type: "compute.execute", Session: session.ID, Data: payload(map[string]any{"command": []string{"touch", sentinel}, "operation_id": "one"})}
	if _, err := server.dispatch(connection, message); err == nil {
		t.Fatal("execution without endpoint accepted")
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatal("central service executed a tool")
	}
	if _, err := server.dispatch(connection, message); err == nil || !strings.Contains(err.Error(), "already recorded") {
		t.Fatalf("operation replayed: %v", err)
	}
	if len(store.Snapshot().Jobs) != 1 {
		t.Fatal("duplicate job created")
	}
	value, err := server.dispatch(connection, Message{Type: "operations.job", Data: payload(map[string]string{"session": session.ID, "operation_id": "one"})})
	if err != nil || value.(ExecutionRecord).State != "failed" {
		t.Fatalf("submission state lost: %v %v", value, err)
	}
}

func TestOperationsRejectsCancelledAndOldGenerationChanges(t *testing.T) {
	store, server, session, connection := recoveryFixture(t)
	workspace := store.Snapshot().Workspaces[session.Workspace]
	server.hosts[session.ID] = &Host{generation: "replacement", trajectoryTurn: "new-turn"}
	record := ExecutionRecord{ID: "old-job", Generation: "old-generation", Turn: "old-turn"}
	result := ToolResult{Changes: []FileWrite{{Path: "late.txt", Data: []byte("late")}}}
	if _, err := server.applyToolResult(context.Background(), connection, session, workspace, nil, record, result); err == nil {
		t.Fatal("old generation applied")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := server.applyToolResult(ctx, connection, session, workspace, nil, ExecutionRecord{}, result); err == nil {
		t.Fatal("cancelled job applied")
	}
	if _, err := os.Stat(filepath.Join(store.WorkPath(workspace.ID), "late.txt")); !os.IsNotExist(err) {
		t.Fatal("stale result wrote a file")
	}
}

func TestOperationsKnowledgePaginates(t *testing.T) {
	_, server, connection, _, _ := boardFixture(t)
	value, err := server.dispatch(connection, Message{Type: "board.knowledge.list", Data: payload(map[string]int{"limit": 1})})
	if err != nil || len(value.(map[string]any)["items"].([]board.Concept)) != 1 {
		t.Fatalf("knowledge pagination: %v %v", value, err)
	}
}

func TestOperationsScopedBoardDoesNotUseResidentModelProbe(t *testing.T) {
	_, _, _, store, _ := boardFixture(t)
	previous := board.ModelCheck
	t.Cleanup(func() { board.ModelCheck = previous })
	board.ModelCheck = func(home, agent, model string) error {
		t.Fatal("resident model probe reached from Fenbase")
		return nil
	}
	if err := store.CheckChoice(board.Choice{Agent: "codex", Model: "unconfigured"}); err == nil {
		t.Fatal("unconfigured model accepted")
	}
}

func TestOperationsWorkerStreamsStdoutAndStderrSeparately(t *testing.T) {
	job := jobEnvelope{Job: ToolJob{ID: "stream", Stream: true, Command: []string{"sh", "-c", "printf 'out\\n'; printf 'err\\n' >&2"}, Deadline: time.Now().Add(time.Minute)}, Files: map[string][]byte{}}
	var output bytes.Buffer
	if err := ExecuteJob(bytes.NewReader(payload(job)), &output); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&output)
	var stdout, stderr strings.Builder
	finished := false
	for {
		var packet executionPacket
		if err := decoder.Decode(&packet); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if packet.Result != nil {
			if packet.Result.Exit != 0 || packet.Result.Error != "" {
				t.Fatalf("worker failed: %#v", packet.Result)
			}
			finished = true
		} else if packet.Stderr {
			stderr.Write(packet.Output)
		} else {
			stdout.Write(packet.Output)
		}
	}
	if !finished || stdout.String() != "out\n" || stderr.String() != "err\n" {
		t.Fatalf("stream lost channel boundaries: %q %q %v", stdout.String(), stderr.String(), finished)
	}
}

func TestOperationsAdmissionAndRecoveredUncertainty(t *testing.T) {
	store, server, session, connection := recoveryFixture(t)
	server.Config.MaxJobsPerUser = 1
	server.jobs = map[string]*activeExecution{"busy": {record: ExecutionRecord{User: connection.user.ID}}}
	if _, err := server.execute(context.Background(), connection, session, []string{"true"}); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("admission ignored: %v", err)
	}
	if err := store.Update(func(state *State) error {
		state.Jobs = map[string]ExecutionRecord{"interrupted": {ID: "interrupted", State: "running"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	server.recoverExecutions()
	if store.Snapshot().Jobs["interrupted"].State != "unknown" {
		t.Fatal("restart lost uncertainty")
	}
}

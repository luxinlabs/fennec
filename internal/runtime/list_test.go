package runtime

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fennec/internal/agylog"
	"os"
	"path/filepath"
	"testing"
)

func TestSessionListUsesOneCompleteSnapshot(t *testing.T) {
	// An isolated home keeps codex app-server discovery from listing agents
	// that happen to run on this machine (FEN-1137 scans /proc).
	t.Setenv("CODEX_HOME", "")
	calls := 0
	runtime := &LocalRuntime{Home: t.TempDir(), Query: func(_ context.Context, method string, params any) (json.RawMessage, error) {
		calls++
		if method != "terminal.list" {
			t.Fatal(method)
		}
		return json.RawMessage(`{"terminals":[{"address":"t1","state":"live","title":"Fix login redirect","status":"working","labels":{"fennec.session":"quiet-river","where":"workspace"},"argv":["/bin/codex","private-input"],"foreground":{"argv":["private-input"]}},{"address":"t2","state":"live"}],"hidden_finished":3,"machines":[{"name":"peer","state":"connected","via":["private-input"]}]}`), nil
	}, Run: func(context.Context, ...string) ([]byte, error) {
		t.Fatal("snapshot must not issue per-terminal CLI queries")
		return nil, nil
	}}
	output, err := runtime.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Terminals []map[string]any `json:"terminals"`
		Hidden    int              `json:"hidden_finished"`
	}
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || result.Hidden != 3 || len(result.Terminals) != 2 {
		t.Fatal("lost fallback row")
	}
	if result.Terminals[0]["title"] != "Fix login redirect" || result.Terminals[0]["status"] != "working" {
		t.Fatal(result)
	}
	if result.Terminals[1]["address"] != "t2" || result.Terminals[1]["state"] != "live" {
		t.Fatal(result)
	}
	if bytes.Contains(output, []byte("private-input")) || result.Terminals[0]["agent"] != "codex" || result.Terminals[0]["where"] != "workspace" {
		t.Fatal(string(output))
	}
}

func TestSessionListFailureDoesNotReturnPartialSnapshot(t *testing.T) {
	failure := errors.New("snapshot unavailable")
	r := &LocalRuntime{Query: func(context.Context, string, any) (json.RawMessage, error) { return nil, failure }}
	if raw, err := r.List(context.Background()); !errors.Is(err, failure) || raw != nil {
		t.Fatalf("%s %v", raw, err)
	}
}

func TestHerdrReplyRequiresMatchingSuccessfulResponse(t *testing.T) {
	for _, raw := range []string{`{}`, `{"jsonrpc":"2.0","id":2,"result":{}}`, `{"jsonrpc":"2.0","id":1,"error":{"code":1}}`, `{"jsonrpc":"2.0","id":1,"result":null}`, `{"jsonrpc":"2.0","id":1,"result":{}} {}`} {
		if _, err := decodeHerdrReply([]byte(raw)); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	if raw, err := decodeHerdrReply([]byte(`{"jsonrpc":"2.0","id":1,"result":{"terminals":[]}}`)); err != nil || string(raw) != `{"terminals":[]}` {
		t.Fatalf("%s %v", raw, err)
	}
}

func TestSessionListNamesAgySessionsFromItsIndex(t *testing.T) {
	home := t.TempDir()
	dir := agylog.Dir(home)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (conversation_id TEXT PRIMARY KEY, title TEXT, workspace_uris TEXT, last_modified_time TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO conversation_summaries VALUES ('72994c46-a116-42b4-9bc8-ff387784b31e', 'General Greeting', '["file:///root/.fen/great-gum"]', '2026-11-26 16:28:17.324473599+00:00')`); err != nil {
		t.Fatal(err)
	}
	r := &LocalRuntime{Home: home, Query: func(context.Context, string, any) (json.RawMessage, error) {
		return json.RawMessage(`{"terminals":[
			{"address":"a","state":"live","title":"","cwd":"/root/.fen/great-gum","status":{"app":"antigravity"},"labels":{"fennec.agent":"agy","fennec.session":"great-gum"}},
			{"address":"b","state":"live","title":"Own title","cwd":"/root/.fen/great-gum","status":{"app":"antigravity"},"labels":{"fennec.agent":"agy"}},
			{"address":"c","state":"live","title":"","cwd":"/root/.fen/great-gum","status":{"app":"codex"},"labels":{"fennec.agent":"codex"}},
            {"address":"d","state":"live","title":"great-gum","cwd":"/root/.fen/great-gum","labels":{"fennec.agent":"agy","fennec.session":"great-gum"}},
            {"address":"e","state":"live","title":"cd /Users/example/runta-works && agy","cwd":"/root/.fen/great-gum","labels":{"fennec.agent":"agy"}},
            {"address":"f","state":"live","title":"cd /Users/example/runta-works && codex","cwd":"/root/.fen/great-gum","labels":{"fennec.agent":"codex"}},
            {"address":"g","state":"live","title":"random-name","cwd":"/no-conversation-yet","labels":{"fennec.agent":"agy","fennec.session":"random-name"}}]}`), nil
	}}
	output, err := r.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Terminals []map[string]any `json:"terminals"`
	}
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Terminals) != 7 {
		t.Fatalf("independent sessions sharing a directory were merged: %d", len(result.Terminals))
	}
	for i, want := range map[int]string{3: "General Greeting", 4: "General Greeting", 5: "cd /Users/example/runta-works && codex", 6: "Untitled session"} {
		if result.Terminals[i]["title"] != want {
			t.Fatalf("row %d title = %v, want %s", i, result.Terminals[i]["title"], want)
		}
	}
	if got := []any{result.Terminals[0]["title"], result.Terminals[1]["title"], result.Terminals[2]["title"]}; got[0] != "General Greeting" || got[1] != "Own title" || got[2] != "" {
		t.Fatal(got)
	}
}

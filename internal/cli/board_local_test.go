package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/board"
	"fennec/internal/control"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// A signed-out desktop must read and write durable projects without even
// having an account service or a cloud channel available.
func TestLocalBoardOfflinePersistence(t *testing.T) {
	home := t.TempDir()
	client := boardClient{s: &daemonServices{home: home}, local: true}
	raw, err := client.call(context.Background(), http.MethodPost, "/v1/projects", map[string]string{"name": "Offline work"})
	if err != nil {
		t.Fatal(err)
	}
	var project struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &project); err != nil || project.ID == "" {
		t.Fatalf("invalid project: %s, %v", raw, err)
	}
	_, err = client.call(context.Background(), http.MethodPost, "/v1/projects/"+project.ID+"/requests", map[string]string{"title": "Keep working offline", "author": "me"})
	if err != nil {
		t.Fatal(err)
	}
	restarted := boardClient{s: &daemonServices{home: home}, local: true}
	raw, err = restarted.call(context.Background(), http.MethodGet, "/v1/projects/"+project.ID+"/requests", nil)
	if err != nil {
		t.Fatal(err)
	}
	var requests []struct {
		Title string `json:"title"`
	}
	if err = json.Unmarshal(raw, &requests); err != nil || len(requests) != 1 || requests[0].Title != "Keep working offline" {
		t.Fatalf("lost offline request: %s, %v", raw, err)
	}
	if _, err = restarted.call(context.Background(), http.MethodGet, "/v1/../private", nil); err == nil {
		t.Fatal("accepted invalid path")
	}
}

func TestBoardBackupKeepsSavedCloudLocation(t *testing.T) {
	home := t.TempDir()
	store := board.Store{Home: home, Role: "local"}
	if err := store.SetRouting(board.Routing{Locations: map[string]string{"codex": "cloud"}, Device: "12345678"}); err != nil {
		t.Fatal(err)
	}
	s := &daemonServices{home: home, selected: map[string]bool{}}
	got := boardRouting(s, store)
	if got.Locations["codex"] != "cloud" || got.Device != "12345678" {
		t.Fatal("unprepared services changed execution location", got)
	}
}

func TestBoardRoutingPreservesPeerCloudWhenNewDeviceHasEmptySelection(t *testing.T) {
	home := t.TempDir()
	store := board.Store{Home: home, Role: "local"}
	existing := board.Routing{
		Locations: map[string]string{"cursor": "cloud", "claude": "local", "codex": "cloud"},
		Device:    "main-device",
	}
	if err := store.SetRouting(existing); err != nil {
		t.Fatal(err)
	}
	s := &daemonServices{
		home:     home,
		selected: map[string]bool{},
		config:   brokerConfiguration{RuntimeID: "new-runtime", Device: "new-device"},
	}
	got := boardRouting(s, store)
	if got.Device != "main-device" {
		t.Fatalf("new device stole routing Device: %+v", got)
	}
	if got.Locations["cursor"] != "cloud" || got.Locations["codex"] != "cloud" || got.Locations["claude"] != "local" {
		t.Fatalf("new device overwrote peer routing: %+v", got.Locations)
	}
}

func TestBoardRoutingPeerCannotModifyOwnerRouting(t *testing.T) {
	home := t.TempDir()
	store := board.Store{Home: home, Role: "local"}
	if err := store.SetRouting(board.Routing{
		Locations: map[string]string{"cursor": "local", "claude": "cloud", "codex": "cloud"},
		Device:    "main-device",
	}); err != nil {
		t.Fatal(err)
	}
	s := &daemonServices{
		home:     home,
		selected: map[string]bool{"cursor": true},
		config:   brokerConfiguration{RuntimeID: "new-runtime", Device: "new-device"},
	}
	got := boardRouting(s, store)
	if got.Device != "main-device" {
		t.Fatalf("peer device stole Device: %+v", got)
	}
	if got.Locations["cursor"] != "local" || got.Locations["claude"] != "cloud" || got.Locations["codex"] != "cloud" {
		t.Fatalf("peer device modified owner routing: %+v", got.Locations)
	}
	if canPublishBoardRouting(home, store, "new-device") {
		t.Fatal("non-primary peer must not be allowed to publish routing")
	}
}

func TestBoardRoutingOwnerPreservesCloudWithoutTakeover(t *testing.T) {
	allowBoardRoutingPublish(t)
	home := t.TempDir()
	store := board.Store{Home: home, Role: "local"}
	if err := store.SetRouting(board.Routing{
		Locations: map[string]string{"cursor": "cloud", "claude": "local", "agy": "local"},
		Device:    "main-device",
	}); err != nil {
		t.Fatal(err)
	}
	s := &daemonServices{
		home:     home,
		selected: map[string]bool{"cursor": true},
		config:   brokerConfiguration{RuntimeID: "main-runtime", Device: "main-device"},
	}
	got := boardRouting(s, store)
	if got.Device != "main-device" || got.Locations["cursor"] != "cloud" || got.Locations["claude"] != "cloud" || got.Locations["agy"] != "cloud" {
		t.Fatalf("owner rewrite failed: %+v", got)
	}
}

func TestBoardRoutingEmptyBoardDefaultsToCloud(t *testing.T) {
	allowBoardRoutingPublish(t)
	home := t.TempDir()
	store := board.Store{Home: home, Role: "local"}
	s := &daemonServices{
		home:     home,
		selected: map[string]bool{},
		config:   brokerConfiguration{RuntimeID: "first-runtime", Device: "first-device"},
	}
	got := boardRouting(s, store)
	if got.Device != "first-device" {
		t.Fatalf("first device did not claim Device: %+v", got)
	}
	if got.Locations["cursor"] != "cloud" || got.Locations["claude"] != "cloud" || got.Locations["agy"] != "cloud" {
		t.Fatalf("empty board did not set initial cloud routing: %+v", got.Locations)
	}
}

func TestMayClaimBoardPrimary(t *testing.T) {
	allowBoardRoutingPublish(t)
	home := t.TempDir()
	empty := board.Store{Home: home, Role: "local"}
	if !mayClaimBoardPrimary(home, empty, "first-device") {
		t.Fatal("first device on empty board should claim primary")
	}
	ownedHome := t.TempDir()
	owned := board.Store{Home: ownedHome, Role: "local"}
	if err := owned.SetRouting(board.Routing{Locations: map[string]string{"cursor": "cloud"}, Device: "main-device"}); err != nil {
		t.Fatal(err)
	}
	if mayClaimBoardPrimary(ownedHome, owned, "new-device") {
		t.Fatal("peer device claimed primary on an owned board")
	}
	if !mayClaimBoardPrimary(ownedHome, owned, "main-device") {
		t.Fatal("routing owner should still claim primary")
	}
	legacyHome := t.TempDir()
	legacy := board.Store{Home: legacyHome, Role: "local"}
	if err := legacy.SetRouting(board.Routing{Locations: map[string]string{"cursor": "cloud"}}); err != nil {
		t.Fatal(err)
	}
	if mayClaimBoardPrimary(legacyHome, legacy, "new-device") {
		t.Fatal("new device claimed primary when routing already existed without Device")
	}
}

// allowBoardRoutingPublish clears the isolation markers that CI and QA
// machines export (scripts/check-linux.sh sets FENNEC_TEST_MODE=1), so tests of
// the normal primary-device path behave the same everywhere (FEN-801).
func allowBoardRoutingPublish(t *testing.T) {
	t.Helper()
	for _, key := range []string{"FENNEC_TEST_MODE", "FENNEC_ISOLATED_TEST", "FENNEC_NO_ROUTING_PUBLISH"} {
		t.Setenv(key, "")
	}
}

func TestBoardRoutingBlockedInTestMode(t *testing.T) {
	t.Run("env", func(t *testing.T) {
		t.Setenv("FENNEC_TEST_MODE", "1")
		home := t.TempDir()
		store := board.Store{Home: home, Role: "local"}
		s := &daemonServices{
			home:     home,
			selected: map[string]bool{"claude": true},
			config:   brokerConfiguration{RuntimeID: "rt-test", Device: "test-device"},
		}
		if canPublishBoardRouting(home, store, "test-device") {
			t.Fatal("test mode must not publish routing even on an empty board")
		}
		if mayClaimBoardPrimary(home, store, "test-device") {
			t.Fatal("test mode must not claim primary")
		}
		got := boardRouting(s, store)
		if got.Device != "" || len(got.Locations) != 0 {
			t.Fatalf("test mode modified empty routing: %+v", got)
		}
	})

	t.Run("marker_file", func(t *testing.T) {
		home := t.TempDir()
		marker := filepath.Join(home, ".config", "fennec", "test-mode")
		if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(marker, []byte("1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		store := board.Store{Home: home, Role: "local"}
		if err := store.SetRouting(board.Routing{
			Device:    "main-device",
			Locations: map[string]string{"claude": "local"},
		}); err != nil {
			t.Fatal(err)
		}
		s := &daemonServices{
			home:     home,
			selected: map[string]bool{"claude": true},
			config:   brokerConfiguration{RuntimeID: "rt-main", Device: "main-device"},
		}
		if canPublishBoardRouting(home, store, "main-device") {
			t.Fatal("test-mode marker must block routing publish")
		}
		if mayClaimBoardPrimary(home, store, "main-device") {
			t.Fatal("test-mode marker must block primary claim")
		}
		got := boardRouting(s, store)
		if got.Device != "main-device" || got.Locations["claude"] != "local" {
			t.Fatalf("test-mode marker altered routing: %+v", got)
		}
	})
}

func TestCanPublishBoardRoutingWaitsForInitialSync(t *testing.T) {
	allowBoardRoutingPublish(t)
	home := t.TempDir()
	store := board.Store{Home: home, Role: "local", Namespace: "cloud-scope-1"}
	if canPublishBoardRouting(home, store, "new-device") {
		t.Fatal("cloud-backed board must not publish routing before initial sync finishes")
	}
	if err := store.MarkInitialSyncDone(); err != nil {
		t.Fatal(err)
	}
	if !canPublishBoardRouting(home, store, "first-device") {
		t.Fatal("first device on empty synced board should be allowed to publish routing")
	}
	if err := store.SetRouting(board.Routing{
		Device:    "owner-device",
		Locations: map[string]string{"claude": "cloud"},
	}); err != nil {
		t.Fatal(err)
	}
	if canPublishBoardRouting(home, store, "peer-device") {
		t.Fatal("peer device must not publish routing after initial sync learns owner")
	}
}

func TestLocalRoutineListIncludesRetiredQuery(t *testing.T) {
	home := t.TempDir()
	client := boardClient{s: &daemonServices{home: home}, local: true}
	raw, err := client.call(context.Background(), http.MethodPost, "/v1/projects", map[string]string{"name": "Routines"})
	if err != nil {
		t.Fatal(err)
	}
	var project struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &project); err != nil {
		t.Fatal(err)
	}
	raw, err = client.call(context.Background(), http.MethodGet, "/v1/projects/"+project.ID+"/ingestions?include_retired=1", nil)
	if err != nil {
		t.Fatal(err)
	}
	var list board.IngestionList
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"?include_retired=1&view=summary", "?view=summary"} {
		raw, err := client.call(context.Background(), http.MethodGet, "/v1/projects/"+project.ID+"/ingestions"+query, nil)
		if err != nil {
			t.Fatal(err)
		}
		var summary board.IngestionSummary
		if err := json.Unmarshal(raw, &summary); err != nil {
			t.Fatal(err)
		}
	}
	if !boardPath.MatchString("/v1/projects/example/ingestions/patrol?before=123") {
		t.Fatal("history pagination rejected")
	}
	for _, path := range []string{"/v1/projects/example/ingestions?include_retired=1;echo", "/v1/projects/example/ingestions?include_retired=1&other=x", "/v1/projects/example/ingestions?before=-1", "/v1/projects/example/ingestions?include_retired=1&view=summary;echo", "/v1/projects/example/ingestions?view=other"} {
		if boardPath.MatchString(path) {
			t.Fatalf("accepted unsupported query %s", path)
		}
	}
}

func TestLocalBoardSendsKnowledgeToTheCloud(t *testing.T) {
	for _, path := range []string{"/v1/projects/example/requests/index", "/v1/projects/example/requests/index/20/abcdef", "/v1/projects/example/requests/changes/123"} {
		if !boardPath.MatchString(path) || (boardClient{local: true}).forCall("GET", path).local {
			t.Fatalf("request index must reach the cloud: %s", path)
		}
	}
	local := boardClient{local: true}
	for path, wantLocal := range map[string]bool{
		"/v1/projects/this/knowledge":                    false,
		"/v1/projects/this/knowledge/x":                  false,
		"/v1/projects/this/ingestions":                   false,
		"/v1/projects/this/ingestions?include_retired=1": false,
		"/v1/projects/this/ingestions/patrol?before=123": false,
		"/v1/projects/this":                              true,
		"/v1/projects/this/requests":                     true,
		"/v1/projects/knowledge":                         true,
		"/v1/agents":                                     false,
		"/v1/agents/x":                                   true,
		"/v1/usage":                                      false,
		"/v1/usage/wait/0123abcd":                        false,
		"/v1/model_order":                                false, // FEN-650
	} {
		if got := local.forCall("GET", path).local; got != wantLocal {
			t.Errorf("%s: local = %v, want %v", path, got, wantLocal)
		}
	}
	if (boardClient{}).forCall("GET", "/v1/projects/this").local {
		t.Error("a cloud client became local")
	}
}

// FEN-332: writes that start an agent go to the cloud, where runs are given
// out and started in the same write; reads of them stay local.
func TestLocalBoardSendsStartingWritesToTheCloud(t *testing.T) {
	local := boardClient{local: true}
	for _, c := range []struct {
		method, path string
		wantLocal    bool
	}{
		{"POST", "/v1/projects/this/requests", false},
		{"POST", "/v1/projects/this/requests/12/continue", false},
		{"POST", "/v1/projects/this/requests/12/retry", false},
		{"GET", "/v1/projects/this/requests", true},
		{"PATCH", "/v1/projects/this/requests/12", true},
		{"POST", "/v1/projects/this/requests/12/links", true},
		{"", "/v1/projects/this/requests", true},
	} {
		if got := local.forCall(c.method, c.path).local; got != c.wantLocal {
			t.Errorf("%s %s: local = %v, want %v", c.method, c.path, got, c.wantLocal)
		}
	}
}

// FEN-587: before a new Mac completes its first full sync for a cloud-backed
// board scope, desktop reads and writes route directly to the cloud; once
// initial sync finishes, they seamlessly switch back to the local replica.
func TestLocalBoardRoutesToCloudUntilInitialSyncDone(t *testing.T) {
	home := t.TempDir()
	s := &daemonServices{
		home:   home,
		user:   "u1",
		config: brokerConfiguration{RuntimeID: "rt1"},
	}
	scope := s.localBoard().Namespace
	if scope == "local" {
		t.Fatalf("expected cloud board scope, got %q", scope)
	}
	store := board.Store{Home: home, Role: "local", Namespace: scope}
	client := boardClient{s: s, local: true, scope: scope}

	for _, c := range []struct {
		method, path string
	}{
		{"GET", "/v1/projects"},
		{"POST", "/v1/projects"},
		{"GET", "/v1/projects/p/requests"},
		{"GET", "/v1/projects/p/requests/1"},
		{"PATCH", "/v1/projects/p/requests/1"},
		{"POST", "/v1/projects/p/requests/1/actions"},
	} {
		if got := client.forCall(c.method, c.path).local; got {
			t.Errorf("before initial sync %s %s: expected cloud route, got local", c.method, c.path)
		}
	}
	// Local agent calls (empty callMethod) stay local even before initial sync.
	if !client.forCall("", "/v1/projects/p/requests").local {
		t.Error("agent call must stay local")
	}

	if err := store.MarkInitialSyncDone(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		method, path string
		wantLocal    bool
	}{
		{"GET", "/v1/projects", true},
		{"POST", "/v1/projects", true},
		{"GET", "/v1/projects/p/requests", true},
		{"GET", "/v1/projects/p/requests/1", true},
		{"PATCH", "/v1/projects/p/requests/1", true},
		{"POST", "/v1/projects/p/requests/1/actions", false},
		{"GET", "/v1/projects/p/requests/index", false},
	} {
		if got := client.forCall(c.method, c.path).local; got != c.wantLocal {
			t.Errorf("after initial sync %s %s: local = %v, want %v", c.method, c.path, got, c.wantLocal)
		}
	}
}

// FEN-960: on this Mac's replica a new project skips taken keys, and a
// rename to one is refused as key_taken, a fault the app can name, not the
// generic conflict.
func TestLocalBoardProjectKeys(t *testing.T) {
	client := boardClient{s: &daemonServices{home: t.TempDir()}, local: true}
	ctx := context.Background()
	create := func(body map[string]string) (p struct{ ID, Key string }) {
		t.Helper()
		raw, err := client.call(ctx, http.MethodPost, "/v1/projects", body)
		if err != nil || json.Unmarshal(raw, &p) != nil {
			t.Fatalf("create %v: %s, %v", body, raw, err)
		}
		return p
	}
	create(map[string]string{"name": "Fennec"})
	second := create(map[string]string{"name": "Fennec check"})
	third := create(map[string]string{"name": "Fennec key", "key": "FEN"})
	if second.Key != "FEN2" || third.Key != "FEN3" {
		t.Fatalf("keys %s %s, want FEN2 FEN3", second.Key, third.Key)
	}
	_, err := client.call(ctx, http.MethodPatch, "/v1/projects/"+second.ID, map[string]string{"key": "FEN"})
	var fault *control.Fault
	if !errors.As(err, &fault) || fault.Code != board.KeyTaken {
		t.Fatalf("rename to a taken key: %v", err)
	}
	if _, err := client.call(ctx, http.MethodPatch, "/v1/projects/"+second.ID, map[string]string{"key": "FEN2", "name": "Renamed"}); err != nil {
		t.Fatalf("own key: %v", err)
	}
}

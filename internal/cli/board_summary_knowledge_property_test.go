package cli

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"net/http"
	"strconv"
	"testing"

	"fennec/internal/account"
	"fennec/internal/control"
	"fennec/internal/controlplane"
	"fennec/internal/proptest"
)

// Every board read the monitors and app send through the Mac daemon, summary
// views included, passes the board path check; anything appended does not.
func TestPropertyBoardPathAdmitsSummaryReads(t *testing.T) {
	local := boardClient{s: &daemonServices{home: t.TempDir()}, local: true}
	refused := func(path string) bool {
		_, _, err := local.do(context.Background(), http.MethodGet, path, nil)
		var fault *control.Fault
		return errors.As(err, &fault) && fault.Code == "invalid_params"
	}
	proptest.Run(t, 200, func(t *testing.T, r *rand.Rand) {
		path := "/v1/" + proptest.Word(r, 8)
		for range r.Intn(6) {
			path += proptest.Pick(r, "/", "_", ".", "-") + proptest.Word(r, 8)
		}
		queries := []string{
			"",
			"?include_retired=1",
			"?include_retired=1&view=summary",
			"?view=summary",
			"?before=" + strconv.FormatUint(r.Uint64()%1e15, 10),
			"?tz_offset=" + strconv.Itoa(r.Intn(1441)-720),
			"?tz_offset=" + strconv.Itoa(r.Intn(1441)-720) + "&limit=" + strconv.Itoa(r.Intn(1000)) + "&before=" + strconv.Itoa(r.Intn(1e9)) + "&heatmap=" + strconv.Itoa(r.Intn(2)),
		}
		query := proptest.Pick(r, queries...)
		if refused(path + query) {
			t.Fatalf("supported read refused: %q", path+query)
		}
		junk := proptest.Pick(r, "&", "&view=full", "&"+proptest.Word(r, 6)+"=1", "#x")
		if query != "" && !refused(path+query+junk) {
			t.Fatalf("unsupported query admitted: %q", path+query+junk)
		}
	})
}

// A local board call on a project's knowledge endpoints goes to the
// cloud board, and a plain request read stays on the Mac's replica.
func TestPropertyBoardKnowledgeCallsGoToTheCloud(t *testing.T) {
	ctx := t.Context()
	s := &daemonServices{home: t.TempDir(), account: account.New(ctx, &tokenCredentials{}, "https://runta.example")}
	c := &controlplane.Controller{Additional: map[string]control.Handler{}}
	installBoard(ctx, s, c)
	// Signed out, a call routed to the cloud fails at once asking for sign-in,
	// while the replica answers without one.
	cloud := func(handler, method, path string) bool {
		raw, _ := json.Marshal(map[string]string{"method": method, "path": path})
		_, err := c.Additional[handler](ctx, raw)
		var fault *control.Fault
		return errors.As(err, &fault) && fault.Code == "login_required"
	}
	methods := []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete}
	proptest.Run(t, 200, func(t *testing.T, r *rand.Rand) {
		method := proptest.Pick(r, methods...)
		project := proptest.Word(r, 10)
		path := "/v1/projects/" + project + "/knowledge"
		if r.Intn(2) == 0 {
			path += "/" + proptest.Word(r, 8)
		}
		if r.Intn(3) == 0 {
			path += "?view=summary"
		}
		if !cloud("board.local.call", method, path) {
			t.Fatalf("%s %s answered by the Mac replica", method, path)
		}
		if !cloud("board.call", method, path) {
			t.Fatalf("%s %s moved a cloud call to the replica", method, path)
		}
		read := "/v1/projects/" + project + "/requests/" + strconv.Itoa(1+r.Intn(5000))
		if cloud("board.local.call", http.MethodGet, read) {
			t.Fatalf("GET %s left the replica", read)
		}
	})
}

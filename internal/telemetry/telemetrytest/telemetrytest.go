// Package telemetrytest records the telemetry events code sends, for tests.
package telemetrytest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"fennec/internal/telemetry"
)

// Receiver collects the events sent while a test runs.
type Receiver struct {
	mu     sync.Mutex
	events []map[string]any
}

// Start points telemetry at a local receiver with telemetry on, for the rest
// of the test.
func Start(t *testing.T) *Receiver {
	t.Helper()
	t.Setenv("FENNEC_TELEMETRY", "")
	t.Setenv("DO_NOT_TRACK", "")
	r := &Receiver{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var body struct {
			Events []map[string]any `json:"events"`
		}
		raw, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(raw, &body)
		r.mu.Lock()
		r.events = append(r.events, body.Events...)
		r.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)
	telemetry.Configure(telemetry.Options{Home: t.TempDir(), Client: "menubar", Version: "0.5.38", URL: server.URL})
	t.Cleanup(func() { telemetry.Configure(telemetry.Options{}) })
	// Events recorded after the last Take would stay queued and reach the
	// next test's receiver, so send them here while this one still listens.
	t.Cleanup(func() { telemetry.Flush(context.Background()) })
	return r
}

// Take sends what is queued and returns the events received so far.
func (r *Receiver) Take() []map[string]any {
	telemetry.Flush(context.Background())
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.events
	r.events = nil
	return out
}

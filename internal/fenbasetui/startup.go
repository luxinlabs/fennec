package fenbasetui

import (
	"encoding/json"
	"fennec/fenbase"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// A native Codex UI asks its app-server about a dozen things, one after the
// other, before it can be typed into. Each waits for the previous answer, so
// across a link with a 225 ms round trip that alone took seconds. The
// requests are the same every time a given UI build starts, so the bridge
// remembers them, the server runs them next to the app-server while it opens
// the attachment, and the bridge hands each answer to the UI when it asks.
// A request the prediction did not hold goes to the server as before.

// Startup is the list of requests a UI made while starting, without their
// identifiers and with the thread as fenbase.NativeThreadPlaceholder.
type Startup struct {
	Requests []json.RawMessage `json:"requests"`
}

const (
	startupRequests = 96
	preflightID     = "fenbase-preflight-"
)

// Preflight is the startup as requests for the server to run ahead.
func (startup Startup) Preflight() []json.RawMessage {
	messages := make([]json.RawMessage, 0, len(startup.Requests))
	for index, raw := range startup.Requests {
		var message map[string]json.RawMessage
		if json.Unmarshal(raw, &message) != nil {
			break
		}
		if !isNotification(message) {
			message["id"], _ = json.Marshal(fmt.Sprintf("%s%d", preflightID, index))
		}
		data, err := json.Marshal(message)
		if err != nil {
			break
		}
		messages = append(messages, data)
	}
	return messages
}

// Notifications are stored with "notification": true, because the stored
// form has no identifier to tell them from requests.
func isNotification(message map[string]json.RawMessage) bool {
	notification := string(message["notification"]) == "true"
	delete(message, "notification")
	return notification
}

// Same reports whether two startups hold the same requests, in any order:
// a UI sends some of them at once and their order varies between runs.
func (startup Startup) Same(other Startup) bool {
	if len(startup.Requests) != len(other.Requests) {
		return false
	}
	sorted := func(requests []json.RawMessage) []string {
		keys := make([]string, len(requests))
		for index, raw := range requests {
			keys[index] = string(raw)
		}
		slices.Sort(keys)
		return keys
	}
	return slices.Equal(sorted(startup.Requests), sorted(other.Requests))
}

// Covers reports whether this startup already holds every request of the
// other, as often as the other has it. A UI leaves out a request or two on
// some runs; keeping the fuller startup keeps what the client predicts, and
// so what the server prepares ahead, the same from one launch to the next.
func (startup Startup) Covers(other Startup) bool {
	left := map[string]int{}
	for _, raw := range startup.Requests {
		left[string(raw)]++
	}
	for _, raw := range other.Requests {
		if left[string(raw)] == 0 {
			return false
		}
		left[string(raw)]--
	}
	return true
}

// StartupPath is where the last observed startup is kept.
func StartupPath(home string) string {
	return filepath.Join(home, ".config", "fennec", "fenbase", "native-startup.json")
}

// LoadStartup reads the remembered startup; the zero value when there is none.
func LoadStartup(path string) Startup {
	var startup Startup
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &startup) != nil || len(startup.Requests) > startupRequests {
		return Startup{}
	}
	return startup
}

// SaveStartup replaces the remembered startup.
func SaveStartup(path string, startup Startup) error {
	data, err := json.Marshal(startup)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, data, 0600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// recorder notes what a UI asked while starting.
type recorder struct {
	mu       sync.Mutex
	requests []json.RawMessage
	resumed  bool
	finished bool
	local    int
	live     int
}

func (recorder *recorder) add(request fenbase.NativeStartupRequest, isRequest, local bool) {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.finished {
		return
	}
	// A response to the server, or a request that acts on the thread, means
	// the UI is past its startup.
	if !isRequest || !request.Startup || len(recorder.requests) >= startupRequests {
		recorder.finished = true
		return
	}
	// The app-server answers these from the provider over the network, in
	// hundreds of milliseconds, and the UI does not wait for them. Run ahead
	// they would hold up every answer behind them.
	if networkBound[request.Method] {
		recorder.live++
		return
	}
	portable := request.Portable
	if len(request.ID) == 0 {
		var message map[string]json.RawMessage
		if json.Unmarshal(portable, &message) != nil {
			recorder.finished = true
			return
		}
		message["notification"] = json.RawMessage("true")
		portable, _ = json.Marshal(message)
	}
	recorder.requests = append(recorder.requests, portable)
	if request.Method == "thread/resume" {
		recorder.resumed = true
	}
	if local {
		recorder.local++
	} else {
		recorder.live++
	}
}

// finish returns the startup once; complete is false for a later call and
// for a UI that never resumed its thread.
func (recorder *recorder) finish() (startup Startup, complete bool, local, live int) {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.requests == nil {
		return Startup{}, false, 0, 0
	}
	startup, complete = Startup{Requests: recorder.requests}, recorder.resumed
	local, live = recorder.local, recorder.live
	recorder.requests, recorder.finished = nil, true
	return startup, complete, local, live
}

var networkBound = map[string]bool{"account/rateLimits/read": true}

type replayOutcome int

const (
	// replayLive: the request was not predicted; send it to the server.
	replayLive replayOutcome = iota
	// replayAnswered: the server already ran it; the answers are returned.
	replayAnswered
	// replayReset: the attachment was initialized for a different UI.
	replayReset
)

type replayEntry struct {
	key          string
	method       string
	notification bool
	consumed     bool
	// response is the position of this request's answer in items, or -1.
	response int
}

type replayItem struct {
	raw json.RawMessage
	// after is the request during which the server produced this message.
	after int
	// response marks the answer to a request; anything else is something
	// the app-server sent by itself.
	response bool
	sent     bool
}

// replay holds what the server answered ahead of the UI.
type replay struct {
	mu      sync.Mutex
	entries []replayEntry
	items   []replayItem
}

// anchor reports the two requests that bind the app-server connection. What
// the app-server sent by itself is shown to the UI only after the answer of
// the anchor it followed.
func anchor(method string) bool { return method == "initialize" || method == "thread/resume" }

func newReplay(sent Startup, opened Opened) *replay {
	if opened.PreflightDone <= 0 || opened.PreflightDone > len(sent.Requests) {
		return nil
	}
	state := &replay{}
	for _, raw := range sent.Requests[:opened.PreflightDone] {
		var message map[string]json.RawMessage
		if json.Unmarshal(raw, &message) != nil {
			return nil
		}
		notification := isNotification(message)
		data, _ := json.Marshal(message)
		request, ok := fenbase.ParseNativeStartupRequest(data, "")
		if !ok {
			return nil
		}
		state.entries = append(state.entries, replayEntry{key: request.Key, method: request.Method, notification: notification, response: -1})
	}
	current := 0
	next := func() {
		for current < len(state.entries) && state.entries[current].notification {
			current++
		}
	}
	next()
	for _, raw := range opened.Preflight {
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if json.Unmarshal(raw, &message) != nil {
			continue
		}
		item := replayItem{raw: raw, after: min(current, len(state.entries)-1)}
		var id string
		if message.Method == "" && json.Unmarshal(message.ID, &id) == nil && strings.HasPrefix(id, preflightID) {
			var index int
			if _, err := fmt.Sscanf(strings.TrimPrefix(id, preflightID), "%d", &index); err == nil && index >= 0 && index < len(state.entries) {
				item.response, item.after = true, index
				state.entries[index].response = len(state.items)
				current = index + 1
				next()
			}
		}
		state.items = append(state.items, item)
	}
	return state
}

// take answers request from the preflight when the server ran it.
func (state *replay) take(request fenbase.NativeStartupRequest) ([]json.RawMessage, replayOutcome) {
	state.mu.Lock()
	defer state.mu.Unlock()
	notification := len(request.ID) == 0
	found := -1
	for index := range state.entries {
		entry := &state.entries[index]
		if !entry.consumed && entry.notification == notification && entry.key == request.Key && (notification || entry.response >= 0) {
			found = index
			break
		}
	}
	if found < 0 {
		switch request.Method {
		case "initialize":
			return nil, replayReset
		case "thread/resume":
			// The UI resumes for itself; what the predicted resume announced
			// no longer applies.
			for index := range state.items {
				item := &state.items[index]
				if gate := state.gate(item.after); !item.response && gate >= 0 && state.entries[gate].method == "thread/resume" && !state.entries[gate].consumed {
					item.sent = true
				}
			}
		}
		return nil, replayLive
	}
	entry := &state.entries[found]
	entry.consumed = true
	if notification {
		return nil, replayAnswered
	}
	answers := []json.RawMessage{}
	item := &state.items[entry.response]
	var message map[string]json.RawMessage
	if json.Unmarshal(item.raw, &message) != nil {
		entry.consumed = false
		return nil, replayLive
	}
	message["id"] = request.ID
	data, _ := json.Marshal(message)
	item.sent = true
	answers = append(answers, data)
	if anchor(entry.method) {
		for index := range state.items {
			other := &state.items[index]
			if !other.sent && !other.response && state.gate(other.after) == found {
				other.sent = true
				answers = append(answers, other.raw)
			}
		}
	}
	return answers, replayAnswered
}

// predicts reports whether an unanswered request of this method is held.
func (state *replay) predicts(method string) bool {
	state.mu.Lock()
	defer state.mu.Unlock()
	for _, entry := range state.entries {
		if entry.method == method && !entry.consumed && entry.response >= 0 {
			return true
		}
	}
	return false
}

// gate is the last anchor request at or before position, or -1.
func (state *replay) gate(position int) int {
	for index := min(position, len(state.entries)-1); index >= 0; index-- {
		if anchor(state.entries[index].method) {
			return index
		}
	}
	return -1
}

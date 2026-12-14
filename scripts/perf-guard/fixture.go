package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"

	"fennec/internal/board"
)

// fixture writes a Desktop preview fixture (FENNEC_DESKTOP_PREVIEW) from a
// board home, read through the board's own HTTP handler, so the benchmark
// draws the account's real projects, channels and threads at their real
// size without a daemon, network or account. The fixture holds the
// account's data: keep it on the machines that run the benchmark.
func fixture(args []string) error {
	fs := flag.NewFlagSet("fixture", flag.ExitOnError)
	home := fs.String("home", "", "home holding .fen/board (a copy of the cloud board)")
	out := fs.String("out", "", "fixture JSON to write")
	project := fs.String("project", "", "project the channel benchmarks use (default: the one with the longest channel)")
	postDelay := fs.Int("post-delay-ms", 3000, "how long a send waits for the board: the bubble must not wait for it")
	fs.Parse(args)
	if *home == "" || *out == "" {
		return fmt.Errorf("-home and -out are required")
	}
	h := board.Store{Home: *home}.Handler()
	get := func(path string) (json.RawMessage, bool) {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Host = "board.fennec"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			return nil, false
		}
		return json.RawMessage(w.Body.Bytes()), true
	}
	responses := map[string]json.RawMessage{}
	keep := func(path string) (json.RawMessage, bool) {
		v, ok := get(path)
		if ok {
			responses[path] = v
		}
		return v, ok
	}
	raw, ok := keep("/v1/projects")
	if !ok {
		return fmt.Errorf("no projects in %s", *home)
	}
	var projects []struct {
		ID      string `json:"id"`
		Deleted bool   `json:"deleted"`
	}
	if err := json.Unmarshal(raw, &projects); err != nil {
		return err
	}
	keep("/v1/agents")
	if _, ok := keep("/v1/usage"); !ok {
		responses["/v1/usage"] = json.RawMessage(`{"providers":[{"provider":"claude","name":"Claude","plan":"Max","account":"bench","windows":[{"name":"5h","used":20,"left":80,"resets_at":"2026-12-03T00:00:00Z","span_secs":18000}]}],"read_at":"2026-12-02T12:00:00Z","accounts":"bench"}`)
	}
	type size struct {
		id       string
		messages int
		open     []int
	}
	var sizes []size
	for _, p := range projects {
		if p.Deleted {
			continue
		}
		base := "/v1/projects/" + p.ID
		for _, rest := range []string{"", "/ingestions", "/ingestions?include_retired=1", "/ingestions?include_retired=1&view=summary", "/requests/index", "/main/head", "/main/last/30", "/main/bare/last/30"} {
			keep(base + rest)
		}
		s := size{id: p.ID}
		if v, ok := keep(base + "/requests"); ok {
			var requests []struct {
				Number int    `json:"number"`
				Status string `json:"status"`
			}
			json.Unmarshal(v, &requests)
			// Threads that open on their conversation (a running one opens
			// on its terminal, which a preview has not): waiting on the
			// person first, then the newest finished ones.
			rank := map[string]int{"you": 0, "review": 1, "failed": 2, "resolved": 3, "done": 3}
			sort.SliceStable(requests, func(i, j int) bool {
				ri, iok := rank[requests[i].Status]
				rj, jok := rank[requests[j].Status]
				if iok != jok {
					return iok
				}
				if ri != rj {
					return ri < rj
				}
				return requests[i].Number > requests[j].Number
			})
			newest := 0
			for _, r := range requests {
				newest = max(newest, r.Number)
				if _, ok := rank[r.Status]; ok && len(s.open) < 8 {
					s.open = append(s.open, r.Number)
					keep(fmt.Sprintf("%s/requests/%d", base, r.Number))
				}
			}
			// The list leaves finished threads out: the newest ones.
			for n := newest; n > 0 && n > newest-80 && len(s.open) < 8; n-- {
				path := fmt.Sprintf("%s/requests/%d", base, n)
				if _, listed := responses[path]; listed {
					continue
				}
				v, ok := get(path)
				var r struct {
					Status string `json:"status"`
				}
				if ok && json.Unmarshal(v, &r) == nil && (r.Status == "resolved" || r.Status == "done") {
					responses[path] = v
					s.open = append(s.open, n)
				}
			}
		}
		// Every older page of the channel, for the scroll through it.
		page := "/main/bare/last/30"
		for i := 0; i < 40; i++ {
			v, ok := responses[base+page]
			if !ok {
				break
			}
			var c struct {
				Messages []struct {
					ID int `json:"id"`
				} `json:"messages"`
				Older bool `json:"older"`
			}
			json.Unmarshal(v, &c)
			s.messages += len(c.Messages)
			if !c.Older || len(c.Messages) == 0 {
				break
			}
			page = fmt.Sprintf("/main/bare/before/%d/last/30", c.Messages[0].ID)
			keep(base + page)
		}
		sizes = append(sizes, s)
	}
	sort.SliceStable(sizes, func(i, j int) bool { return sizes[i].messages > sizes[j].messages })
	if *project == "" && len(sizes) > 0 {
		*project = sizes[0].id
	}
	// Reads that carry a stamp or id: long polls wait (and then answer
	// "unchanged"), deltas answer with nothing new.
	prefixes := map[string]any{}
	delays := map[string]int{}
	for _, s := range sizes {
		base := "/v1/projects/" + s.id
		if head, ok := responses[base+"/main/head"]; ok {
			prefixes[base+"/main/bare/wait/"] = head
			prefixes[base+"/main/wait/"] = head
			delays[base+"/main/bare/wait/"] = 25000
			delays[base+"/main/wait/"] = 25000
		}
		prefixes[base+"/main/bare/after/"] = map[string]any{"messages": []any{}}
		prefixes[base+"/requests/changes/"] = map[string]any{"changes": []any{}}
		delays[base+"/requests/changes/"] = 25000
		prefixes[base+"/main/thumbnails/"] = map[string]any{"thumbnails": map[string]string{}}
	}
	prefixes["/v1/main/heads"] = map[string]any{}
	delays["/v1/main/heads"] = 25000
	prefixes["/v1/usage/wait/"] = responses["/v1/usage"]
	delays["/v1/usage/wait/"] = 25000
	// A send: the board answers after post-delay-ms with a new message.
	post := "/v1/projects/" + *project + "/main/messages"
	delays[post] = *postDelay
	var head struct {
		Next int `json:"next"`
	}
	json.Unmarshal(responses["/v1/projects/"+*project+"/main/head"], &head)
	formMsgID := max(head.Next, 1) + 500
	formDef := map[string]any{
		"kind":     "form",
		"state":    "pending",
		"stepwise": false,
		"fields": []map[string]any{
			{
				"id":       "choice",
				"kind":     "single",
				"label":    "Perf guard benchmark choice",
				"required": true,
				"options": []map[string]any{
					{"id": "a", "label": "Option A"},
					{"id": "b", "label": "Option B"},
				},
			},
		},
	}
	formMsg := map[string]any{
		"id":     formMsgID,
		"author": "fennec",
		"body":   "Perf guard benchmark form",
		"at":     "2026-12-02T11:59:00Z",
		"form":   formDef,
	}
	// Append the synthetic pending form message to the newest channel page so
	// Desktop renders it in the viewport and form_submit can benchmark it.
	for _, suffix := range []string{"/main/bare/last/30", "/main/last/30"} {
		key := "/v1/projects/" + *project + suffix
		if rawPage, ok := responses[key]; ok {
			var page map[string]any
			if json.Unmarshal(rawPage, &page) == nil {
				msgs, _ := page["messages"].([]any)
				page["messages"] = append(msgs, formMsg)
				if updated, err := json.Marshal(page); err == nil {
					responses[key] = updated
				}
			}
		}
	}
	submittedForm := map[string]any{
		"kind":     "form",
		"state":    "submitted",
		"stepwise": false,
		"fields":   formDef["fields"],
		"response": map[string]any{
			"author": "perf-guard",
			"action": "",
			"values": map[string]any{"choice": map[string]any{"picks": []string{"a"}}},
			"at":     "2026-12-02T12:00:00Z",
		},
	}
	writes := map[string]any{
		"POST " + post: map[string]any{"id": max(head.Next, 1) + 1000, "author": "perf-guard", "body": "perf-guard sample", "at": "2026-12-02T12:00:00Z"},
		fmt.Sprintf("POST /v1/projects/%s/main/forms/%d", *project, formMsgID): map[string]any{
			"id":     formMsgID,
			"author": "fennec",
			"body":   "Perf guard benchmark form",
			"at":     "2026-12-02T11:59:00Z",
			"form":   submittedForm,
		},
	}
	var bench size
	for _, s := range sizes {
		if s.id == *project {
			bench = s
		}
	}
	other := ""
	for _, s := range sizes {
		if s.id != *project {
			other = s.id
			break
		}
	}
	doc := map[string]any{
		"responses": responses, "prefixes": prefixes, "delays": delays, "writes": writes,
		"perf_guard": map[string]any{
			"project": *project, "other_project": other, "threads": bench.open,
			"projects": len(sizes), "channel_messages": bench.messages,
			"responses": len(responses), "form_message_id": formMsgID,
		},
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, data, 0600); err != nil {
		return err
	}
	fmt.Printf("fixture: %d projects, %d responses, %d bytes; channel %s has %d messages, other %s, %d open threads\n",
		len(sizes), len(responses), len(data), *project, bench.messages, other, len(bench.open))
	return nil
}

package board

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestBoardOperationBudgets is the cloud half of the FEN-600 performance
// guard, on every push (`make test-board-performance`, no -race): the board
// operations behind sending, opening a channel, scrolling it and listing
// projects and threads, on a board the size of a real account (projects,
// a full channel with real-sized messages, hundreds of threads). The
// nightly guard (scripts/perf-guard) runs the same operations on a copy of
// the real board and the Desktop operations on a Mac.
func TestBoardOperationBudgets(t *testing.T) {
	if os.Getenv("FENNEC_BOARD_PERF") == "" {
		t.Skip("set FENNEC_BOARD_PERF=1 (make test-board-performance)")
	}
	s := testStore(t)
	var project string
	for i := 0; i < 30; i++ {
		p, err := s.CreateProject(Project{Name: fmt.Sprintf("Project %d", i)})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			project = p.ID
		}
	}
	// ~1.7 KB a message, like the real channel (870 KB for 500).
	body := strings.Repeat("A message in the channel, about as long as the real ones. ", 30)
	for i := 0; i < MainKeep; i++ {
		if _, err := s.PostMain(project, "p", body, i%2 == 1); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 300; i++ {
		if _, err := s.CreateRequest(project, "p", fmt.Sprintf("Thread %d", i), body); err != nil {
			t.Fatal(err)
		}
	}
	h := s.Handler()
	serve := func(method, path, body string) (int, time.Duration) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "board.fennec"
		w := httptest.NewRecorder()
		start := time.Now()
		h.ServeHTTP(w, r)
		return w.Code, time.Since(start)
	}
	base := "/v1/projects/" + project
	got := map[string][]time.Duration{}
	for i := 0; i < 20; i++ {
		c, err := s.Main(project)
		if err != nil {
			t.Fatal(err)
		}
		woke := make(chan time.Time, 1)
		go func() {
			serve("GET", fmt.Sprintf("%s/main/bare/wait/%s/after/%d", base, c.Stamp(), c.Next-1), "")
			woke <- time.Now()
		}()
		time.Sleep(20 * time.Millisecond)
		code, took := serve("POST", base+"/main/messages", `{"author":"p","body":"budget probe"}`)
		posted := time.Now()
		if code != http.StatusOK {
			t.Fatalf("post: %d", code)
		}
		got["post a message"] = append(got["post a message"], took)
		select {
		case at := <-woke:
			got["wake the channel wait"] = append(got["wake the channel wait"], max(0, at.Sub(posted)))
		case <-time.After(5 * time.Second):
			t.Fatal("the parked wait never woke")
		}
		_, took = serve("GET", base+"/main/bare/last/30", "")
		got["first channel page"] = append(got["first channel page"], took)
		_, took = serve("GET", fmt.Sprintf("%s/main/bare/before/%d/last/30", base, c.Next-200), "")
		got["older channel page"] = append(got["older channel page"], took)
		_, took = serve("GET", "/v1/projects", "")
		got["project list"] = append(got["project list"], took)
		_, took = serve("GET", base+"/requests", "")
		got["thread list"] = append(got["thread list"], took)
		_, took = serve("GET", base+"/requests/1", "")
		got["thread detail"] = append(got["thread detail"], took)
		targetStatus := "resolved"
		if i%2 == 1 {
			targetStatus = "you"
		}
		code, took = serve("PATCH", base+"/requests/1", fmt.Sprintf(`{"status":%q}`, targetStatus))
		if code != http.StatusOK {
			t.Fatalf("mark done (%s): %d", targetStatus, code)
		}
		got["mark done"] = append(got["mark done"], took)
		_, took = serve("GET", base+"/ingestions?include_retired=1", "")
		got["routines read"] = append(got["routines read"], took)
	}
	// Median and worst budgets: a few times what a CI runner takes, far
	// under what a person notices. A slower board fails here first.
	budgets := map[string][2]time.Duration{
		"post a message":        {60 * time.Millisecond, 250 * time.Millisecond},
		"wake the channel wait": {20 * time.Millisecond, 100 * time.Millisecond},
		"first channel page":    {30 * time.Millisecond, 120 * time.Millisecond},
		"older channel page":    {30 * time.Millisecond, 120 * time.Millisecond},
		"project list":          {30 * time.Millisecond, 120 * time.Millisecond},
		"thread list":           {60 * time.Millisecond, 200 * time.Millisecond},
		"thread detail":         {60 * time.Millisecond, 120 * time.Millisecond}, // CI runner median 20-32 ms (FEN-660)
		"mark done":             {60 * time.Millisecond, 200 * time.Millisecond},
		"routines read":         {30 * time.Millisecond, 120 * time.Millisecond},
	}
	names := make([]string, 0, len(got))
	for name := range got {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		d := got[name]
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		median, worst := d[len(d)/2], d[len(d)-1]
		t.Logf("%-22s median %7.2f ms  worst %7.2f ms", name, ms(median), ms(worst))
		b := budgets[name]
		if median > b[0] || worst > b[1] {
			t.Errorf("%s: median %.1f ms (budget %.0f), worst %.1f ms (budget %.0f)", name, ms(median), ms(b[0]), ms(worst), ms(b[1]))
		}
	}
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

package board

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// FEN-366: a message can quote an earlier one (a quote reply). The board
// keeps the quoted message's id and start with the reply.
func TestMainQuoteReply(t *testing.T) {
	s := testStore(t)
	a, _ := s.PostMain("p1", "jordanlee", "make the sidebar narrower", false)
	r, _ := s.PostMain("p1", "owner", "Filed FEN-3.\n\nIt will take a while.", true)
	m, err := s.PostMainQuoting("p1", "jordanlee", "why a while?", false, nil, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	q := m.Quote
	if q == nil || q.ID != r.ID || !q.Agent || q.Author != "owner" || q.Body != "Filed FEN-3.\n\nIt will take a while." {
		t.Fatalf("quote = %+v", q)
	}
	c, _ := s.Main("p1")
	if got := c.Messages[len(c.Messages)-1].Quote; got == nil || got.ID != r.ID {
		t.Fatalf("stored quote = %+v", got)
	}
	if mine, _ := s.PostMainQuoting("p1", "jordanlee", "again", false, nil, a.ID); mine.Quote == nil || mine.Quote.Agent || mine.Quote.Author != "jordanlee" {
		t.Fatalf("quote of the person's own message = %+v", mine.Quote)
	}
	if _, err := s.PostMainQuoting("p1", "jordanlee", "x", false, nil, 999); err != ErrInvalid {
		t.Fatalf("missing quote: %v", err)
	}
	ev, err := s.changeMain("p1", func(c *MainChannel) error {
		c.Messages = append(c.Messages, MainMessage{ID: c.Next, System: true, Body: "FEN-3 → review"})
		c.Next++
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if reply, err := s.PostMainQuoting("p1", "jordanlee", "x", false, nil, ev.Next-1); err != nil || reply.Quote == nil || reply.Quote.Body != "FEN-3 → review" {
		t.Fatalf("quote of an event: %+v, %v", reply.Quote, err)
	}
}

func TestMainQuoteKeepsTheStart(t *testing.T) {
	s := testStore(t)
	long, _ := s.PostMain("p1", "owner", strings.Repeat("\u957f", MainQuoteRunes+50), true)
	m, err := s.PostMainQuoting("p1", "jordanlee", "ok", false, nil, long.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(m.Quote.Body)); n != MainQuoteRunes+1 || !strings.HasSuffix(m.Quote.Body, "…") {
		t.Fatalf("quote kept %d runes", n)
	}
}

func TestMainQuoteHTTPAndPrompt(t *testing.T) {
	s := testStore(t)
	p, err := s.CreateProject(Project{Name: "Nebula Run", Key: "NR", Color: "#6b7cff"})
	if err != nil {
		t.Fatal(err)
	}
	first, _ := s.PostMain(p.ID, "owner", "Two options:\nA or B", true)
	post := httptest.NewRequest("POST", "/v1/projects/"+p.ID+"/main/messages",
		strings.NewReader(`{"author":"jordanlee","body":"B please","quote":`+strconv.Itoa(first.ID)+`}`))
	post.Host = "board.fennec"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, post)
	var m MainMessage
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &m) != nil || m.Quote == nil || m.Quote.ID != first.ID {
		t.Fatalf("post: %d %s", w.Code, w.Body)
	}
	// The owner agent (and the history files) read which message it answers.
	var b strings.Builder
	FormatMainMessage(&b, m, "jordanlee #2", time.UTC)
	want := "jordanlee #2:\n(Replying to message #1 by the owner agent:)\n> Two options:\n> A or B\nB please\n"
	if !strings.Contains(b.String(), want) {
		t.Fatalf("formatted:\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestMainIgnoresLegacyQuoteTextField(t *testing.T) {
	s := testStore(t)
	p, err := s.CreateProject(Project{Name: "Nebula Run", Key: "NR", Color: "#6b7cff"})
	if err != nil {
		t.Fatal(err)
	}
	post := httptest.NewRequest("POST", "/v1/projects/"+p.ID+"/main/messages",
		strings.NewReader(`{"author":"jordanlee","body":"Let's prioritize this","quote_text":"Old Roadmap item"}`))
	post.Host = "board.fennec"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, post)
	var m MainMessage
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &m) != nil || m.Quote != nil {
		t.Fatalf("post: %d %s", w.Code, w.Body)
	}
}

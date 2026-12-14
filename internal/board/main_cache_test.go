package board

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestMainCacheHitAndShallowCloneIsolation(t *testing.T) {
	s := Store{Home: t.TempDir(), Role: "cloud"}
	p, err := s.CreateProject(Project{Name: "CacheTest", Key: "CT"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostMainWithClientID(p.ID, "you", "hello", false, nil, 0, "cid-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NoteMainEvents(p.ID); err != nil {
		t.Fatal(err)
	}

	first, err := s.Main(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Messages) != 1 || first.Messages[0].Body != "hello" {
		t.Fatalf("unexpected initial messages: %+v", first.Messages)
	}
	// Mutate every returned slice and map; cached entry must stay intact.
	first.Messages[0].Body = "mutated"
	first.Messages = append(first.Messages, MainMessage{ID: 999, Body: "injected"})
	if first.ClientMessages != nil {
		first.ClientMessages["injected"] = "2026-01-01"
	}
	if first.Ends != nil {
		first.Ends["999"] = "injected"
	}

	second, err := s.Main(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Messages) != 1 || second.Messages[0].Body != "hello" {
		t.Fatalf("cached channel was mutated: %+v", second.Messages)
	}
	if _, leaked := second.ClientMessages["injected"]; leaked {
		t.Fatal("cached ClientMessages map was mutated")
	}
	if _, leaked := second.Ends["999"]; leaked {
		t.Fatal("cached Ends map was mutated")
	}

	// A new write must invalidate the cache immediately.
	if _, err := s.PostMain(p.ID, "you", "second", false); err != nil {
		t.Fatal(err)
	}
	third, err := s.Main(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(third.Messages) != 2 || third.Messages[1].Body != "second" {
		t.Fatalf("cache did not reflect new write: %+v", third.Messages)
	}
}

func TestCloseStaleFormsMemoizedAndClosesImmediately(t *testing.T) {
	s := Store{Home: t.TempDir(), Role: "cloud"}
	p, req := needsYouRequest(t, s, "Need input")
	formMsg, err := s.PostForm(p.ID, "Pick one", MessageForm{
		Kind:   "decision",
		Number: req.Number,
	})
	if err != nil {
		t.Fatal(err)
	}

	c, err := s.Main(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := mainChannels.Load(s.MainDir(p.ID))
	if !ok {
		t.Fatal("expected cached main entry")
	}
	cm := entry.(*cachedMain)
	if !cm.hasPendingInteractive || !cm.staleChecked {
		t.Fatalf("expected hasPendingInteractive=true and staleChecked=true, got %+v", cm)
	}
	if got := c.Messages[len(c.Messages)-1].Form.State; got != "pending" {
		t.Fatalf("expected pending form, got %q", got)
	}

	// Resolving the linked request within the same millisecond must still close
	// the pending form on the very next s.Main call.
	if _, err := s.Change(p.ID, req.Number, Resolved); err != nil {
		t.Fatal(err)
	}
	after, err := s.Main(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var closedState string
	for _, m := range after.Messages {
		if m.ID == formMsg.ID && m.Form != nil {
			closedState = m.Form.State
		}
	}
	if closedState != "closed" {
		t.Fatalf("expected stale form to close immediately after resolve, got %q", closedState)
	}
	entry2, ok := mainChannels.Load(s.MainDir(p.ID))
	if !ok || entry2.(*cachedMain).hasPendingInteractive {
		t.Fatal("expected hasPendingInteractive=false after closing last pending form")
	}
}

func TestWaitMainAndWaitMainHeadsWakeOnExternalChannelReplace(t *testing.T) {
	s := Store{Home: t.TempDir(), Role: "cloud"}
	p1, err := s.CreateProject(Project{Name: "ExtOne", Key: "E1"})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := s.CreateProject(Project{Name: "ExtTwo", Key: "E2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostMain(p1.ID, "you", "initial", false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PostMain(p2.ID, "you", "untouched", false); err != nil {
		t.Fatal(err)
	}

	c1, err := s.Main(p1.ID)
	if err != nil {
		t.Fatal(err)
	}
	heads, err := s.WaitMainHeads(context.Background(), "", 0)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate another process replacing channel.json via atomic rename without
	// invoking notifyChanged().
	externalWrite := func(body string) {
		raw, err := s.readMainUncached(p1.ID)
		if err != nil {
			t.Errorf("readMainUncached: %v", err)
			return
		}
		raw.Messages = append(raw.Messages, MainMessage{
			ID:     raw.Next,
			Author: "you",
			Body:   body,
			At:     time.Now(),
		})
		raw.Next++
		data, err := json.Marshal(raw)
		if err != nil {
			t.Errorf("marshal: %v", err)
			return
		}
		tmp := filepath.Join(s.MainDir(p1.ID), ".external.tmp")
		if err := os.WriteFile(tmp, data, 0600); err != nil {
			t.Errorf("write tmp: %v", err)
			return
		}
		if err := os.Rename(tmp, s.mainPath(p1.ID)); err != nil {
			t.Errorf("rename: %v", err)
		}
	}

	waitMainDone := make(chan MainChannel, 1)
	go func() {
		got, err := s.WaitMain(context.Background(), p1.ID, c1.Stamp(), 5*time.Second)
		if err != nil {
			t.Errorf("WaitMain: %v", err)
		}
		waitMainDone <- got
	}()

	waitHeadsDone := make(chan MainHeads, 1)
	go func() {
		got, err := s.WaitMainHeads(context.Background(), heads.Stamp, 5*time.Second)
		if err != nil {
			t.Errorf("WaitMainHeads: %v", err)
		}
		waitHeadsDone <- got
	}()

	time.Sleep(60 * time.Millisecond)
	wrote := time.Now()
	externalWrite("from external process")

	gotMain := <-waitMainDone
	if lag := time.Since(wrote); lag > time.Second {
		t.Fatalf("WaitMain took %s to wake on external write", lag)
	}
	if gotMain.Next != c1.Next+1 {
		t.Fatalf("WaitMain Next = %d, want %d", gotMain.Next, c1.Next+1)
	}

	gotHeads := <-waitHeadsDone
	if lag := time.Since(wrote); lag > time.Second {
		t.Fatalf("WaitMainHeads took %s to wake on external write", lag)
	}
	if gotHeads.Heads[p1.ID].Next != c1.Next+1 {
		t.Fatalf("WaitMainHeads p1 Next = %d, want %d", gotHeads.Heads[p1.ID].Next, c1.Next+1)
	}
	if gotHeads.Heads[p2.ID].Preview != "untouched" {
		t.Fatalf("WaitMainHeads p2 Preview = %q, want untouched", gotHeads.Heads[p2.ID].Preview)
	}
}

func TestWatcherReusesHandlerAndRowCache(t *testing.T) {
	home := t.TempDir()
	s := Store{Home: home, Role: "cloud"}
	p, err := s.CreateProject(Project{Name: "WatchCache", Key: "WC"})
	if err != nil {
		t.Fatal(err)
	}
	r1, err := s.CreateRequest(p.ID, "you", "First", "one")
	if err != nil {
		t.Fatal(err)
	}
	r2, err := s.CreateRequest(p.ID, "you", "Second", "two")
	if err != nil {
		t.Fatal(err)
	}

	w := &watcher{store: s, handler: s.Handler(), out: io.Discard, rows: map[int]string{}, rowCache: map[int]cachedWatchRow{}}
	initialHandler := reflect.ValueOf(w.handler).Pointer()
	w.subscribe(watchSub{Project: p.ID})
	sent, err := w.scan()
	if err != nil || !sent {
		t.Fatalf("initial scan: sent=%v err=%v", sent, err)
	}
	if reflect.ValueOf(w.handler).Pointer() != initialHandler {
		t.Fatal("watcher replaced cached http.Handler")
	}
	if len(w.rowCache) != 2 {
		t.Fatalf("expected 2 cached rows, got %d", len(w.rowCache))
	}
	cachedR1 := w.rowCache[r1.Number]
	cachedR2 := w.rowCache[r2.Number]

	// Unchanged scan sends nothing and preserves cached rows.
	sent, err = w.scan()
	if err != nil || sent {
		t.Fatalf("unchanged scan: sent=%v err=%v", sent, err)
	}
	if w.rowCache[r1.Number].digest != cachedR1.digest || w.rowCache[r2.Number].digest != cachedR2.digest {
		t.Fatal("unchanged scan altered row cache")
	}

	// Updating only r2 updates only r2's cache entry while keeping r1's cached key/digest.
	if _, err := s.Reply(p.ID, r2.Number, "you", "", "updated"); err != nil {
		t.Fatal(err)
	}
	sent, err = w.scan()
	if err != nil || !sent {
		t.Fatalf("updated scan: sent=%v err=%v", sent, err)
	}
	if w.rowCache[r1.Number].key != cachedR1.key || w.rowCache[r1.Number].digest != cachedR1.digest {
		t.Fatal("r1 cache entry unexpectedly changed")
	}
	if w.rowCache[r2.Number].key == cachedR2.key || w.rowCache[r2.Number].digest == cachedR2.digest {
		t.Fatal("r2 cache entry did not update after reply")
	}
}

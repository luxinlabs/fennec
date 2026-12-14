package updater

import (
	"context"
	"math/rand"
	"net/http"
	"testing"
	"time"

	"fennec/internal/proptest"
)

// A fresh status read starts a new check exactly when automatic updates are
// on, the last check is older than FreshAfter, and it either found the latest
// version or failed with a retryable error.
func TestPropertyFreshStatusRetriesStaleLatestAndRetryableErrors(t *testing.T) {
	iteration := 0
	proptest.Run(t, 24, func(t *testing.T, r *rand.Rand) {
		feed := proptest.Pick(r, "latest", "failing", "failing", "newer")
		auto := r.Intn(4) > 0
		age := time.Duration(r.Intn(int(2*FreshAfter/time.Second))) * time.Second
		if iteration++; iteration%4 == 1 {
			auto, feed, age = true, "failing", FreshAfter+age
		}
		checked := make(chan struct{}, 4)
		client := &http.Client{Transport: feedTransport(func(*http.Request) (*http.Response, error) {
			checked <- struct{}{}
			switch feed {
			case "latest":
				return feedResponse(200, completeFeed("0.2.100")), nil
			case "newer":
				return feedResponse(200, completeFeed("0.3.0")), nil
			}
			return feedResponse(503, "unavailable"), nil
		})}
		s := NewService(Config{Current: "0.2.100", Feed: func() string { return "https://example.com/feed.json" }, Arch: "arm64", HTTPClient: client, AutoEnabled: func() bool { return auto }})
		s.Check(context.Background(), false)
		<-checked
		s.mu.Lock()
		s.askedAt = time.Now().Add(-age)
		s.mu.Unlock()
		want := auto && feed != "newer" && age >= FreshAfter
		s.Snapshot(context.Background(), true)
		wait := 10 * time.Millisecond
		if want {
			wait = 5 * time.Second
		}
		select {
		case <-checked:
			if !want {
				t.Fatalf("feed %s age %v auto %v: checked again", feed, age, auto)
			}
		case <-time.After(wait):
			if want {
				t.Fatalf("feed %s age %v auto %v: not checked again", feed, age, auto)
			}
		}
	})
}

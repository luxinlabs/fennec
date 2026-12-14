package updater

import (
	"context"
	"fmt"
	"math/rand"
	"net/http"
	"testing"

	"fennec/internal/proptest"
)

// Any failure of the official feed is answered by the fallback feed with one
// extra request, while a custom feed never falls back and a working feed is
// never asked twice.
func TestPropertyOfficialFeedFailuresUseTheFallback(t *testing.T) {
	proptest.Run(t, 200, func(t *testing.T, r *rand.Rand) {
		outcomes := []string{"ok", "status", "network", "garbage"}
		primary, fallback := proptest.Pick(r, outcomes...), proptest.Pick(r, outcomes...)
		feedURL := proptest.Pick(r, DefaultFeedURL, DefaultFeedURL, "https://example.com/"+proptest.Word(r, 8)+".json")
		versions := map[string]string{feedURL: fmt.Sprintf("0.%d.%d", 5+r.Intn(5), r.Intn(100)), DefaultFallbackFeedURL: fmt.Sprintf("1.%d.%d", r.Intn(5), r.Intn(100))}
		var requests []string
		client := &http.Client{Transport: feedTransport(func(request *http.Request) (*http.Response, error) {
			url := request.URL.String()
			requests = append(requests, url)
			outcome := fallback
			if url == feedURL {
				outcome = primary
			} else if url != DefaultFallbackFeedURL {
				t.Fatalf("unexpected request %s", url)
			}
			switch outcome {
			case "ok":
				return feedResponse(200, completeFeed(versions[url])), nil
			case "status":
				return feedResponse(proptest.Pick(r, 301, 403, 404, 429, 500, 502, 503), "unavailable"), nil
			case "network":
				return nil, fmt.Errorf("network unavailable")
			default:
				return feedResponse(200, proptest.Pick(r, "<html>", `{"version":`, "")), nil
			}
		})}
		release, err := fetchLatestForArch(context.Background(), client, feedURL, "arm64")
		switch {
		case primary == "ok":
			if err != nil || release.Version != versions[feedURL] || len(requests) != 1 {
				t.Fatalf("working %s: release=%+v err=%v requests=%v", feedURL, release, err, requests)
			}
		case feedURL != DefaultFeedURL:
			if err == nil || len(requests) != 1 {
				t.Fatalf("custom feed %s failing by %s: release=%+v err=%v requests=%v", feedURL, primary, release, err, requests)
			}
		case fallback == "ok":
			if err != nil || release.Version != versions[DefaultFallbackFeedURL] || len(requests) != 2 {
				t.Fatalf("official feed failing by %s: release=%+v err=%v requests=%v", primary, release, err, requests)
			}
		default:
			if err == nil || len(requests) != 2 {
				t.Fatalf("both feeds failing by %s and %s: release=%+v err=%v requests=%v", primary, fallback, release, err, requests)
			}
		}
	})
}

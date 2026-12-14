package updater

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type feedTransport func(*http.Request) (*http.Response, error)

func (transport feedTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func feedResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestOfficialFeedFallback(t *testing.T) {
	for _, status := range []int{403, 429, 500, 0} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var requests []string
			checksum := strings.Repeat("a", 64)
			client := &http.Client{Transport: feedTransport(func(request *http.Request) (*http.Response, error) {
				requests = append(requests, request.URL.String())
				switch request.URL.String() {
				case DefaultFeedURL:
					if status == 0 {
						return nil, fmt.Errorf("network unavailable")
					}
					return feedResponse(status, "rate limited"), nil
				case DefaultFallbackFeedURL:
					return feedResponse(200, `{"version":"0.5.38","assets":{"Fennec-0.5.38-macos-arm64.zip":{"url":"https://runfennec.com/download/fennec/v0.5.38/Fennec-0.5.38-macos-arm64.zip"},"SHA256SUMS":{"url":"https://runfennec.com/download/fennec/v0.5.38/SHA256SUMS"}}}`), nil
				case DefaultR2BaseURL + "/v0.5.38/SHA256SUMS":
					return feedResponse(200, checksum+"  Fennec-0.5.38-macos-arm64.zip\n"), nil
				default:
					t.Fatalf("unexpected request %s", request.URL)
					return nil, fmt.Errorf("unexpected request")
				}
			})}
			release, err := fetchLatestForArch(context.Background(), client, DefaultFeedURL, "arm64")
			if err != nil {
				t.Fatal(err)
			}
			asset := release.Assets[AppAssetName(release.Version, "arm64")]
			if !Newer(release.Version, "0.5.35") || asset.SHA256 != checksum || len(requests) != 3 {
				t.Fatalf("release=%+v asset=%+v requests=%v", release, asset, requests)
			}
		})
	}
}

func TestPrimaryR2FeedWithGitHubForbidden(t *testing.T) {
	githubCalls := 0
	client := &http.Client{Transport: feedTransport(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host == "api.github.com" || request.URL.Host == "github.com" {
			githubCalls++
			return feedResponse(403, "GitHub forbidden"), nil
		}
		if request.URL.String() != DefaultFeedURL {
			t.Fatalf("unexpected request: %s", request.URL)
		}
		return feedResponse(200, `{"version":"0.5.38","assets":{"Fennec-0.5.38-macos-arm64.zip":{"url":"https://runfennec.com/download/fennec/v0.5.38/Fennec-0.5.38-macos-arm64.zip","sha256":"`+strings.Repeat("a", 64)+`"}}}`), nil
	})}
	service := NewService(Config{
		Current: "0.5.35", Arch: "arm64", HTTPClient: client,
		Feed: func() string { return DefaultFeedURL },
	})
	snapshot := service.Check(context.Background(), false)
	if snapshot.Latest != "0.5.38" || snapshot.Error != "" || githubCalls != 0 {
		t.Fatalf("snapshot=%+v GitHub requests=%d", snapshot, githubCalls)
	}
}

func TestFeedFallbackBoundaries(t *testing.T) {
	for _, scenario := range []string{"success", "custom", "cancelled", "both fail"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			feedURL := DefaultFeedURL
			if scenario == "custom" {
				feedURL = "https://example.com/feed"
			}
			calls := 0
			client := &http.Client{Transport: feedTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				if scenario == "success" {
					return feedResponse(200, completeFeed("0.5.38")), nil
				}
				if scenario == "cancelled" {
					cancel()
					return nil, ctx.Err()
				}
				return feedResponse(403, "forbidden"), nil
			})}
			_, err := fetchLatestForArch(ctx, client, feedURL, "arm64")
			if scenario == "success" && err != nil || scenario != "success" && err == nil {
				t.Fatalf("unexpected error: %v", err)
			}
			wantCalls := 1
			if scenario == "both fail" {
				wantCalls = 2
				if !strings.Contains(err.Error(), "R2 update feed") || !strings.Contains(err.Error(), "fallback update feed") {
					t.Fatal(err)
				}
			}
			if calls != wantCalls {
				t.Fatalf("requests=%d, want %d", calls, wantCalls)
			}
		})
	}
}

func TestFeedFallbackAfterTimeout(t *testing.T) {
	client := &http.Client{Timeout: 20 * time.Millisecond, Transport: feedTransport(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == DefaultFeedURL {
			deadline, ok := request.Context().Deadline()
			if !ok || time.Until(deadline) > 10*time.Second {
				t.Fatal("primary feed must reserve time for fallback")
			}
			<-request.Context().Done()
			return nil, request.Context().Err()
		}
		return feedResponse(200, completeFeed("0.5.38")), nil
	})}
	release, err := fetchLatestForArch(context.Background(), client, DefaultFeedURL, "arm64")
	if err != nil || release.Version != "0.5.38" {
		t.Fatalf("release=%+v error=%v", release, err)
	}
}

func TestLiveFeedFallback(t *testing.T) {
	if os.Getenv("FENNEC_LIVE_UPDATE_FALLBACK") != "1" {
		t.Skip("requires the published mirror endpoint")
	}
	githubCalls := 0
	client := &http.Client{Timeout: 30 * time.Second, Transport: feedTransport(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host == "api.github.com" {
			githubCalls++
			return feedResponse(http.StatusForbidden, "simulated GitHub rate limit"), nil
		}
		return http.DefaultTransport.RoundTrip(request)
	})}
	release, err := fetchLatestForArch(context.Background(), client, DefaultFeedURL, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	asset := release.Assets[AppAssetName(release.Version, "arm64")]
	if githubCalls != 0 || !Newer(release.Version, "0.5.35") || asset.SHA256 == "" {
		t.Fatalf("GitHub calls=%d release=%+v asset=%+v", githubCalls, release, asset)
	}
	t.Logf("GitHub blocked; live R2 release %s, archive %s, SHA256 %s", release.Version, asset.URL, asset.SHA256)
	service := NewService(Config{
		Current: "0.5.35", Arch: "arm64", HTTPClient: client,
		Feed: func() string { return DefaultFeedURL },
	})
	snapshot := service.Check(context.Background(), false)
	if !Newer(snapshot.Latest, "0.5.35") || snapshot.Error != "" || githubCalls != 0 {
		t.Fatalf("update check failed: %+v", snapshot)
	}
	t.Logf("update.check(download=false): %+v", snapshot)
}

// TestRateLimitedR2ChecksumsFallBackToGitHub: when runfennec.com answers 429
// for SHA256SUMS (the download rate limit, FEN-876), the feed's fallback_urls
// give the GitHub copy, so the update keeps its verified digest, and the ZIP
// keeps GitHub as its download fallback.
func TestRateLimitedR2ChecksumsFallBackToGitHub(t *testing.T) {
	checksum := strings.Repeat("b", 64)
	github := "https://github.com/runta-dev/fennec/releases/download/v0.5.40/"
	var requests []string
	client := &http.Client{Transport: feedTransport(func(request *http.Request) (*http.Response, error) {
		requests = append(requests, request.URL.String())
		switch request.URL.String() {
		case DefaultFeedURL:
			return feedResponse(200, `{"version":"0.5.40","assets":{`+
				`"Fennec-0.5.40-macos-arm64.zip":{"url":"https://runfennec.com/download/fennec/v0.5.40/Fennec-0.5.40-macos-arm64.zip","fallback_urls":["`+github+`Fennec-0.5.40-macos-arm64.zip"]},`+
				`"SHA256SUMS":{"url":"https://runfennec.com/download/fennec/v0.5.40/SHA256SUMS","fallback_urls":["`+github+`SHA256SUMS"]}}}`), nil
		case DefaultR2BaseURL + "/v0.5.40/SHA256SUMS":
			return feedResponse(429, "Too many requests; retry later\n"), nil
		case github + "SHA256SUMS":
			return feedResponse(200, checksum+"  Fennec-0.5.40-macos-arm64.zip\n"), nil
		default:
			t.Fatalf("unexpected request %s", request.URL)
			return nil, fmt.Errorf("unexpected request")
		}
	})}
	release, err := fetchLatestForArch(context.Background(), client, DefaultFeedURL, "arm64")
	if err != nil {
		t.Fatal(err)
	}
	asset := release.Assets[AppAssetName("0.5.40", "arm64")]
	if asset.SHA256 != checksum || len(requests) != 3 {
		t.Fatalf("asset=%+v requests=%v", asset, requests)
	}
	if urls := assetURLs(asset); len(urls) != 2 || urls[1] != github+"Fennec-0.5.40-macos-arm64.zip" {
		t.Fatalf("download URLs = %v", urls)
	}
}

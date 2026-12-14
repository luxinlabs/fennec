package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"fennec/internal/telemetry"
)

func completeFeed(version string) string {
	return fmt.Sprintf(`{"version":%q,"assets":{%q:{"url":"https://example.com/app.zip","sha256":%q}}}`,
		version, AppAssetName(version, "arm64"), strings.Repeat("a", 64))
}

func checksumFeed() string {
	return `{"version":"0.5.63","assets":{"Fennec-0.5.63-macos-arm64.zip":{"url":"https://example.com/app.zip"},"SHA256SUMS":{"url":"https://example.com/SHA256SUMS"}}}`
}

func TestChecksumFailuresUseOfficialFeedFallback(t *testing.T) {
	for _, scenario := range []string{"timeout", "404", "missing entry", "invalid digest", "missing checksum asset", "missing ZIP", "missing URL", "invalid inline digest"} {
		t.Run(scenario, func(t *testing.T) {
			var requests []string
			client := &http.Client{Transport: feedTransport(func(r *http.Request) (*http.Response, error) {
				requests = append(requests, r.URL.String())
				switch r.URL.String() {
				case DefaultFeedURL:
					body := checksumFeed()
					switch scenario {
					case "missing checksum asset":
						body = `{"version":"0.5.63","assets":{"Fennec-0.5.63-macos-arm64.zip":{"url":"https://example.com/app.zip"}}}`
					case "missing ZIP":
						body = `{"version":"0.5.63","assets":{}}`
					case "missing URL":
						body = strings.Replace(completeFeed("0.5.63"), `"https://example.com/app.zip"`, `""`, 1)
					case "invalid inline digest":
						body = strings.Replace(completeFeed("0.5.63"), strings.Repeat("a", 64), "not-a-digest", 1)
					}
					return feedResponse(200, body), nil
				case "https://example.com/SHA256SUMS":
					switch scenario {
					case "timeout":
						return nil, context.DeadlineExceeded
					case "404":
						return feedResponse(404, "not found"), nil
					case "invalid digest":
						return feedResponse(200, "bad Fennec-0.5.63-macos-arm64.zip\n"), nil
					default:
						return feedResponse(200, strings.Repeat("a", 64)+" unrelated.zip\n"), nil
					}
				case DefaultFallbackFeedURL:
					return feedResponse(200, completeFeed("0.5.64")), nil
				default:
					t.Fatalf("must not download an archive: %s", r.URL)
					return nil, errors.New("unexpected request")
				}
			})}
			rel, err := fetchLatestForArch(context.Background(), client, DefaultFeedURL, "arm64")
			if err != nil || rel.Version != "0.5.64" || rel.Assets[AppAssetName(rel.Version, "arm64")].SHA256 == "" {
				t.Fatalf("release=%+v error=%v", rel, err)
			}
			fields := feedCheckFields(rel, err)
			if fields["update_source"] != "github" || fields["update_reason"] != "fallback" || fields["target_version"] != "0.5.64" || requests[len(requests)-1] != DefaultFallbackFeedURL {
				t.Fatalf("fields=%v requests=%v", fields, requests)
			}
		})
	}
}

func TestChecksumCauseAndClassification(t *testing.T) {
	for _, tc := range []struct {
		name, kind, reason string
		cause              error
	}{
		{"deadline", "timeout", "timeout", context.DeadlineExceeded},
		{"cancel", "canceled", "canceled", context.Canceled},
		{"network", "metadata", "request_failed", io.ErrUnexpectedEOF},
		{"status", "metadata", "http_status", feedHTTPError(404)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: feedTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return feedResponse(200, checksumFeed()), nil
				}
				if tc.name == "status" {
					return feedResponse(404, "private response"), nil
				}
				return nil, tc.cause
			})}
			rel, err := fetchLatestForArch(context.Background(), client, "https://custom.example/feed", "arm64")
			var detail *feedError
			if rel != nil || !errors.As(err, &detail) || !errors.Is(err, tc.cause) || calls != 2 || telemetry.ErrorKind(err) != tc.kind {
				t.Fatalf("release=%+v error=%v kind=%s calls=%d", rel, err, telemetry.ErrorKind(err), calls)
			}
			fields := feedCheckFields(rel, err)
			if fields["update_source"] != "custom" || fields["update_stage"] != "checksum" || fields["update_reason"] != tc.reason || fields["target_version"] != "0.5.63" {
				t.Fatal(fields)
			}
		})
	}
}

func TestChecksumMissingEntryTriesNextChecksumMirror(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: feedTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			return feedResponse(200, strings.Replace(checksumFeed(), `"url":"https://example.com/SHA256SUMS"`, `"url":"https://example.com/SHA256SUMS","fallback_urls":["https://mirror.example/SHA256SUMS"]`, 1)), nil
		}
		if calls == 2 {
			return feedResponse(200, strings.Repeat("a", 64)+" another.zip\n"), nil
		}
		return feedResponse(200, strings.Repeat("b", 64)+" Fennec-0.5.63-macos-arm64.zip\n"), nil
	})}
	rel, err := fetchLatestForArch(context.Background(), client, DefaultFeedURL, "arm64")
	if err != nil || calls != 3 || rel.Assets[AppAssetName(rel.Version, "arm64")].SHA256 != strings.Repeat("b", 64) || rel.check.Source != "r2" {
		t.Fatalf("release=%+v error=%v calls=%d", rel, err, calls)
	}
}

func TestChecksumFallbackPreservesBothErrorsAndFinalClassification(t *testing.T) {
	client := &http.Client{Transport: feedTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == DefaultFallbackFeedURL {
			return feedResponse(404, "not found"), nil
		}
		if r.URL.String() == DefaultFeedURL {
			return feedResponse(200, checksumFeed()), nil
		}
		return nil, context.DeadlineExceeded
	})}
	rel, err := fetchLatestForArch(context.Background(), client, DefaultFeedURL, "arm64")
	var fallback *feedFallbackError
	if rel != nil || !errors.As(err, &fallback) || !errors.Is(fallback.Primary, context.DeadlineExceeded) || !errors.Is(fallback.Final, feedHTTPError(404)) || telemetry.ErrorKind(err) != "metadata" {
		t.Fatalf("release=%+v error=%v kind=%s", rel, err, telemetry.ErrorKind(err))
	}
	fields := feedCheckFields(rel, err)
	if fields["update_source"] != "github" || fields["update_reason"] != "http_status" || fields["status"] != 404 {
		t.Fatal(fields)
	}
}

func TestChecksumCallerBudgetStopsFallback(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(fmt.Sprint(canceled), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			calls := 0
			client := &http.Client{Transport: feedTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return feedResponse(200, checksumFeed()), nil
				}
				if canceled {
					cancel()
				}
				<-r.Context().Done()
				return nil, r.Context().Err()
			})}
			rel, err := fetchLatestForArch(ctx, client, DefaultFeedURL, "arm64")
			want := context.DeadlineExceeded
			if canceled {
				want = context.Canceled
			}
			if rel != nil || !errors.Is(err, want) || calls != 2 {
				t.Fatalf("release=%+v error=%v calls=%d", rel, err, calls)
			}
		})
	}
}

func TestFeedFallbackSharesTotalBudget(t *testing.T) {
	var primaryDeadline time.Time
	started := time.Now()
	client := &http.Client{Transport: feedTransport(func(r *http.Request) (*http.Response, error) {
		deadline, ok := r.Context().Deadline()
		if !ok {
			t.Fatal("all feed requests must have a deadline")
		}
		if r.URL.String() == DefaultFeedURL {
			primaryDeadline = deadline
			if deadline.After(started.Add(11 * time.Second)) {
				t.Fatal("primary budget exceeds ten seconds")
			}
			return nil, context.DeadlineExceeded
		}
		if !deadline.After(primaryDeadline) || deadline.After(started.Add(31*time.Second)) {
			t.Fatal("fallback must use the remaining total budget")
		}
		return feedResponse(200, completeFeed("0.5.63")), nil
	})}
	if _, err := fetchLatestForArch(context.Background(), client, DefaultFeedURL, "arm64"); err != nil {
		t.Fatal(err)
	}
}

func TestFeedMetadataDiagnosticsDoNotLeak(t *testing.T) {
	for _, version := range []string{"0.5.63", "0.5.63-dev.private", "0.5.63+private", "0.5.63\n", "https://private.example"} {
		err := newFeedError("checksum", "request_failed", version, errors.New("https://private.example /Users/private secret"))
		err.Check.Source = "r2"
		fields := feedCheckFields(nil, err)
		_, sent := fields["target_version"]
		if sent != (version == "0.5.63") {
			t.Fatal(fields)
		}
		body, _ := json.Marshal(fields)
		if strings.Contains(string(body), "private") || strings.Contains(string(body), "secret") {
			t.Fatalf("private cause leaked: %s", body)
		}
	}
	// A syntax error is metadata here, not the generic decode category.
	_, err := decodeReleaseFeed(context.Background(), http.DefaultClient, []byte(`{"version":`), "arm64")
	if telemetry.ErrorKind(err) != "metadata" {
		t.Fatal(err)
	}
}

func TestFeedRequiresOnlyRequestedArchitecture(t *testing.T) {
	body := strings.Replace(completeFeed("0.5.63"), `"assets":{`, `"assets":{"Fennec-0.5.63-macos-amd64.zip":{},`, 1)
	rel, err := decodeReleaseFeed(context.Background(), http.DefaultClient, []byte(body), "arm64")
	if err != nil || rel == nil {
		t.Fatal(err)
	}
	if _, err := decodeReleaseFeed(context.Background(), http.DefaultClient, []byte(body), "amd64"); err == nil {
		t.Fatal("incomplete target architecture must not succeed")
	}
	fields := feedCheckFields(nil, withFeedSource(newFeedError("checksum", "missing_digest", "0.5.63", errors.New("missing")), "r2"))
	want := telemetry.Fields{"update_source": "r2", "update_stage": "checksum", "update_reason": "missing_digest", "target_version": "0.5.63"}
	if !reflect.DeepEqual(fields, want) {
		t.Fatal(fields)
	}
}

func TestServiceReportsChecksumFailureAsCheckWithoutStaging(t *testing.T) {
	t.Setenv("FENNEC_TELEMETRY", "")
	t.Setenv("DO_NOT_TRACK", "")
	var mu sync.Mutex
	var events []map[string]any
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var batch struct {
			Events []map[string]any `json:"events"`
		}
		if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
			t.Error(err)
		}
		mu.Lock()
		events = append(events, batch.Events...)
		mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer receiver.Close()
	telemetry.Configure(telemetry.Options{Home: t.TempDir(), Client: "menubar", Version: "0.5.63", URL: receiver.URL})
	defer telemetry.Configure(telemetry.Options{})
	client := &http.Client{Transport: feedTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == "https://custom.example/feed" {
			return feedResponse(200, checksumFeed()), nil
		}
		return feedResponse(404, "private response"), nil
	})}
	service := NewService(Config{Current: "0.5.61", Arch: "arm64", HTTPClient: client,
		Feed: func() string { return "https://custom.example/feed" },
		Transport: feedTransport(func(*http.Request) (*http.Response, error) {
			t.Error("incomplete metadata reached ZIP transport")
			return nil, errors.New("unexpected archive request")
		}),
	})
	if snap := service.Check(context.Background(), true); snap.State != "error" || !snap.Retry {
		t.Fatalf("incomplete feed accepted: %+v", snap)
	}
	telemetry.Flush(context.Background())
	mu.Lock()
	defer mu.Unlock()
	checks := 0
	for _, event := range events {
		if event["op"] == "update_download" || event["step"] == "download" {
			t.Fatalf("failure mislabeled as download: %v", event)
		}
		if event["op"] == "update_check" {
			checks++
			if event["error"] != "metadata" || event["outcome"] != "failed" || event["update_stage"] != "checksum" || event["target_version"] != "0.5.63" || event["status"] != float64(404) {
				t.Fatalf("wrong check diagnostics: %v", event)
			}
		}
	}
	if checks != 1 {
		t.Fatalf("got %d update_check completions", checks)
	}
}

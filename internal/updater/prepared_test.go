package updater

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fennec/internal/installation"
	"fennec/internal/uninstall"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type preparedFixture struct {
	applied, closed int
	fail            bool
	err             error
	errs            []error // per-Apply results; nil entry means success
}

type installationFixture struct{ *installation.Prepared }

func (p installationFixture) Apply(ctx context.Context) error {
	_, err := p.Prepared.Apply(ctx)
	return err
}

func TestServicePreparesAndPublishesRealInstallationCopy(t *testing.T) {
	r := newFullRelease(t)
	installed := installedOutsideTemp(t, "0.2.100")
	svc := NewService(Config{Bundle: installed, Current: "0.2.100", Arch: "arm64",
		Feed: func() string { return r.URL + "/latest" }, HTTPClient: r.Client(), Transport: r.Client().Transport, VerifySigner: acceptSigner,
		PrepareUpdate: func(ctx context.Context, source, dest string) (PreparedUpdate, error) {
			ops := installation.SystemOperations()
			ops.StopUI, ops.OpenUI = nil, nil
			ops.Verify = func(context.Context, string) error { return nil }
			ops.Copy = func(_ context.Context, source, dest string) error { return os.CopyFS(dest, os.DirFS(source)) }
			prepared, err := installation.Prepare(ctx, source, dest, true, ops)
			if err != nil {
				return nil, err
			}
			return installationFixture{prepared}, nil
		},
	})
	defer svc.closePrepared()
	ctx := context.Background()
	if snap := svc.Check(ctx, true); snap.State != "ready" {
		t.Fatalf("preparation failed: %+v", snap)
	}
	if filepath.Ext(svc.staged) == ".app" {
		t.Fatal("downloaded source retained app extension")
	}
	if _, err := svc.Install(ctx); err != nil {
		t.Fatal(err)
	}
	if got := BundleVersion(installed); got != "0.2.200" {
		t.Fatalf("published version = %q", got)
	}
	content, err := os.ReadFile(filepath.Join(installed, "Contents/MacOS/fen"))
	if err != nil || string(content) != "#!/bin/sh\necho Fennec 0.2.200\n#"+strings.Repeat("x", 32768)+"\n" {
		t.Fatalf("published executable differs: %v", err)
	}
}

func TestServiceCleansAutoUpdateStagingOnSuccessAndFailure(t *testing.T) {
	t.Run("success removes staging without breaking swap", func(t *testing.T) {
		r := newFullRelease(t)
		installed := installedOutsideTemp(t, "0.2.100")
		stagingDir := filepath.Join(filepath.Dir(installed), ".fennec-autoupdate")
		svc := NewService(Config{
			Bundle:       installed,
			Current:      "0.2.100",
			Arch:         "arm64",
			Feed:         func() string { return r.URL + "/latest" },
			HTTPClient:   r.Client(),
			Transport:    r.Client().Transport,
			VerifySigner: acceptSigner,
			PrepareUpdate: func(ctx context.Context, source, dest string) (PreparedUpdate, error) {
				ops := installation.SystemOperations()
				ops.StopUI, ops.OpenUI = nil, nil
				ops.Verify = func(context.Context, string) error { return nil }
				ops.Copy = func(_ context.Context, source, dest string) error { return os.CopyFS(dest, os.DirFS(source)) }
				prepared, err := installation.Prepare(ctx, source, dest, true, ops)
				if err != nil {
					return nil, err
				}
				return installationFixture{prepared}, nil
			},
		})
		defer svc.closePrepared()
		ctx := context.Background()
		if snap := svc.Check(ctx, true); snap.State != "ready" {
			t.Fatalf("check failed: %+v", snap)
		}
		if _, err := svc.Install(ctx); err != nil {
			t.Fatal(err)
		}
		if got := BundleVersion(installed); got != "0.2.200" {
			t.Fatalf("published version = %q, want 0.2.200", got)
		}
		if _, err := os.Lstat(stagingDir); !os.IsNotExist(err) {
			t.Fatalf("leftover %s after successful update: %v", stagingDir, err)
		}
	})

	t.Run("prepare failure removes staging", func(t *testing.T) {
		r := newFullRelease(t)
		installed := installedOutsideTemp(t, "0.2.100")
		stagingDir := filepath.Join(filepath.Dir(installed), ".fennec-autoupdate")
		svc := NewService(Config{
			Bundle:       installed,
			Current:      "0.2.100",
			Arch:         "arm64",
			Feed:         func() string { return r.URL + "/latest" },
			HTTPClient:   r.Client(),
			Transport:    r.Client().Transport,
			VerifySigner: acceptSigner,
			PrepareUpdate: func(context.Context, string, string) (PreparedUpdate, error) {
				return nil, errors.New("prepare failed")
			},
		})
		defer svc.closePrepared()
		if snap := svc.Check(context.Background(), true); snap.State != "error" {
			t.Fatalf("expected error state, got %+v", snap)
		}
		if _, err := os.Lstat(stagingDir); !os.IsNotExist(err) {
			t.Fatalf("leftover %s after prepare failure: %v", stagingDir, err)
		}
		if got := BundleVersion(installed); got != "0.2.100" {
			t.Fatalf("installed version changed on failure: %q", got)
		}
	})
}

func (p *preparedFixture) Apply(context.Context) error {
	p.applied++
	if len(p.errs) > 0 {
		idx := p.applied - 1
		if idx >= len(p.errs) {
			return p.errs[len(p.errs)-1]
		}
		return p.errs[idx]
	}
	if p.err != nil {
		return p.err
	}
	if p.fail {
		return errors.New("candidate changed")
	}
	return nil
}

func TestServiceDiscardsChangedPreparedCandidate(t *testing.T) {
	stage := filepath.Join(t.TempDir(), "stage", "staged-payload")
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	prepared := &preparedFixture{err: installation.ErrUnverifiedApplication}
	svc := NewService(Config{Bundle: filepath.Join(t.TempDir(), "Fennec.app"), Current: "0.2.100"})
	svc.state, svc.staged, svc.prepared = "ready", stage, prepared
	snap, err := svc.Install(context.Background())
	if !errors.Is(err, installation.ErrUnverifiedApplication) || snap.State != "error" || !snap.Retry || svc.staged != "" || svc.prepared != nil || prepared.closed != 1 {
		t.Fatalf("invalid candidate retained: %+v %v", snap, err)
	}
}

// fallbackService has a prepared candidate whose Apply returns applyErr and a
// minimal preparation that yields fresh.
func fallbackService(t *testing.T, applyErr error, fresh *preparedFixture) (*Service, *preparedFixture, *int, string) {
	t.Helper()
	stage := filepath.Join(t.TempDir(), "stage", "staged-payload")
	if err := os.MkdirAll(stage, 0700); err != nil {
		t.Fatal(err)
	}
	prepared := &preparedFixture{err: applyErr}
	calls := 0
	svc := NewService(Config{Bundle: filepath.Join(t.TempDir(), "Fennec.app"), Current: "0.2.100", Arch: "arm64",
		PrepareUpdate: func(context.Context, string, string) (PreparedUpdate, error) {
			t.Error("fallback ran warm preparation")
			return nil, errors.New("unexpected")
		},
		PrepareMinimal: func(_ context.Context, source, _ string) (PreparedUpdate, error) {
			calls++
			if filepath.Base(source) != "Fennec.app" {
				t.Errorf("fallback source %q", source)
			}
			return fresh, nil
		},
	})
	svc.state, svc.staged, svc.prepared = "ready", stage, prepared
	svc.latest = &Release{Version: "0.2.200", URL: "https://github.com/runta-dev/fennec/releases/tag/v0.2.200"}
	return svc, prepared, &calls, stage
}

func TestServiceFallsBackToFreshInstallOnSealOnlyFailure(t *testing.T) {
	sealOnly := errors.Join(installation.ErrUnverifiedApplication, installation.ErrSealOnlyChange)
	t.Run("fresh install succeeds", func(t *testing.T) {
		fresh := &preparedFixture{}
		svc, prepared, calls, _ := fallbackService(t, sealOnly, fresh)
		snap, err := svc.Install(context.Background())
		if err != nil || snap.State == "error" || snap.Error != "" || snap.Manual != "" {
			t.Fatalf("snap=%+v err=%v", snap, err)
		}
		if prepared.applied != 1 || prepared.closed != 1 || *calls != 1 || fresh.applied != 1 || fresh.closed != 1 || svc.staged != "" || svc.prepared != nil {
			t.Fatalf("prepared=%+v fresh=%+v calls=%d", prepared, fresh, *calls)
		}
	})
	t.Run("fresh install fails", func(t *testing.T) {
		fresh := &preparedFixture{err: sealOnly}
		svc, prepared, calls, stage := fallbackService(t, sealOnly, fresh)
		snap, err := svc.Install(context.Background())
		if !errors.Is(err, installation.ErrSealOnlyChange) || snap.State != "error" || !snap.Retry {
			t.Fatalf("snap=%+v err=%v", snap, err)
		}
		if *calls != 1 || fresh.applied != 1 || fresh.closed != 1 || prepared.closed != 1 || svc.prepared != nil || svc.staged != "" {
			t.Fatalf("prepared=%+v fresh=%+v calls=%d", prepared, fresh, *calls)
		}
		if snap.Manual != "https://runfennec.com/download/fennec/v0.2.200/Fennec-0.2.200-macos-arm64.dmg" {
			t.Fatalf("manual=%q", snap.Manual)
		}
		if snap.Error != "Update could not be installed automatically. Download the latest version to update." {
			t.Fatalf("error=%q", snap.Error)
		}
		if _, statErr := os.Stat(stage); !os.IsNotExist(statErr) {
			t.Fatal("failed fallback kept the stage")
		}
	})
	t.Run("transient install failure preserves clean ready snapshot for retry", func(t *testing.T) {
		fresh := &preparedFixture{}
		svc, prepared, calls, _ := fallbackService(t, errors.New("old UI could not be stopped"), fresh)
		snap, err := svc.Install(context.Background())
		if err == nil || snap.State != "ready" || snap.Error != "Could not install update" || !snap.Retry || snap.Manual == "" {
			t.Fatalf("install snap=%+v err=%v", snap, err)
		}
		if *calls != 0 || fresh.applied != 0 || prepared.applied != 1 || prepared.closed != 0 || svc.prepared == nil {
			t.Fatalf("prepared=%+v fresh=%+v calls=%d", prepared, fresh, *calls)
		}
		// Subsequent Snapshot polls (including from a manually reopened UI) must
		// see a clean ready state rather than a stale failure banner.
		after := svc.Snapshot(context.Background(), false)
		if after.State != "ready" || after.Error != "" || after.Manual != "" {
			t.Fatalf("persistent snapshot=%+v", after)
		}
		// Retrying the same prepared update succeeds once the transient error clears.
		prepared.err = nil
		retrySnap, retryErr := svc.Install(context.Background())
		if retryErr != nil || retrySnap.Error != "" || retrySnap.Manual != "" || prepared.applied != 2 || prepared.closed != 1 {
			t.Fatalf("retry snap=%+v err=%v prepared=%+v", retrySnap, retryErr, prepared)
		}
	})
	for name, final := range map[string]error{
		"codesign": errors.Join(installation.ErrUnverifiedApplication, installation.ErrCodesignFailed, errors.New("not signed")),
		"signer":   errors.Join(installation.ErrUnverifiedApplication, installation.ErrSignerMismatch),
		"material": fmt.Errorf("%w: %w", installation.ErrUnverifiedApplication, installation.ErrMaterialChange),
	} {
		t.Run(name+" never falls back", func(t *testing.T) {
			fresh := &preparedFixture{}
			svc, prepared, calls, _ := fallbackService(t, final, fresh)
			snap, err := svc.Install(context.Background())
			if !errors.Is(err, installation.ErrUnverifiedApplication) || *calls != 0 || fresh.applied != 0 || prepared.applied != 1 || prepared.closed != 1 {
				t.Fatalf("err=%v calls=%d prepared=%+v", err, *calls, prepared)
			}
			if snap.State != "error" || snap.Error != "Could not install update" || snap.Manual == "" || svc.staged != "" {
				t.Fatalf("snap=%+v", snap)
			}
		})
	}
}

func TestManualDownloadURL(t *testing.T) {
	for _, c := range []struct{ version, arch, want string }{
		{"0.2.200", "arm64", "https://runfennec.com/download/fennec/v0.2.200/Fennec-0.2.200-macos-arm64.dmg"},
		{"0.3.1", "amd64", "https://runfennec.com/download/fennec/v0.3.1/Fennec-0.3.1-macos-amd64.dmg"},
		{"0.2.300-nightly.20261203.0a52a4960abc", "arm64", "https://runfennec.com/download/fennec/v0.2.300-nightly.20261203.0a52a4960abc/Fennec-0.2.300-nightly.20261203.0a52a4960abc-macos-arm64.dmg"},
		{"v0.2.200", "arm64", ""},
		{"0.2.200-dev", "arm64", ""},
		{"0.2.200/../x", "arm64", ""},
		{"0.2.200", "386", ""},
		{"", "arm64", ""},
	} {
		if got := ManualDownloadURL(c.version, c.arch); got != c.want {
			t.Errorf("ManualDownloadURL(%q, %q) = %q, want %q", c.version, c.arch, got, c.want)
		}
	}
	svc := NewService(Config{Current: "0.2.100", Arch: "arm64"})
	svc.latest = &Release{Version: "0.2.200-dev", URL: "https://github.com/runta-dev/fennec/releases"}
	if got := svc.manualDownloadLocked(); got != svc.latest.URL {
		t.Fatalf("fallback manual URL %q", got)
	}
}

func (p *preparedFixture) Close() { p.closed++ }

func TestServiceIsNotReadyUntilPreparedCandidateFinishes(t *testing.T) {
	r := newFullRelease(t)
	installed := installedOutsideTemp(t, "0.2.100")
	entered, release := make(chan struct{}), make(chan struct{})
	prepared := &preparedFixture{}
	svc := NewService(Config{Bundle: installed, Current: "0.2.100", Arch: "arm64",
		Feed: func() string { return r.URL + "/latest" }, HTTPClient: r.Client(), Transport: r.Client().Transport,
		VerifySigner: acceptSigner,
		PrepareUpdate: func(ctx context.Context, source, dest string) (PreparedUpdate, error) {
			if _, err := uninstall.BundleID(source); err != nil {
				return nil, err
			}
			close(entered)
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-release:
				return prepared, nil
			}
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan Snapshot, 1)
	go func() { done <- svc.Check(ctx, true) }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("preflight was not called")
	}
	if snap := svc.Snapshot(ctx, false); snap.State != "downloading" {
		t.Fatalf("ready before preflight: %+v", snap)
	}
	if _, err := svc.Install(ctx); err == nil {
		t.Fatal("installation started during preparation")
	}
	close(release)
	select {
	case snap := <-done:
		if snap.State != "ready" {
			t.Fatalf("preparation did not become ready: %+v", snap)
		}
	case <-ctx.Done():
		t.Fatal("preparation stalled")
	}
	if _, err := svc.Install(ctx); err != nil {
		t.Fatal(err)
	}
	if prepared.applied != 1 || prepared.closed != 1 {
		t.Fatalf("unexpected lifecycle: %+v", prepared)
	}
}

func TestServiceAppliesPreparedCandidateWithoutRestaging(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "rejected"}[fail], func(t *testing.T) {
			stage := filepath.Join(t.TempDir(), "stage", "staged-payload")
			if err := os.MkdirAll(stage, 0700); err != nil {
				t.Fatal(err)
			}
			prepared := &preparedFixture{fail: fail}
			svc := NewService(Config{Bundle: filepath.Join(t.TempDir(), "Fennec.app"), Current: "0.2.100",
				ApplyUpdate: func(context.Context, string, string) error { t.Fatal("prepared install used legacy path"); return nil },
			})
			svc.state, svc.staged, svc.prepared = "ready", stage, prepared
			_, err := svc.Install(context.Background())
			if (err != nil) != fail || prepared.applied != 1 {
				t.Fatalf("apply: %v %+v", err, prepared)
			}
			if fail {
				if _, err := os.Stat(stage); err != nil {
					t.Fatal("failed install lost staged source")
				}
				if prepared.closed != 0 {
					t.Fatal("retry candidate closed prematurely")
				}
			} else if svc.prepared != nil || prepared.closed != 1 {
				t.Fatal("successful candidate not released")
			}
			svc.closePrepared()
			svc.closePrepared()
			if prepared.closed != 1 {
				t.Fatal("candidate cleanup not exactly once")
			}
		})
	}
}

func acceptSigner(context.Context, string, string) error { return nil }

// installedOutsideTemp creates an installed Fennec.app fixture outside
// os.TempDir: StuckReason treats temp locations as uninstalled staging paths.
func installedOutsideTemp(t *testing.T, version string) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	sandbox, err := os.MkdirTemp(home, ".fennec-updater-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(sandbox) })
	return createInstalledFixtureBundle(t, sandbox, version)
}

func newFullRelease(t *testing.T) *httptest.Server {
	t.Helper()
	archive := createTestBundleZip(t, "0.2.200")
	digest := sha256.Sum256(archive)
	name := AppAssetName("0.2.200", "arm64")
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/latest":
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"tag_name": "v0.2.200",
				"html_url": server.URL + "/release/v0.2.200",
				"assets":   []map[string]any{{"name": name, "browser_download_url": server.URL + "/app.zip", "size": len(archive), "digest": fmt.Sprintf("sha256:%x", digest)}},
			})
		case "/app.zip":
			_, _ = writer.Write(archive)
		default:
			t.Errorf("unexpected update request: %s", request.URL.Path)
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

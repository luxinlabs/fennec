package updater

import (
	"context"
	"errors"
	"fennec/internal/connectivity"
	"fennec/internal/installation"
	"fennec/internal/telemetry"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

const (
	// CheckInterval spaces background checks; one costs a single
	// unauthenticated GitHub API call (60 per hour per address).
	CheckInterval = 5 * time.Minute
	FreshAfter    = 5 * time.Minute
	// RetryAfterError retries a check that failed (offline, a release
	// being published) soon instead of a whole CheckInterval later.
	RetryAfterError = 5 * time.Minute
	rateWindow      = 5 * time.Second
)

type progressSample struct {
	at   time.Time
	done int64
}

// Snapshot is the public, UI/CLI-consumable state of the auto updater.
type Snapshot struct {
	State   string `json:"state"`             // "" | "checking" | "latest" | "found" | "downloading" | "ready" | "available" | "source" | "error"
	Current string `json:"current"`           // e.g. "0.2.11121023"
	Latest  string `json:"latest,omitempty"`  // e.g. "0.2.11121200"
	Notes   string `json:"notes,omitempty"`   // release notes markdown
	URL     string `json:"url,omitempty"`     // release web page
	Stuck   string `json:"stuck,omitempty"`   // why self-replacement is unavailable
	Step    string `json:"step,omitempty"`    // download | retry | verify | unpack | signature
	Done    int64  `json:"done,omitempty"`    // downloaded bytes
	Total   int64  `json:"total,omitempty"`   // bytes this update downloads
	Size    int64  `json:"size,omitempty"`    // bytes the update will download, when in found state
	Speed   int64  `json:"speed,omitempty"`   // bytes/sec over trailing 5s window
	Network bool   `json:"network,omitempty"` // true when download failed due to network
	Retry   bool   `json:"retry,omitempty"`   // true when user can retry download
	Error   string `json:"error,omitempty"`   // sanitized human-readable error
	Manual  string `json:"manual,omitempty"`  // release download to install by hand after a failed install
}

// Config configures the daemon-owned auto updater service.
type Config struct {
	Bundle        string
	Current       string
	Feed          func() string
	Arch          string
	HTTPClient    *http.Client
	Transport     http.RoundTripper
	Network       *connectivity.Monitor
	AutoEnabled   func() bool
	VerifySigner  func(ctx context.Context, installedBundle, candidateBundle string) error
	ApplyUpdate   func(ctx context.Context, stagedApp, destinationBundle string) error
	PrepareUpdate func(ctx context.Context, stagedApp, destinationBundle string) (PreparedUpdate, error)
	// PrepareMinimal prepares like PrepareUpdate without running the candidate
	// (no warm or service preparation). Install uses it, or PrepareUpdate when
	// nil, to copy and verify the staged download again when the prepared
	// candidate only changed in macOS metadata.
	PrepareMinimal func(ctx context.Context, stagedApp, destinationBundle string) (PreparedUpdate, error)
	CheckInterval  time.Duration
}

// PreparedUpdate keeps verified installation work out of the user click path.
// Apply must reject any changes to the candidate or installed destination.
type PreparedUpdate interface {
	Apply(context.Context) error
	Close()
}

// Service manages periodic background checks, staging, and transactional installation.
type Service struct {
	cfg Config

	mu         sync.Mutex
	state      string
	latest     *Release
	download   int64
	staged     string
	stuck      string
	step       string
	done       int64
	total      int64
	rates      []progressSample
	networkErr bool
	retryable  bool
	errText    string
	manual     string
	askedAt    time.Time
	installing bool
	prepared   PreparedUpdate
}

func NewService(cfg Config) *Service {
	if cfg.Current == "" {
		cfg.Current = BundleVersion(cfg.Bundle)
	}
	if cfg.Feed == nil {
		cfg.Feed = FeedURL
	}
	if cfg.Arch == "" {
		cfg.Arch = TargetArch()
	}
	if cfg.CheckInterval <= 0 {
		cfg.CheckInterval = CheckInterval
	}
	stuck := StuckReason(cfg.Bundle)
	return &Service{
		cfg:   cfg,
		stuck: stuck,
	}
}

// Start runs periodic background update checks while auto-update is enabled.
func (s *Service) Start(ctx context.Context) {
	if s.cfg.Bundle != "" && s.stuck == "" {
		CleanOldStaging(s.cfg.Bundle)
	}
	go func() {
		defer s.closePrepared()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		var reportedBlocked time.Time
		for ctx.Err() == nil {
			enabled := s.autoEnabled()
			online := s.cfg.Network == nil || s.cfg.Network.Online()
			if !enabled || !online {
				if time.Since(reportedBlocked) >= s.cfg.CheckInterval {
					step := "offline"
					if !enabled {
						step = "disabled"
					}
					telemetry.Record("update_state", telemetry.Fields{"step": step})
					reportedBlocked = time.Now()
				}
			} else {
				reportedBlocked = time.Time{}
				s.mu.Lock()
				since := time.Since(s.askedAt)
				due := s.askedAt.IsZero() || since >= s.cfg.CheckInterval || (s.state == "error" && s.retryable && since >= RetryAfterError)
				s.mu.Unlock()
				if due {
					_ = s.Check(ctx, true)
				}
			}
			var netChanged <-chan struct{}
			if s.cfg.Network != nil {
				netChanged = s.cfg.Network.Changes()
			}
			select {
			case <-ctx.Done():
				return
			case <-netChanged:
			case <-ticker.C:
			}
		}
	}()
}

func (s *Service) autoEnabled() bool {
	if s.cfg.AutoEnabled == nil {
		return true
	}
	return s.cfg.AutoEnabled()
}

// Snapshot returns the current public update state; if refreshStale is true and
// the cached "latest" state is older than FreshAfter, it triggers an async check.
func (s *Service) Snapshot(ctx context.Context, refreshStale bool) Snapshot {
	s.mu.Lock()
	stale := refreshStale && s.autoEnabled() && (s.state == "latest" || (s.state == "error" && s.retryable)) && time.Since(s.askedAt) >= FreshAfter
	snap := s.snapshotLocked(time.Now())
	s.mu.Unlock()
	if stale && (s.cfg.Network == nil || s.cfg.Network.Online()) {
		go func() { _ = s.Check(ctx, true) }()
	}
	return snap
}

func (s *Service) snapshotLocked(now time.Time) Snapshot {
	snap := Snapshot{
		State:   s.state,
		Current: s.cfg.Current,
		Stuck:   s.stuck,
		Step:    s.step,
		Done:    s.done,
		Total:   s.total,
		Network: s.networkErr,
		Retry:   s.retryable,
		Error:   s.errText,
		Manual:  s.manual,
	}
	if s.latest != nil {
		snap.Latest = s.latest.Version
		snap.Notes = s.latest.Notes
		snap.URL = s.latest.URL
		snap.Size = s.download
	}
	if s.state == "downloading" {
		snap.Speed = speedFromSamples(s.rates, s.done, now)
	}
	return snap
}

// Check queries the release feed and, when downloadIfFound is true and the
// bundle is replaceable in place, downloads and stages the update.
func (s *Service) Check(ctx context.Context, downloadIfFound bool) Snapshot {
	s.mu.Lock()
	if s.state == "checking" || s.state == "downloading" || s.installing {
		snap := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		return snap
	}
	if s.cfg.Network != nil && !s.cfg.Network.Online() {
		snap := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		return snap
	}
	s.state = "checking"
	s.errText = ""
	s.manual = ""
	s.networkErr = false
	s.retryable = false
	s.askedAt = time.Now()
	s.mu.Unlock()

	telemetry.Record("update_state", telemetry.Fields{"step": "checking"})
	started := time.Now()
	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	rel, err := fetchLatestForArch(checkCtx, s.cfg.HTTPClient, s.cfg.Feed(), s.cfg.Arch)
	var download int64
	if err == nil && Newer(rel.Version, s.cfg.Current) {
		download = rel.Assets[AppAssetName(rel.Version, s.cfg.Arch)].Size
	}
	cancel()
	telemetry.Operation("update_check", started, err, feedCheckFields(rel, err))

	s.mu.Lock()
	if err != nil {
		// Preserve an already staged update if a transient recheck failed.
		if s.staged != "" && s.latest != nil {
			if _, statErr := os.Stat(s.staged); statErr == nil {
				s.state = "ready"
				telemetry.Record("update_state", telemetry.Fields{"step": "waiting_for_install"})
				snap := s.snapshotLocked(time.Now())
				s.mu.Unlock()
				return snap
			}
		}
		s.state = "error"
		s.networkErr = s.cfg.Network != nil && !s.cfg.Network.Refresh()
		s.retryable = true
		s.errText = "Unable to check for updates"
		log.Printf("update check: %v", err)
		snap := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		return snap
	}

	// Keep an already staged newer/equal release if the CDN lagged behind.
	if s.latest != nil && Newer(s.latest.Version, rel.Version) {
		rel = s.latest
		download = s.download
	}
	if s.staged != "" && s.latest != nil && !Newer(rel.Version, s.latest.Version) {
		if _, statErr := os.Stat(s.staged); statErr == nil {
			if rel.Version == s.latest.Version && s.latest.Notes == "" && rel.Notes != "" {
				updated := *s.latest
				updated.Notes = rel.Notes
				s.latest = &updated
			}
			s.state = "ready"
			telemetry.Record("update_state", telemetry.Fields{"step": "waiting_for_install"})
			snap := s.snapshotLocked(time.Now())
			s.mu.Unlock()
			return snap
		}
		s.staged = ""
	}

	s.latest = rel
	s.download = download
	switch {
	case !Released(s.cfg.Current):
		telemetry.Record("update_state", telemetry.Fields{"step": "development-build"})
		if Newer(rel.Version, s.cfg.Current) {
			s.state = "available"
			if s.stuck == "" {
				s.stuck = "development-build"
			}
		} else {
			s.state = "source"
		}
		snap := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		return snap
	case !Newer(rel.Version, s.cfg.Current):
		s.state = "latest"
		telemetry.Record("update_state", telemetry.Fields{"step": "latest"})
		snap := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		return snap
	case s.cfg.Bundle == "" || s.stuck != "":
		s.state = "available"
		telemetry.Record("update_state", telemetry.Fields{"step": s.stuck})
		snap := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		return snap
	case !downloadIfFound:
		s.state = "found"
		telemetry.Record("update_state", telemetry.Fields{"step": "found"})
		snap := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		return snap
	}

	s.state = "downloading"
	s.done = 0
	s.total = 0
	s.step = StepDownload
	s.staged = ""
	s.rates = nil
	bundle := s.cfg.Bundle
	arch := s.cfg.Arch
	s.mu.Unlock()

	return s.stageRelease(ctx, rel, bundle, arch)
}

// Download stages a previously discovered update (or checks & downloads if needed).
func (s *Service) Download(ctx context.Context) Snapshot {
	s.mu.Lock()
	if s.state == "ready" && s.staged != "" {
		if _, err := os.Stat(s.staged); err == nil {
			snap := s.snapshotLocked(time.Now())
			s.mu.Unlock()
			return snap
		}
	}
	if s.state == "downloading" || s.state == "checking" || s.installing {
		snap := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		return snap
	}
	rel := s.latest
	bundle := s.cfg.Bundle
	arch := s.cfg.Arch
	stuck := s.stuck
	if rel == nil || !Newer(rel.Version, s.cfg.Current) || bundle == "" || stuck != "" {
		s.mu.Unlock()
		return s.Check(ctx, true)
	}
	s.state = "downloading"
	s.done = 0
	s.total = 0
	s.step = StepDownload
	s.staged = ""
	s.errText = ""
	s.manual = ""
	s.networkErr = false
	s.retryable = false
	s.rates = nil
	s.mu.Unlock()

	return s.stageRelease(ctx, rel, bundle, arch)
}

func (s *Service) stageRelease(ctx context.Context, rel *Release, bundle, arch string) Snapshot {
	started := time.Now()
	metrics := &downloadMetrics{}
	step := StepDownload
	telemetry.Record("update_state", metrics.fields(step))
	s.closePrepared()
	staged, err := StageBundle(ctx, s.cfg.Transport, rel, bundle, arch, progressOptions{
		metrics: metrics,
		onProgress: func(done, total int64) {
			now := time.Now()
			s.mu.Lock()
			s.done = done
			s.total = total
			s.rates = recordProgressSample(s.rates, done, now)
			s.mu.Unlock()
		},
		onStep: func(next string) {
			if next != step {
				telemetry.Record("update_state", metrics.fields(next))
				step = next
			}
			s.mu.Lock()
			s.step = next
			s.mu.Unlock()
		},
	}, s.cfg.VerifySigner)
	var prepared PreparedUpdate
	if err == nil && s.cfg.PrepareUpdate != nil {
		step = "prepare"
		telemetry.Record("update_state", metrics.fields(step))
		prepared, err = prepareStagedUpdate(ctx, staged, bundle, s.cfg.PrepareUpdate)
		if err == nil && prepared == nil {
			err = fmt.Errorf("installation preparation unavailable")
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if prepared != nil {
			prepared.Close()
			prepared = nil
		}
		if staged != "" {
			_ = os.RemoveAll(filepath.Dir(staged))
		}
	}
	telemetry.Operation("update_download", started, err, metrics.fields(step))

	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.state = "error"
		s.staged = ""
		s.retryable = true
		s.networkErr = IsNetworkError(err) || (s.cfg.Network != nil && !s.cfg.Network.Refresh())
		if s.networkErr {
			s.errText = "Download interrupted by network"
		} else {
			s.errText = "Could not verify downloaded update"
		}
		log.Printf("update stage %s: %v (network=%t)", rel.Version, err, s.networkErr)
		return s.snapshotLocked(time.Now())
	}
	s.state = "ready"
	telemetry.Record("update_state", metrics.fields("waiting_for_install"))
	s.step = ""
	s.staged = staged
	s.prepared = prepared
	s.errText = ""
	s.networkErr = false
	s.retryable = false
	return s.snapshotLocked(time.Now())
}

func prepareStagedUpdate(ctx context.Context, staged, bundle string, prepare func(context.Context, string, string) (PreparedUpdate, error)) (PreparedUpdate, error) {
	// Bundle identity validation requires .app. Keep the downloaded source
	// under its non-app name while idle, just as the legacy click path does.
	app := filepath.Join(filepath.Dir(staged), "Fennec.app")
	if _, err := os.Lstat(app); !os.IsNotExist(err) {
		return nil, fmt.Errorf("preparation path is occupied")
	}
	if err := os.Rename(staged, app); err != nil {
		return nil, err
	}
	prepared, err := prepare(ctx, app, bundle)
	return prepared, errors.Join(err, os.Rename(app, staged))
}

func (s *Service) closePrepared() {
	s.mu.Lock()
	prepared := s.prepared
	s.prepared = nil
	s.mu.Unlock()
	if prepared != nil {
		prepared.Close()
	}
}

// Install applies a staged update (downloading first if needed) using ApplyUpdate.
func (s *Service) Install(ctx context.Context) (result Snapshot, installErr error) {
	started := time.Now()
	telemetry.Record("update_state", telemetry.Fields{"step": "install"})
	defer func() { telemetry.Operation("update_install", started, installErr, nil) }()
	snap := s.Download(ctx)
	s.mu.Lock()
	if s.installing {
		current := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		return current, fmt.Errorf("update installation is already in progress")
	}
	if s.state != "ready" || s.staged == "" || s.cfg.Bundle == "" {
		current := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		if current.Error != "" {
			return current, fmt.Errorf("%s", current.Error)
		}
		return current, fmt.Errorf("no verified update is ready to install")
	}
	if s.cfg.ApplyUpdate == nil && s.prepared == nil {
		current := s.snapshotLocked(time.Now())
		s.mu.Unlock()
		return current, fmt.Errorf("update installer unavailable")
	}
	s.installing = true
	s.errText = ""
	s.manual = ""
	s.retryable = false
	staged := s.staged
	bundle := s.cfg.Bundle
	prepared := s.prepared
	s.mu.Unlock()

	// Materialize a temporary .app directory inside staging root so bundle
	// verifiers that require a .app extension accept it during atomic swap.
	stagedApp := filepath.Join(filepath.Dir(staged), "Fennec.app")
	if prepared == nil {
		_ = os.RemoveAll(stagedApp)
		if err := os.Rename(staged, stagedApp); err != nil {
			_ = os.RemoveAll(filepath.Dir(staged))
			s.mu.Lock()
			s.installing = false
			s.staged = ""
			s.state = "error"
			s.retryable = true
			s.errText = "Staged update unavailable"
			current := s.snapshotLocked(time.Now())
			s.mu.Unlock()
			return current, err
		}
	}

	var err error
	legacy, fellBack := prepared == nil, false
	if prepared != nil {
		err = prepared.Apply(ctx)
		if fresh := s.freshPrepare(); fresh != nil && recoverableSealError(err) {
			log.Printf("update install: staged candidate changed only in metadata, installing a fresh copy: %v", err)
			s.mu.Lock()
			if s.prepared == prepared {
				s.prepared = nil
			}
			s.mu.Unlock()
			prepared.Close()
			prepared, fellBack = nil, true
			if freshErr := installFresh(ctx, fresh, staged, bundle); freshErr != nil {
				err = errors.Join(err, freshErr)
			} else {
				err = nil
			}
		}
	} else {
		err = s.cfg.ApplyUpdate(ctx, stagedApp, bundle)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.installing = false
	if err != nil {
		log.Printf("update install: %v", err)
		manual := s.manualDownloadLocked()
		switch {
		case legacy:
			// Move back to non-.app staged name so the user can retry without re-downloading.
			_ = os.Rename(stagedApp, staged)
		case fellBack || errors.Is(err, installation.ErrUnverifiedApplication):
			// A changed candidate must be prepared and verified again. Never
			// keep reporting ready or loop on an invalid process-local seal.
			if prepared != nil {
				prepared.Close()
				s.prepared = nil
			}
			s.staged = ""
			s.state = "error"
			s.retryable = true
			s.errText = "Could not install update"
			// Installing the published disk image by hand is always safe: Gatekeeper
			// checks it. It is offered for every failure but never adopts anything.
			s.manual = manual
			_ = os.RemoveAll(filepath.Dir(staged))
			if fellBack {
				s.errText = "Update could not be installed automatically. Download the latest version to update."
			}
			return s.snapshotLocked(time.Now()), err
		}
		// Keep the persistent "ready" snapshot clean so a reopened UI sees a
		// retryable update rather than a stale failure, while still returning
		// error details for this install call.
		snap := s.snapshotLocked(time.Now())
		snap.Error = "Could not install update"
		snap.Retry = true
		snap.Manual = manual
		return snap, err
	}
	if prepared != nil {
		prepared.Close()
		s.prepared = nil
	}
	_ = os.RemoveAll(filepath.Dir(staged))
	s.staged = ""
	s.errText = ""
	s.manual = ""
	s.retryable = false
	snap = s.snapshotLocked(time.Now())
	return snap, nil
}

func (s *Service) freshPrepare() func(context.Context, string, string) (PreparedUpdate, error) {
	if s.cfg.PrepareMinimal != nil {
		return s.cfg.PrepareMinimal
	}
	return s.cfg.PrepareUpdate
}

// recoverableSealError reports a prepared candidate that only changed in macOS
// metadata and could not be resealed. Codesign failures, signer mismatches and
// material changes are final.
func recoverableSealError(err error) bool {
	if errors.Is(err, installation.ErrCodesignFailed) || errors.Is(err, installation.ErrSignerMismatch) || errors.Is(err, installation.ErrMaterialChange) {
		return false
	}
	return errors.Is(err, installation.ErrSealOnlyChange) || errors.Is(err, installation.ErrUnverifiedApplication)
}

// installFresh copies the staged download again, verifies that private copy
// from scratch (codesign, signer and seal) and applies it at once.
func installFresh(ctx context.Context, prepare func(context.Context, string, string) (PreparedUpdate, error), staged, bundle string) error {
	fresh, err := prepareStagedUpdate(ctx, staged, bundle, prepare)
	if fresh != nil {
		defer fresh.Close()
	}
	if err == nil && fresh == nil {
		err = fmt.Errorf("installation preparation unavailable")
	}
	if err != nil {
		return err
	}
	return fresh.Apply(ctx)
}

func (s *Service) manualDownloadLocked() string {
	if s.latest == nil {
		return ""
	}
	if url := ManualDownloadURL(s.latest.Version, s.cfg.Arch); url != "" {
		return url
	}
	return s.latest.URL
}

var releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-nightly\.[0-9]{8}\.[0-9a-f]{12})?$`)

// ManualDownloadURL returns the disk image scripts/sync-release-r2.sh publishes
// for version, or "" when version or arch is not a published release.
func ManualDownloadURL(version, arch string) string {
	if !releaseVersion.MatchString(version) || (arch != "arm64" && arch != "amd64") {
		return ""
	}
	return "https://runfennec.com/download/fennec/v" + version + "/Fennec-" + version + "-macos-" + arch + ".dmg"
}

func recordProgressSample(samples []progressSample, done int64, now time.Time) []progressSample {
	if n := len(samples); n > 0 && done < samples[n-1].done {
		samples = nil
	}
	if n := len(samples); n > 0 && now.Sub(samples[n-1].at) < 250*time.Millisecond {
		return samples
	}
	i := 0
	for i+1 < len(samples) && now.Sub(samples[i+1].at) >= rateWindow {
		i++
	}
	return append(samples[i:], progressSample{at: now, done: done})
}

func speedFromSamples(samples []progressSample, done int64, now time.Time) int64 {
	for _, m := range samples {
		if d := now.Sub(m.at); d <= rateWindow+time.Second {
			if d < time.Second || done < m.done {
				return 0
			}
			return int64(float64(done-m.done) / d.Seconds())
		}
	}
	return 0
}

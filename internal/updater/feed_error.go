package updater

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"

	"fennec/internal/telemetry"
)

// Feed diagnostics contain only fixed categories and a numeric release version.
// Causes remain available to local logs and errors.Is/As, never to telemetry.
type feedCheck struct {
	Source, Stage, Reason, TargetVersion string
}

type feedError struct {
	Check feedCheck
	Cause error
}

func (e *feedError) Error() string {
	return fmt.Sprintf("update metadata %s/%s: %v", e.Check.Stage, e.Check.Reason, e.Cause)
}
func (e *feedError) Unwrap() error { return e.Cause }
func (e *feedError) TelemetryKind() string {
	if kind := feedContextKind(e.Cause); kind != "" {
		return kind
	}
	return "metadata"
}

// Keep both failures for local diagnosis. Unwrap and telemetry describe the
// final attempt: a recovered primary timeout must not relabel a final 404.
type feedFallbackError struct {
	Primary, Final error
}

func (e *feedFallbackError) Error() string {
	return fmt.Sprintf("R2 update feed: %v; fallback update feed: %v", e.Primary, e.Final)
}
func (e *feedFallbackError) Unwrap() error { return e.Final }

func feedContextKind(err error) string {
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return "timeout"
	}
	return ""
}

func newFeedError(stage, reason, version string, cause error) *feedError {
	if kind := feedContextKind(cause); kind != "" {
		reason = kind
	} else if telemetry.Status(cause) != 0 {
		reason = "http_status"
	}
	return &feedError{Check: feedCheck{Stage: stage, Reason: reason, TargetVersion: version}, Cause: cause}
}

func asFeedError(err error, stage, reason, version string) *feedError {
	var detail *feedError
	if errors.As(err, &detail) {
		return detail
	}
	return newFeedError(stage, reason, version, err)
}

func withFeedSource(err error, source string) error {
	detail := asFeedError(err, "feed", "request_failed", "")
	detail.Check.Source = source
	return detail
}

func feedSource(feedURL string) string {
	switch feedURL {
	case DefaultFeedURL:
		return "r2"
	case DefaultFallbackFeedURL:
		return "github"
	default:
		return "custom"
	}
}

type feedHTTPError int

func (e feedHTTPError) Error() string   { return fmt.Sprintf("metadata HTTP %d", int(e)) }
func (e feedHTTPError) HTTPStatus() int { return int(e) }

// Do not send custom-feed suffixes or build metadata, even when the updater's
// version parser accepts them. The receiver enforces the same numeric grammar.
var telemetryTargetVersion = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,10}$`)

func feedCheckFields(rel *Release, err error) telemetry.Fields {
	var check feedCheck
	if rel != nil {
		check = rel.check
	}
	var detail *feedError
	if errors.As(err, &detail) {
		check = detail.Check
	}
	fields := telemetry.Fields{}
	if check.Source != "" {
		fields["update_source"] = check.Source
		fields["update_stage"] = check.Stage
		fields["update_reason"] = check.Reason
	}
	if telemetryTargetVersion.MatchString(check.TargetVersion) {
		fields["target_version"] = check.TargetVersion
	}
	if status := telemetry.Status(err); status != 0 {
		fields["status"] = status
	}
	return fields
}

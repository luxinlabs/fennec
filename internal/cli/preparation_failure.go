package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fennec/internal/commandstream"
	"fennec/internal/runta"
	"fennec/internal/setup"
	"fennec/internal/telemetry"
	"fmt"
	"log"
	"runtime"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// PreparationFailure is the sanitized diagnostic record kept when a cloud
// computer preparation pass fails. It never carries credentials, emails, or
// local usernames.
type PreparationFailure struct {
	Step string `json:"step"`
	// Phase, PhaseMs and LastState say where a resolve failure stopped
	// (discover, start, wait_ready, ssh), how long that phase ran and the
	// last runtime state seen, as "status[,degraded][,ssh]" (FEN-1031).
	Phase     string `json:"phase,omitempty"`
	PhaseMs   int64  `json:"phase_ms,omitempty"`
	LastState string `json:"last_state,omitempty"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Reason    string `json:"reason"`
	Stderr    string `json:"stderr,omitempty"`
	RuntimeID string `json:"runtime_id,omitempty"`
	OS        string `json:"os,omitempty"`
	Arch      string `json:"arch,omitempty"`
	Env       string `json:"env,omitempty"`
	Timestamp string `json:"timestamp"`
}

func buildPreparationFailure(home, step, runtimeID string, err error) PreparationFailure {
	if step == "" {
		step = "unknown"
	}
	failure := PreparationFailure{
		Step:      step,
		RuntimeID: strings.TrimSpace(runtimeID),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		Env:       runta.ActiveEnvironment(home).Key(),
		Timestamp: time.Now().UTC().Format(time.RFC3339),
	}
	if err == nil {
		return failure
	}
	if code, ok := commandstream.RemoteExitStatus(err); ok {
		failure.ExitCode = &code
	}
	var resolveErr *runta.ResolveError
	if errors.As(err, &resolveErr) {
		failure.Phase, failure.PhaseMs = resolveErr.Phase, resolveErr.Elapsed.Milliseconds()
		if last := resolveErr.Last; last != nil {
			failure.LastState = last.Status
			if last.Degraded {
				failure.LastState += ",degraded"
			}
			if last.SSHEnabled {
				failure.LastState += ",ssh"
			}
		}
	}
	raw := err.Error()
	// setup.Exec and InstallTerminalBinary format remote failures as
	// "<exit error>: <stderr tail>". Separate the summary from the tail so
	// both stay bounded and sanitized.
	summary, tail := raw, ""
	if head, rest, ok := strings.Cut(raw, ": "); ok && (strings.Contains(head, "exit status") || strings.Contains(head, "exited with status")) {
		summary, tail = head, rest
	}
	failure.Reason = setup.SanitizeFailureText(summary, 240)
	if tail != "" {
		failure.Stderr = setup.SanitizeFailureText(tail, 512)
	} else if len([]rune(raw)) > 240 {
		failure.Stderr = setup.SanitizeFailureText(raw, 512)
	}
	return failure
}

// wrapPreparationStep wraps err in a StepError (preserving an existing
// StepError if already set) and attaches a whitelisted telemetry code (and
// optional fallback error kind when telemetry.ErrorKind(err) is "unknown")
// when err does not already carry a control fault or telemetry code.
func wrapPreparationStep(step, code, fallbackKind string, err error) error {
	if err == nil {
		return nil
	}
	var existing *setup.StepError
	if errors.As(err, &existing) && existing.Step != "" {
		return err
	}
	wrapped := err
	if (code != "" || fallbackKind != "") && telemetry.RPCCode(err) == "" {
		kind := ""
		if fallbackKind != "" && telemetry.ErrorKind(err) == "unknown" {
			kind = fallbackKind
		}
		wrapped = &setup.CodedError{Code: code, Kind: kind, Err: err}
	}
	return &setup.StepError{Step: step, Err: wrapped}
}

func reportPreparationFailure(ctx context.Context, home string, conn *ssh.Client, failure PreparationFailure) {
	exitText := "none"
	if failure.ExitCode != nil {
		exitText = fmt.Sprintf("%d", *failure.ExitCode)
	}
	log.Printf("preparation failure: step=%s phase=%s phase_ms=%d last_state=%s runtime=%s exit=%s reason=%q stderr=%q", failure.Step, failure.Phase, failure.PhaseMs, failure.LastState, failure.RuntimeID, exitText, failure.Reason, failure.Stderr)
	// The details stay on this device's log and the cloud computer's
	// preparation-failures.jsonl. Only the preparation_failed
	// telemetry event (step, kind of error, exit code) leaves them (FEN-785);
	// v0.5.36 to v0.5.38 also posted this payload to /api/preparation-failure.
	payload, err := json.Marshal(failure)
	if err != nil {
		return
	}
	if conn != nil {
		sshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = appendRemotePreparationFailure(sshCtx, conn, payload)
	}
}

func appendRemotePreparationFailure(ctx context.Context, conn *ssh.Client, payload []byte) error {
	session, err := commandstream.NewSession(ctx, conn)
	if err != nil {
		return err
	}
	defer session.Close()
	stop := context.AfterFunc(ctx, func() { session.Close() })
	defer stop()
	session.Stdin = bytes.NewReader(append(append([]byte(nil), payload...), '\n'))
	script := `set -eu
dir="$HOME/.local/fennec/logs"
file="$dir/preparation-failures.jsonl"
mkdir -p "$dir"
chmod 700 "$dir"
cat >> "$file"
chmod 600 "$file"
if [ "$(wc -l < "$file" 2>/dev/null || echo 0)" -gt 50 ]; then
 tmp="$file.tmp.$$"
 tail -n 50 "$file" > "$tmp" && mv -f "$tmp" "$file"
 chmod 600 "$file"
fi
`
	return session.Run("sh -c '" + script + "'")
}

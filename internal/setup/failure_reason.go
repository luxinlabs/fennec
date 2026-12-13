package setup

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"
)

// StepError records which preparation step failed so callers can report the
// failing stage and stop repeating deterministic failures.
type StepError struct {
	Step string
	Err  error
}

func (e *StepError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *StepError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// CodedError attaches a whitelisted telemetry code (and optional error kind)
// to a preparation error without exposing free text, paths, or credentials.
type CodedError struct {
	Code string
	Kind string
	Err  error
}

func (e *CodedError) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *CodedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *CodedError) TelemetryCode() string {
	if e == nil {
		return ""
	}
	return e.Code
}

func (e *CodedError) TelemetryKind() string {
	if e == nil {
		return ""
	}
	return e.Kind
}

// SanitizeFailureText redacts credentials, emails, local home paths, and
// control characters from diagnostic output, keeping at most maxRunes runes
// from the tail when maxRunes > 0.
func SanitizeFailureText(raw string, maxRunes int, accounts ...string) string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return ""
	}
	for _, account := range accounts {
		if account = strings.TrimSpace(account); account != "" {
			text = strings.ReplaceAll(text, account, "<account>")
		}
	}
	text = secretAssignment.ReplaceAllString(text, "$1<redacted>")
	text = emailPattern.ReplaceAllString(text, "<email>")
	text = homePathPattern.ReplaceAllString(text, "${1}<user>")
	text = secretShaped.ReplaceAllString(text, "<redacted>")
	text = strings.Map(func(r rune) rune {
		if r == '\n' {
			return '\n'
		}
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	text = strings.TrimSpace(text)
	if maxRunes > 0 {
		if runes := []rune(text); len(runes) > maxRunes {
			text = "…" + string(runes[len(runes)-maxRunes:])
		}
	}
	return text
}

// failureReason turns a command's stderr into one short line that is safe to
// log and to show in status: the last line that is not a log-prefixed trace,
// with the given account names replaced and anything shaped like a credential
// removed. Without it, a failed step only said that it failed (FEN-502).
func failureReason(stderr []byte, accounts ...string) string {
	var reason string
	for _, line := range bytes.Split(stderr, []byte("\n")) {
		text := strings.TrimSpace(string(line))
		if text == "" || logPrefix.MatchString(text) {
			continue
		}
		reason = text
	}
	for _, account := range accounts {
		if account = strings.TrimSpace(account); account != "" {
			reason = strings.ReplaceAll(reason, account, "<account>")
		}
	}
	reason = secretAssignment.ReplaceAllString(reason, "$1<redacted>")
	reason = emailPattern.ReplaceAllString(reason, "<email>")
	reason = homePathPattern.ReplaceAllString(reason, "${1}<user>")
	reason = secretShaped.ReplaceAllString(reason, "<redacted>")
	reason = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, reason)
	if runes := []rune(reason); len(runes) > 240 {
		reason = string(runes[:240]) + "…"
	}
	return reason
}

var (
	logPrefix        = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} `)
	secretAssignment = regexp.MustCompile(`(?i)\b((?:access_token|refresh_token|id_token|token|api[_-]?key|secret|password)["']?\s*[:=]\s*["']?|bearer\s+)[^\s"',]+`)
	emailPattern     = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
	homePathPattern  = regexp.MustCompile(`(/(?:Users|home)/)[A-Za-z0-9._\-]+`)
	secretShaped     = regexp.MustCompile(`[A-Za-z0-9_\-+/=.]{32,}`)
)

// boundedBuffer keeps at most limit bytes of a command's output, so a chatty
// failure cannot grow memory while its reason is collected.
type boundedBuffer struct {
	bytes.Buffer
	limit int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.Len(); room > 0 {
		if len(p) > room {
			b.Buffer.Write(p[:room])
		} else {
			b.Buffer.Write(p)
		}
	}
	return len(p), nil
}

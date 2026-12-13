package runta

import "errors"

// NotReadyError says an owned runtime was read and is not running healthy,
// with the status Runta reported. Its text is the one callers and telemetry
// classifiers already know; the status stays on this device (FEN-1367).
type NotReadyError struct {
	Status   string
	Degraded bool
}

func (e *NotReadyError) Error() string { return "cloud computer is not ready" }

// Paused reports a runtime that is paused or stopped: it stays that way until
// someone resumes or starts it, unlike one that is starting or degraded.
func (e *NotReadyError) Paused() bool {
	switch e.Status {
	case "paused", "suspended", "shutdown", "stopped":
		return true
	}
	return false
}

// RuntimePaused reports whether err is a read of the runtime's own status
// that found it paused or stopped. Any other error, a failed read included,
// leaves the state unknown and is false.
func RuntimePaused(err error) bool {
	var notReady *NotReadyError
	return errors.As(err, &notReady) && notReady.Paused()
}

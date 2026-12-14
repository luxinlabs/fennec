package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"syscall"
)

// codedFault is a control fault (*control.Fault), named by its method so
// this package stays a leaf the owner agent may import (FEN-828).
type codedFault interface{ FaultCode() string }

// ErrorKind reduces err to one of the schema's error values, so no error
// message ever leaves the device. It is "" for nil.
func ErrorKind(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var classified interface{ TelemetryKind() string }
	hasKind := errors.As(err, &classified)
	// A feed's typed metadata error keeps its JSON cause for local diagnosis,
	// but reports the failed operation rather than generic JSON decoding.
	if hasKind && classified.TelemetryKind() == "metadata" {
		return "metadata"
	}
	var syntax *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &syntax) || errors.As(err, &typeErr) {
		return "decode"
	}
	if hasKind {
		switch kind := classified.TelemetryKind(); kind {
		case "quota", "provider", "auth", "billing", "rate_limited", "timeout", "http_4xx", "http_5xx", "not_found", "conflict", "no_model",
			"network", "canceled", "disk", "remote_command", "decode", "unavailable", "invalid", "model":
			return kind
		}
	}
	// A control fault's Error() is only its message, so its code decides the
	// kind (FEN-1319). A code without a kind here falls through to its cause
	// and, last, to unknown; RPCCode still reports which code it was.
	var fault codedFault
	if errors.As(err, &fault) {
		if kind := faultKinds[fault.FaultCode()]; kind != "" {
			return kind
		}
	}
	if status := Status(err); status != 0 {
		return StatusKind(status)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
		return "disk"
	}
	if errors.Is(err, os.ErrNotExist) {
		return "not_found"
	}
	var opErr *net.OpError
	var dnsErr *net.DNSError
	if errors.As(err, &opErr) || errors.As(err, &dnsErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ENETDOWN) || errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) {
		return "network"
	}
	var coded interface{ ExitStatus() int }
	if errors.As(err, &coded) {
		return "remote_command"
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "billing") || strings.Contains(text, "balance"):
		return "billing"
	case strings.Contains(text, "context canceled") || strings.Contains(text, "context cancelled"):
		return "canceled"
	case strings.Contains(text, "timeout") || strings.Contains(text, "timed out") || strings.Contains(text, "deadline exceeded"):
		return "timeout"
	case strings.Contains(text, "without exit status"):
		// ssh.ExitMissingError: the SSH channel closed before the remote
		// command reported how it ended, so the connection was lost; the
		// command itself did not fail (FEN-1034).
		return "network"
	case strings.Contains(text, "exit status") || strings.Contains(text, "exited with status"):
		return "remote_command"
	case strings.Contains(text, "connection") || strings.Contains(text, "disconnected") || strings.Contains(text, "eof") ||
		strings.Contains(text, "network is unreachable") || strings.Contains(text, "network is down") ||
		strings.Contains(text, "no route to host") || strings.Contains(text, "no such host") || strings.Contains(text, "broken pipe"):
		return "network"
	}
	return "unknown"
}

// faultKinds maps control fault codes to the schema's error values.
var faultKinds = map[string]string{
	"credentials_required":        "auth",
	"login_required":              "auth",
	"not_signed_in":               "auth",
	"model_unavailable":           "model",
	"model_selection_required":    "model",
	"provider_import_unsupported": "provider",
	"billing_restricted":          "billing",
	"not_ready":                   "unavailable",
	"runtime_unavailable":         "unavailable",
	"unavailable":                 "unavailable",
	"cloud_disabled":              "unavailable",
	"consent_required":            "invalid",
	"invalid_params":              "invalid",
	"not_found":                   "not_found",
	"conflict":                    "conflict",
}

// rpcCodes are the schema's rpc_code values: the control fault codes of
// enabling an agent, importing its sign-in and preparing the cloud computer,
// and the three ways a cloud operation ends without a result.
var rpcCodes = map[string]bool{
	"credentials_required": true, "provider_import_unsupported": true, "provider_remove_failed": true,
	"model_unavailable": true, "model_selection_required": true, "consent_required": true,
	"configuration_failed": true, "verification_failed": true, "local_gateway_not_found": true,
	"unsupported_agent": true, "local_provider_unavailable": true, "local_credential_command": true,
	"unsupported_operation": true, "not_ready": true, "login_required": true, "not_signed_in": true,
	"not_installed": true, "account_changed": true, "invalid_params": true, "runtime_unavailable": true,
	"unavailable": true, "billing_restricted": true, "cloud_disabled": true, "busy": true, "internal": true,
	"not_found": true, "conflict": true,
	"operation_outcome_unknown": true, "operation_failed": true, "operation_not_confirmed": true,
	"channel_unavailable": true, "channel_not_ready": true, "credential_gather_failed": true, "cloud_quiesce_failed": true,
}

// RPCCode is the schema's rpc_code for err (FEN-1319): the code of the
// control fault it carries, or the fixed code of an error with a
// TelemetryCode method (a cloud operation that ended without a result). A
// code outside the schema's list is "other", so no free text is ever sent.
// It is "" when err carries no code; the field is then left out.
func RPCCode(err error) string {
	code := ""
	var fault codedFault
	var coded interface{ TelemetryCode() string }
	switch {
	case err == nil:
		return ""
	case errors.As(err, &fault):
		code = fault.FaultCode()
	case errors.As(err, &coded):
		code = coded.TelemetryCode()
	default:
		return ""
	}
	if rpcCodes[code] {
		return code
	}
	return "other"
}

// AddRPCCode sets fields' rpc_code when err carries one.
func AddRPCCode(fields Fields, err error) {
	if code := RPCCode(err); code != "" {
		fields["rpc_code"] = code
	}
}

// Status is the HTTP status code carried by err (an error with an
// HTTPStatus method, such as runta.APIError), or 0.
func Status(err error) int {
	var withStatus interface{ HTTPStatus() int }
	if errors.As(err, &withStatus) {
		return withStatus.HTTPStatus()
	}
	return 0
}

// StatusKind is the error value for an HTTP status code.
func StatusKind(status int) string {
	switch {
	case status == 401 || status == 403:
		return "auth"
	case status == 402:
		return "billing"
	case status == 404:
		return "not_found"
	case status == 408 || status == 504:
		return "timeout"
	case status == 409:
		return "conflict"
	case status == 429:
		return "rate_limited"
	case status >= 500:
		return "http_5xx"
	case status >= 400:
		return "http_4xx"
	}
	return "unknown"
}

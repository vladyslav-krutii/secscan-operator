package secscan

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Sentinel errors: what kind of failure happened. Check them with
// errors.Is(err, secscan.ErrBlockedByPolicy), never with ==, because the
// error the client returns wraps them in an *APIError.
var (
	// ErrBlockedByPolicy: SecScan's SSRF guard refused the target (private
	// IP, disallowed port or scheme). Retrying will not help; the caller
	// must not try to work around it.
	ErrBlockedByPolicy = errors.New("target blocked by SecScan policy")
	// ErrInvalidTarget: SecScan could not scan the target (bad URL, DNS
	// failure, connection error, too many redirects).
	ErrInvalidTarget = errors.New("target could not be scanned")
	// ErrRateLimited: HTTP 429, the per-client rate limit was hit.
	ErrRateLimited = errors.New("rate limited by SecScan")
	// ErrBusy: HTTP 503, every scan slot on the server is taken.
	ErrBusy = errors.New("SecScan is busy")
	// ErrTargetTimeout: HTTP 504, the target did not answer in time.
	ErrTargetTimeout = errors.New("target did not respond in time")
	// ErrUnexpectedResponse: any other status, or a body we cannot parse.
	ErrUnexpectedResponse = errors.New("unexpected response from SecScan")
	// ErrUnavailable: SecScan itself could not be reached (connection
	// refused, DNS failure for the API host, connection reset).
	ErrUnavailable = errors.New("SecScan API unreachable")
)

// blockedPrefix starts every detail message of SecScan's BlockedTargetError
// (app/scanner.py). Both blocked and other failed scans are HTTP 400, so
// this prefix is the only public signal that tells them apart.
const blockedPrefix = "Blocked target:"

// APIError is returned when SecScan answered with a non-200 status.
type APIError struct {
	StatusCode int
	// Detail is the "detail" field of SecScan's JSON error body.
	Detail string
	// RetryAfter is the parsed Retry-After header (0 if absent).
	RetryAfter time.Duration
	// Kind is the sentinel this error wraps (ErrBlockedByPolicy, ...).
	Kind error
}

func (e *APIError) Error() string {
	return fmt.Sprintf("secscan: HTTP %d: %s: %s", e.StatusCode, e.Kind, e.Detail)
}

// Unwrap lets errors.Is(err, ErrBlockedByPolicy) see the sentinel.
func (e *APIError) Unwrap() error { return e.Kind }

// classify maps an HTTP status and detail to a sentinel error.
func classify(status int, detail string) error {
	switch {
	case status == http.StatusBadRequest && strings.HasPrefix(detail, blockedPrefix):
		return ErrBlockedByPolicy
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return ErrInvalidTarget
	case status == http.StatusTooManyRequests:
		return ErrRateLimited
	case status == http.StatusServiceUnavailable:
		return ErrBusy
	case status == http.StatusGatewayTimeout:
		return ErrTargetTimeout
	default:
		return ErrUnexpectedResponse
	}
}

// Retryable reports whether a request that failed with err may succeed if
// sent again later. Blocked and invalid targets are not retryable.
func Retryable(err error) bool {
	return errors.Is(err, ErrRateLimited) ||
		errors.Is(err, ErrBusy) ||
		errors.Is(err, ErrTargetTimeout) ||
		errors.Is(err, ErrUnavailable)
}

// Package secscan is a typed client for the SecScan API
// (https://github.com/vladyslav-krutii/secscan).
//
// It only uses SecScan's public endpoint, GET /scan?url=..., and keeps to
// its rules: a client-side rate limiter stays under the per-client limit,
// and 429/503/504 answers are retried with exponential backoff instead of
// being hammered. Targets refused by SecScan's SSRF guard come back as
// ErrBlockedByPolicy and are never retried.
package secscan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"golang.org/x/time/rate"
)

const (
	// DefaultTimeout bounds one HTTP attempt. SecScan gives a scan 10 s
	// (SECSCAN_SCAN_DEADLINE_SECONDS), so 30 s leaves room for the network.
	DefaultTimeout = 30 * time.Second
	// DefaultRatePerMinute matches SecScan's default limit of 10/minute.
	DefaultRatePerMinute = 10
	// DefaultMaxRetries is how many times a retryable failure is retried.
	DefaultMaxRetries = 3

	// maxBodyBytes caps how much of a response is read. A real scan result
	// is a few KiB; a bigger body means something is wrong.
	maxBodyBytes = 1 << 20 // 1 MiB
)

// Backoff describes the wait between retries: Base, 2*Base, 4*Base, ...,
// never more than Max. Each wait gets random jitter so many clients that
// failed together do not all retry at the same instant.
type Backoff struct {
	Base time.Duration
	Max  time.Duration
}

// DefaultBackoff waits about 1 s, 2 s, 4 s ... up to 30 s.
var DefaultBackoff = Backoff{Base: time.Second, Max: 30 * time.Second}

// delay returns the wait before retry number attempt (0-based).
func (b Backoff) delay(attempt int) time.Duration {
	d := b.Max
	if attempt < 30 { // avoid overflowing the shift
		if exp := b.Base << attempt; exp > 0 && exp < b.Max {
			d = exp
		}
	}
	// "Equal jitter": half fixed, half random, so the wait is in [d/2, d].
	half := d / 2
	if half <= 0 {
		return d
	}
	return half + rand.N(half+1) //nolint:gosec // G404: jitter, not a secret
}

// Client calls the SecScan API. It is safe for concurrent use: the
// operator shares one Client (and so one rate limiter) between all targets.
type Client struct {
	baseURL    *url.URL
	httpClient *http.Client
	limiter    *rate.Limiter
	maxRetries int
	backoff    Backoff
	userAgent  string
}

// Option configures a Client (the "functional options" pattern).
type Option func(*Client)

// WithHTTPClient replaces the default *http.Client (e.g. in tests).
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) { c.httpClient = hc }
}

// WithTimeout sets the timeout of one HTTP attempt.
func WithTimeout(d time.Duration) Option {
	return func(c *Client) { c.httpClient.Timeout = d }
}

// WithRateLimit allows at most perMinute requests per minute from this
// client. perMinute <= 0 disables the limiter (only for tests).
func WithRateLimit(perMinute int) Option {
	return func(c *Client) {
		if perMinute <= 0 {
			c.limiter = rate.NewLimiter(rate.Inf, 1)
			return
		}
		c.limiter = rate.NewLimiter(rate.Every(time.Minute/time.Duration(perMinute)), 1)
	}
}

// WithRetries sets how many times a retryable failure is retried and how
// long to wait in between. maxRetries 0 means "try once".
func WithRetries(maxRetries int, b Backoff) Option {
	return func(c *Client) {
		c.maxRetries = max(0, maxRetries)
		c.backoff = b
	}
}

// WithUserAgent sets the User-Agent header, so SecScan's logs show who
// is calling (e.g. "secscan-operator/v0.1.0").
func WithUserAgent(ua string) Option {
	return func(c *Client) { c.userAgent = ua }
}

// New returns a Client for the SecScan API at baseURL, e.g.
// "http://secscan.secscan.svc:8000".
func New(baseURL string, opts ...Option) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("secscan: invalid base URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("secscan: base URL must be http(s)://host[:port], got %q", baseURL)
	}

	c := &Client{
		baseURL: u,
		httpClient: &http.Client{
			Timeout: DefaultTimeout,
			// The API never redirects. Refusing redirects means a
			// misconfigured or hostile endpoint cannot bounce us elsewhere.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		maxRetries: DefaultMaxRetries,
		backoff:    DefaultBackoff,
		userAgent:  "secscan-go-client",
	}
	WithRateLimit(DefaultRatePerMinute)(c)
	for _, opt := range opts {
		opt(c)
	}
	return c, nil
}

// Scan asks SecScan to grade target's security headers.
//
// It waits for the rate limiter, then retries 429/503/504 and connection
// failures with backoff, honouring Retry-After. If the server asks to wait
// longer than Backoff.Max, Scan gives up at once and returns the error;
// the caller can read APIError.RetryAfter and come back later (the
// operator requeues instead of blocking a worker).
func (c *Client) Scan(ctx context.Context, target string) (*ScanResult, error) {
	if target == "" {
		return nil, fmt.Errorf("secscan: %w: empty URL", ErrInvalidTarget)
	}

	for attempt := 0; ; attempt++ {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("secscan: waiting for rate limiter: %w", err)
		}

		result, err := c.scanOnce(ctx, target)
		if err == nil {
			return result, nil
		}
		if !Retryable(err) || attempt >= c.maxRetries {
			return nil, err
		}

		wait := c.backoff.delay(attempt)
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.RetryAfter > wait {
			if apiErr.RetryAfter > c.backoff.Max {
				return nil, err // too long to block here; let the caller requeue
			}
			wait = apiErr.RetryAfter
		}
		if sleepErr := sleep(ctx, wait); sleepErr != nil {
			// Report both: why we stopped waiting and why the last try failed.
			return nil, fmt.Errorf("secscan: %w (last attempt: %w)", sleepErr, err)
		}
	}
}

// scanOnce sends exactly one GET /scan request.
func (c *Client) scanOnce(ctx context.Context, target string) (*ScanResult, error) {
	endpoint := c.baseURL.JoinPath("scan")
	endpoint.RawQuery = url.Values{"url": {target}}.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("secscan: building request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("secscan: %w", ctx.Err())
		}
		return nil, fmt.Errorf("secscan: %w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("secscan: %w: reading body: %w", ErrUnavailable, err)
	}
	if len(body) > maxBodyBytes {
		return nil, fmt.Errorf("secscan: %w: body larger than %d bytes", ErrUnexpectedResponse, maxBodyBytes)
	}

	if resp.StatusCode != http.StatusOK {
		detail := errorDetail(body)
		return nil, &APIError{
			StatusCode: resp.StatusCode,
			Detail:     detail,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
			Kind:       classify(resp.StatusCode, detail),
		}
	}

	var result ScanResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("secscan: %w: decoding result: %w", ErrUnexpectedResponse, err)
	}
	if !result.Grade.Valid() || result.Score < 0 || result.Score > 100 {
		return nil, fmt.Errorf("secscan: %w: grade %q, score %d", ErrUnexpectedResponse, result.Grade, result.Score)
	}
	return &result, nil
}

// errorDetail extracts FastAPI's {"detail": ...}. For 422 validation errors
// detail is a list, so anything that is not a string is returned raw.
func errorDetail(body []byte) string {
	var e struct {
		Detail json.RawMessage `json:"detail"`
	}
	if err := json.Unmarshal(body, &e); err != nil || len(e.Detail) == 0 {
		return truncate(string(body), 200)
	}
	var s string
	if err := json.Unmarshal(e.Detail, &s); err == nil {
		return s
	}
	return truncate(string(e.Detail), 200)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// parseRetryAfter reads a Retry-After header: either seconds ("30") or an
// HTTP date. Anything unparsable counts as "no hint".
func parseRetryAfter(v string, now time.Time) time.Duration {
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// sleep waits for d, or returns early with ctx's error if ctx is done.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

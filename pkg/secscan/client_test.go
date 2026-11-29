package secscan

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// githubResult is a shortened real SecScan answer (github.com, 2026-11-21).
const githubResult = `{
  "url": "https://github.com",
  "status_code": 200,
  "score": 83,
  "grade": "B",
  "headers": [
    {"name": "strict-transport-security", "present": true, "value": "max-age=31536000",
     "advice": null, "points": 20, "issues": ["HSTS lacks includeSubDomains: subdomains can be downgraded."]},
    {"name": "permissions-policy", "present": false, "value": null,
     "advice": "Add Permissions-Policy", "points": 0, "issues": []}
  ]
}`

// fastBackoff keeps retry tests quick: waits of a few milliseconds.
var fastBackoff = Backoff{Base: time.Millisecond, Max: 50 * time.Millisecond}

// newTestClient starts an httptest server with handler and returns a Client
// pointed at it, with the rate limiter off and fast retries.
func newTestClient(t *testing.T, handler http.HandlerFunc, opts ...Option) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	defaults := []Option{WithRateLimit(0), WithRetries(3, fastBackoff)}
	c, err := New(srv.URL, append(defaults, opts...)...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

// respond returns a handler that always answers with status and body.
func respond(status int, body string, headers ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i+1 < len(headers); i += 2 {
			w.Header().Set(headers[i], headers[i+1])
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func TestScanSuccess(t *testing.T) {
	var gotPath, gotQuery, gotUA string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery, gotUA = r.URL.Path, r.URL.Query().Get("url"), r.UserAgent()
		respond(http.StatusOK, githubResult)(w, r)
	}, WithUserAgent("test-agent"))

	res, err := c.Scan(context.Background(), "https://github.com")
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}

	if gotPath != "/scan" || gotQuery != "https://github.com" {
		t.Errorf("request = %s?url=%s, want /scan?url=https://github.com", gotPath, gotQuery)
	}
	if gotUA != "test-agent" {
		t.Errorf("User-Agent = %q, want test-agent", gotUA)
	}
	if res.Grade != GradeB || res.Score != 83 {
		t.Errorf("grade/score = %s/%d, want B/83", res.Grade, res.Score)
	}
	if got := res.MissingHeaders(); len(got) != 1 || got[0] != "permissions-policy" {
		t.Errorf("MissingHeaders = %v, want [permissions-policy]", got)
	}
	if res.Headers[0].Advice != nil || res.Headers[0].Value == nil {
		t.Errorf("null/non-null JSON fields decoded wrongly: %+v", res.Headers[0])
	}
}

func TestScanErrorsAreClassified(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"private IP", 400, `{"detail":"Blocked target: destination is not a public internet address"}`, ErrBlockedByPolicy},
		{"bad port", 400, `{"detail":"Blocked target: destination port is not allowed (only 80 and 443)"}`, ErrBlockedByPolicy},
		{"dns failure", 400, `{"detail":"Could not resolve host 'nope.invalid'"}`, ErrInvalidTarget},
		{"validation", 422, `{"detail":[{"loc":["query","url"],"msg":"Field required"}]}`, ErrInvalidTarget},
		{"server bug", 500, `Internal Server Error`, ErrUnexpectedResponse},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				respond(tt.status, tt.body)(w, r)
			})

			_, err := c.Scan(context.Background(), "https://example.com")
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want errors.Is(%v)", err, tt.want)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != tt.status {
				t.Errorf("want *APIError with status %d, got %#v", tt.status, err)
			}
			// None of these may be retried: blocked stays blocked.
			if n := calls.Load(); n != 1 {
				t.Errorf("server called %d times, want 1 (no retry)", n)
			}
		})
	}
}

func TestScanRetriesThenSucceeds(t *testing.T) {
	for _, status := range []int{429, 503, 504} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) < 3 {
					respond(status, `{"detail":"try later"}`)(w, r)
					return
				}
				respond(http.StatusOK, githubResult)(w, r)
			})

			if _, err := c.Scan(context.Background(), "https://github.com"); err != nil {
				t.Fatalf("Scan: %v", err)
			}
			if n := calls.Load(); n != 3 {
				t.Errorf("server called %d times, want 3", n)
			}
		})
	}
}

func TestScanGivesUpAfterMaxRetries(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		respond(http.StatusServiceUnavailable, `{"detail":"Server is busy"}`)(w, r)
	}, WithRetries(2, fastBackoff))

	_, err := c.Scan(context.Background(), "https://github.com")
	if !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	if n := calls.Load(); n != 3 { // 1 try + 2 retries
		t.Errorf("server called %d times, want 3", n)
	}
}

func TestScanLongRetryAfterReturnsToCaller(t *testing.T) {
	var calls atomic.Int32
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		respond(http.StatusTooManyRequests, `{"detail":"Rate limit exceeded"}`, "Retry-After", "60")(w, r)
	})

	start := time.Now()
	_, err := c.Scan(context.Background(), "https://github.com")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.RetryAfter != 60*time.Second {
		t.Fatalf("want *APIError with RetryAfter 60s, got %v", err)
	}
	if calls.Load() != 1 || time.Since(start) > time.Second {
		t.Errorf("client should not block for a 60 s Retry-After (calls=%d)", calls.Load())
	}
}

func TestScanContextCancelledDuringBackoff(t *testing.T) {
	c := newTestClient(t, respond(http.StatusServiceUnavailable, `{"detail":"busy"}`),
		WithRetries(5, Backoff{Base: time.Hour, Max: 2 * time.Hour}))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, err := c.Scan(ctx, "https://github.com")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if !errors.Is(err, ErrBusy) {
		t.Errorf("err should still say why the last attempt failed: %v", err)
	}
}

func TestScanUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing listens on this address any more

	c, err := New(srv.URL, WithRateLimit(0), WithRetries(1, fastBackoff))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Scan(context.Background(), "https://github.com"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestScanRejectsBadResults(t *testing.T) {
	tests := map[string]string{
		"not json":      `<html>hello</html>`,
		"unknown grade": `{"url":"x","status_code":200,"score":50,"grade":"Z","headers":[]}`,
		"score > 100":   `{"url":"x","status_code":200,"score":150,"grade":"A","headers":[]}`,
		"huge body":     `{"pad":"` + strings.Repeat("a", maxBodyBytes) + `"}`,
	}
	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			c := newTestClient(t, respond(http.StatusOK, body))
			if _, err := c.Scan(context.Background(), "https://x"); !errors.Is(err, ErrUnexpectedResponse) {
				t.Fatalf("err = %v, want ErrUnexpectedResponse", err)
			}
		})
	}
}

func TestScanDoesNotFollowRedirects(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	})
	if _, err := c.Scan(context.Background(), "https://x"); !errors.Is(err, ErrUnexpectedResponse) {
		t.Fatalf("err = %v, want ErrUnexpectedResponse (redirect not followed)", err)
	}
}

func TestRateLimiterSpacesRequests(t *testing.T) {
	var calls atomic.Int32
	// 600/minute = one request every 100 ms, burst 1.
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		respond(http.StatusOK, githubResult)(w, r)
	}, WithRateLimit(600))

	start := time.Now()
	for range 3 {
		if _, err := c.Scan(context.Background(), "https://github.com"); err != nil {
			t.Fatal(err)
		}
	}
	// First request is immediate, the next two wait ~100 ms each.
	if elapsed := time.Since(start); elapsed < 180*time.Millisecond {
		t.Errorf("3 requests took %v, the limiter should space them ~100 ms apart", elapsed)
	}
}

func TestNewValidatesBaseURL(t *testing.T) {
	for _, bad := range []string{"", "localhost:8000", "ftp://host", "http://"} {
		if _, err := New(bad); err == nil {
			t.Errorf("New(%q) = nil error, want error", bad)
		}
	}
	if _, err := New("http://secscan.secscan.svc:8000/prefix"); err != nil {
		t.Errorf("New with path prefix: %v", err)
	}
}

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	tests := map[string]time.Duration{
		"":                              0,
		"5":                             5 * time.Second,
		"-1":                            0,
		"soon":                          0,
		"Sun, 29 Nov 2026 12:00:30 GMT": 30 * time.Second,
	}
	for in, want := range tests {
		if got := parseRetryAfter(in, now); got != want {
			t.Errorf("parseRetryAfter(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestBackoffDelay(t *testing.T) {
	b := Backoff{Base: time.Second, Max: 10 * time.Second}
	for attempt, ceiling := range []time.Duration{1, 2, 4, 8, 10, 10} {
		ceiling *= time.Second
		for range 20 { // jitter: check the range many times
			d := b.delay(attempt)
			if d < ceiling/2 || d > ceiling {
				t.Fatalf("delay(%d) = %v, want in [%v, %v]", attempt, d, ceiling/2, ceiling)
			}
		}
	}
	if d := b.delay(1000); d > b.Max {
		t.Errorf("delay(1000) = %v, overflowed past Max", d)
	}
}

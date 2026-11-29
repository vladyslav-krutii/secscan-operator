package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const resultB = `{"url":"https://github.com","status_code":200,"score":83,"grade":"B","headers":[
 {"name":"strict-transport-security","present":true,"value":"max-age=31536000","advice":null,"points":20,
  "issues":["HSTS lacks includeSubDomains: subdomains can be downgraded."]},
 {"name":"permissions-policy","present":false,"value":null,"advice":"Add Permissions-Policy","points":0,"issues":[]}]}`

// fakeSecScan starts a server that answers every /scan with status and body.
func fakeSecScan(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/scan" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// run executes the CLI in-process and returns exit code, stdout, stderr.
func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Execute(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestScanTable(t *testing.T) {
	api := fakeSecScan(t, http.StatusOK, resultB)
	code, out, _ := run(t, "scan", "https://github.com", "--api", api)

	if code != ExitOK {
		t.Fatalf("exit code = %d, want %d", code, ExitOK)
	}
	for _, want := range []string{"Grade:  B (83/100)", "permissions-policy", "MISSING", "Add Permissions-Policy"} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q:\n%s", want, out)
		}
	}
}

func TestScanJSON(t *testing.T) {
	api := fakeSecScan(t, http.StatusOK, resultB)
	code, out, _ := run(t, "scan", "https://github.com", "--api", api, "-o", "json")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}
	var got struct {
		Grade string `json:"grade"`
		Score int    `json:"score"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil || got.Grade != "B" || got.Score != 83 {
		t.Fatalf("json output = %q (err %v), want grade B score 83", out, err)
	}
}

func TestScanSARIF(t *testing.T) {
	api := fakeSecScan(t, http.StatusOK, resultB)
	code, out, _ := run(t, "scan", "https://github.com", "--api", api, "-o", "sarif")
	if code != ExitOK {
		t.Fatalf("exit code = %d", code)
	}

	var log sarifLog
	if err := json.Unmarshal([]byte(out), &log); err != nil {
		t.Fatalf("sarif is not valid JSON: %v", err)
	}
	if log.Version != "2.1.0" || len(log.Runs) != 1 {
		t.Fatalf("version=%q runs=%d, want 2.1.0 and 1 run", log.Version, len(log.Runs))
	}
	run := log.Runs[0]
	if len(run.Tool.Driver.Rules) != 2 {
		t.Errorf("rules = %d, want 2 (one per header)", len(run.Tool.Driver.Rules))
	}
	// One warning (HSTS issue) + one error (missing Permissions-Policy).
	levels := map[string]int{}
	for _, r := range run.Results {
		levels[r.Level]++
		if r.Locations[0].PhysicalLocation.ArtifactLocation.URI != "https://github.com" {
			t.Errorf("result location = %+v, want the scanned URL", r.Locations)
		}
	}
	if levels["error"] != 1 || levels["warning"] != 1 {
		t.Errorf("result levels = %v, want 1 error and 1 warning", levels)
	}
}

func TestFailBelowGate(t *testing.T) {
	api := fakeSecScan(t, http.StatusOK, resultB) // grade B
	tests := []struct {
		minimum string
		want    int
	}{
		{"C", ExitOK},
		{"B", ExitOK},
		{"b", ExitOK}, // case-insensitive
		{"A", ExitBelowGrade},
	}
	for _, tt := range tests {
		t.Run(tt.minimum, func(t *testing.T) {
			code, out, errOut := run(t, "scan", "https://github.com", "--api", api, "--fail-below", tt.minimum)
			if code != tt.want {
				t.Fatalf("exit code = %d, want %d (stderr: %s)", code, tt.want, errOut)
			}
			if !strings.Contains(out, "Grade:") {
				t.Errorf("result must be printed even when the gate fails:\n%s", out)
			}
		})
	}
}

func TestScanErrorsExitCodes(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   int
	}{
		{"blocked by SSRF guard", 400, `{"detail":"Blocked target: destination is not a public internet address"}`, ExitBlocked},
		{"unresolvable host", 400, `{"detail":"Could not resolve host 'x.invalid'"}`, ExitScanFailed},
		{"server error", 500, `oops`, ExitScanFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := fakeSecScan(t, tt.status, tt.body)
			code, _, errOut := run(t, "scan", "http://10.0.0.1", "--api", api)
			if code != tt.want {
				t.Fatalf("exit code = %d, want %d (stderr: %s)", code, tt.want, errOut)
			}
			if !strings.Contains(errOut, "Error:") {
				t.Errorf("stderr should explain the error, got %q", errOut)
			}
		})
	}
}

func TestUsageErrors(t *testing.T) {
	api := fakeSecScan(t, http.StatusOK, resultB)
	tests := map[string][]string{
		"no url":         {"scan", "--api", api},
		"two urls":       {"scan", "https://a", "https://b", "--api", api},
		"bad format":     {"scan", "https://a", "--api", api, "-o", "xml"},
		"bad grade":      {"scan", "https://a", "--api", api, "--fail-below", "E"},
		"bad api url":    {"scan", "https://a", "--api", "localhost:8000"},
		"unknown flag":   {"scan", "https://a", "--nope"},
		"unknown subcmd": {"frobnicate"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			if code, _, _ := run(t, args...); code != ExitUsage {
				t.Errorf("exit code = %d, want %d", code, ExitUsage)
			}
		})
	}
}

func TestVersion(t *testing.T) {
	code, out, _ := run(t, "version")
	if code != ExitOK || !strings.HasPrefix(out, "secscan ") {
		t.Fatalf("version: code=%d out=%q", code, out)
	}
}

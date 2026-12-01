package v1alpha1_test

// These tests send HeaderScan objects to a real kube-apiserver (envtest)
// and check that the CRD's OpenAPI schema and CEL rules accept or reject
// them. They test the generated YAML, not the Go structs: if a marker in
// headerscan_types.go is wrong, these fail.

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
	"github.com/vladyslav-krutii/secscan-operator/internal/testenv"
)

var k8s client.Client

// TestMain runs once for the package: start the API server, run all tests,
// stop it. Starting it per test would take seconds each time.
func TestMain(m *testing.M) {
	env, err := testenv.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	k8s = env.Client

	code := m.Run()
	if err := env.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, "stopping envtest:", err)
	}
	os.Exit(code)
}

// newScan builds a HeaderScan with a unique name in the default namespace.
func newScan(t *testing.T, spec v1alpha1.HeaderScanSpec) *v1alpha1.HeaderScan {
	t.Helper()
	name := strings.ToLower(strings.NewReplacer("/", "-", "_", "-", " ", "-").Replace(t.Name()))
	if len(name) > 50 {
		name = name[len(name)-50:]
	}
	return &v1alpha1.HeaderScan{
		ObjectMeta: metav1.ObjectMeta{Name: strings.Trim(name, "-"), Namespace: "default"},
		Spec:       spec,
	}
}

func TestDefaultsAreApplied(t *testing.T) {
	ctx := context.Background()
	hs := newScan(t, v1alpha1.HeaderScanSpec{URL: "https://github.com"})
	if err := k8s.Create(ctx, hs); err != nil {
		t.Fatalf("create: %v", err)
	}
	// Create fills hs with what the API server stored, defaults included.
	if hs.Spec.Interval.Duration != time.Hour {
		t.Errorf("interval = %v, want default 1h", hs.Spec.Interval.Duration)
	}
	if hs.Spec.MinGrade != "B" {
		t.Errorf("minGrade = %q, want default B", hs.Spec.MinGrade)
	}
}

func TestValidSpecsAreAccepted(t *testing.T) {
	tests := map[string]v1alpha1.HeaderScanSpec{
		"https":      {URL: "https://example.com"},
		"http":       {URL: "http://example.com/path?q=1"},
		"at in path": {URL: "https://medium.com/@someone"},
		"min 5m":     {URL: "https://example.com", Interval: metav1.Duration{Duration: 5 * time.Minute}},
		"max 168h":   {URL: "https://example.com", Interval: metav1.Duration{Duration: 168 * time.Hour}},
		"grade F":    {URL: "https://example.com", MinGrade: "F"},
		// The CRD does not judge targets: SecScan's SSRF guard does, and the
		// controller reports BlockedByPolicy. So a private IP is accepted here.
		"private ip":  {URL: "http://10.0.0.1"},
		"metadata ip": {URL: "http://169.254.169.254/latest/meta-data"},
	}
	for name, spec := range tests {
		t.Run(name, func(t *testing.T) {
			if err := k8s.Create(context.Background(), newScan(t, spec)); err != nil {
				t.Fatalf("create rejected a valid spec: %v", err)
			}
		})
	}
}

func TestInvalidSpecsAreRejected(t *testing.T) {
	hour := metav1.Duration{Duration: time.Hour}
	tests := []struct {
		name    string
		spec    v1alpha1.HeaderScanSpec
		message string // part of the error the user sees in kubectl
	}{
		{"empty url", v1alpha1.HeaderScanSpec{URL: ""}, "spec.url"},
		{"not a url", v1alpha1.HeaderScanSpec{URL: "example.com"}, "url must be an absolute URL"},
		{"ftp scheme", v1alpha1.HeaderScanSpec{URL: "ftp://example.com"}, "url scheme must be http or https"},
		{"file scheme", v1alpha1.HeaderScanSpec{URL: "file:///etc/passwd"}, "url"},
		// Fake credentials: the point is that the CRD rejects them.
		{"credentials", v1alpha1.HeaderScanSpec{URL: "https://user:secret@example.com"}, "must not contain credentials"}, // #nosec G101 -- fake credentials: the test checks the CRD rejects them
		{"too long", v1alpha1.HeaderScanSpec{URL: "https://example.com/" + strings.Repeat("a", 2048)}, "spec.url"},
		{"interval 1m", v1alpha1.HeaderScanSpec{URL: "https://example.com", Interval: metav1.Duration{Duration: time.Minute}}, "at least 5m"},
		{"interval 200h", v1alpha1.HeaderScanSpec{URL: "https://example.com", Interval: metav1.Duration{Duration: 200 * time.Hour}}, "at most 168h"},
		{"grade E", v1alpha1.HeaderScanSpec{URL: "https://example.com", Interval: hour, MinGrade: "E"}, "spec.minGrade"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := k8s.Create(context.Background(), newScan(t, tt.spec))
			if !apierrors.IsInvalid(err) {
				t.Fatalf("err = %v, want an Invalid (422) error", err)
			}
			if !strings.Contains(err.Error(), tt.message) {
				t.Errorf("error %q does not mention %q", err, tt.message)
			}
		})
	}
}

// A bad duration string cannot be built with the Go type, so it is sent as
// an unstructured object, the way kubectl would send a typo in YAML.
func TestIntervalMustBeADuration(t *testing.T) {
	obj := map[string]any{
		"apiVersion": "secscan.dev/v1alpha1",
		"kind":       "HeaderScan",
		"metadata":   map[string]any{"name": "bad-interval", "namespace": "default"},
		"spec":       map[string]any{"url": "https://example.com", "interval": "1 hour"},
	}
	u := unstructuredFrom(obj)
	if err := k8s.Create(context.Background(), u); !apierrors.IsInvalid(err) {
		t.Fatalf("err = %v, want Invalid for interval \"1 hour\"", err)
	}
}

func TestStatusIsValidatedToo(t *testing.T) {
	ctx := context.Background()
	hs := newScan(t, v1alpha1.HeaderScanSpec{URL: "https://example.com"})
	if err := k8s.Create(ctx, hs); err != nil {
		t.Fatal(err)
	}

	hs.Status.Grade = "B"
	hs.Status.Score = ptr.To[int32](150)
	if err := k8s.Status().Update(ctx, hs); !apierrors.IsInvalid(err) {
		t.Fatalf("err = %v, want Invalid for score 150", err)
	}

	hs.Status.Score = ptr.To[int32](83)
	if err := k8s.Status().Update(ctx, hs); err != nil {
		t.Fatalf("valid status rejected: %v", err)
	}
}

// The status subresource means a normal update cannot change status: a
// user with "update headerscans" cannot fake a grade A.
func TestStatusCannotBeSetThroughMainResource(t *testing.T) {
	ctx := context.Background()
	hs := newScan(t, v1alpha1.HeaderScanSpec{URL: "https://example.com"})
	if err := k8s.Create(ctx, hs); err != nil {
		t.Fatal(err)
	}

	hs.Status.Grade = "A"
	if err := k8s.Update(ctx, hs); err != nil {
		t.Fatalf("update: %v", err)
	}
	var got v1alpha1.HeaderScan
	if err := k8s.Get(ctx, client.ObjectKeyFromObject(hs), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Grade != "" {
		t.Errorf("status.grade = %q after a main-resource update, want it ignored", got.Status.Grade)
	}
}

func unstructuredFrom(obj map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: obj}
}

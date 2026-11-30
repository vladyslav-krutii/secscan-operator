package controller

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
	"github.com/vladyslav-krutii/secscan-operator/internal/testenv"
	"github.com/vladyslav-krutii/secscan-operator/pkg/secscan"
)

// env is the envtest API server shared by every test in this package.
var env *testenv.Env

func TestMain(m *testing.M) {
	var err error
	env, err = testenv.Start()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	if err := env.Stop(); err != nil {
		fmt.Fprintln(os.Stderr, "stopping envtest:", err)
	}
	os.Exit(code)
}

// fakeScanner returns canned answers and counts calls. A mutex, because the
// manager test calls it from the controller's goroutine.
type fakeScanner struct {
	mu     sync.Mutex
	result *secscan.ScanResult
	err    error
	calls  int
	urls   []string
}

func (f *fakeScanner) Scan(_ context.Context, target string) (*secscan.ScanResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.urls = append(f.urls, target)
	return f.result, f.err
}

func (f *fakeScanner) set(result *secscan.ScanResult, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.result, f.err = result, err
}

func (f *fakeScanner) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// fakeClock is a time source the test moves forward by hand.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// result builds a ScanResult with the given grade, score and missing headers.
func result(grade secscan.Grade, score int, missing ...string) *secscan.ScanResult {
	r := &secscan.ScanResult{URL: "https://example.com", StatusCode: 200, Grade: grade, Score: score}
	r.Headers = append(r.Headers, secscan.HeaderCheck{Name: "strict-transport-security", Present: true, Points: 25})
	for _, name := range missing {
		r.Headers = append(r.Headers, secscan.HeaderCheck{Name: name, Present: false})
	}
	return r
}

// createScan creates a HeaderScan named after the test. generateName adds
// a random suffix, so one test can create several.
func createScan(t *testing.T, spec secscanv1alpha1.HeaderScanSpec) *secscanv1alpha1.HeaderScan {
	t.Helper()
	ctx := context.Background()

	name := strings.ToLower(strings.NewReplacer("/", "-", "_", "-").Replace(t.Name()))
	if len(name) > 50 {
		name = name[len(name)-50:]
	}
	name = strings.Trim(name, "-") + "-"

	hs := &secscanv1alpha1.HeaderScan{
		ObjectMeta: metav1.ObjectMeta{GenerateName: name, Namespace: "default"},
		Spec:       spec,
	}
	if err := env.Client.Create(ctx, hs); err != nil {
		t.Fatalf("create HeaderScan: %v", err)
	}
	t.Cleanup(func() { _ = env.Client.Delete(context.Background(), hs) })
	return hs
}

// get re-reads a HeaderScan from the API server.
func get(t *testing.T, hs *secscanv1alpha1.HeaderScan) *secscanv1alpha1.HeaderScan {
	t.Helper()
	var got secscanv1alpha1.HeaderScan
	if err := env.Client.Get(context.Background(), client.ObjectKeyFromObject(hs), &got); err != nil {
		t.Fatalf("get HeaderScan: %v", err)
	}
	return &got
}

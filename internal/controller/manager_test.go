package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
	"github.com/vladyslav-krutii/secscan-operator/pkg/secscan"
)

// TestManagerEndToEnd wires everything as cmd/main.go does: a real
// manager (watches, cache, work queue), the real HTTP SecScan client and a
// fake SecScan server. Creating a HeaderScan must lead, with no manual
// Reconcile call, to a filled-in status.
func TestManagerEndToEnd(t *testing.T) {
	// Fake SecScan: grade B for public URLs, the real SSRF message for 10.x.
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Query().Get("url"), "http://10.") {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"detail":"Blocked target: destination is not a public internet address"}`))
			return
		}
		_, _ = w.Write([]byte(`{"url":"https://example.com","status_code":200,"score":80,"grade":"B",
			"headers":[{"name":"permissions-policy","present":false,"value":null,"advice":"Add it","points":0,"issues":[]}]}`))
	}))
	defer api.Close()

	scanner, err := secscan.New(api.URL, secscan.WithRateLimit(0))
	if err != nil {
		t.Fatal(err)
	}

	mgr, err := ctrl.NewManager(env.Config, ctrl.Options{
		Scheme:                 env.Scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"}, // no ports in tests
		HealthProbeBindAddress: "0",
		// Controller names are registered process-wide (for metrics); allow
		// this test to build a new manager on every run of go test -count=N.
		Controller: config.Controller{SkipNameValidation: ptr.To(true)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&HeaderScanReconciler{
		Client:   mgr.GetClient(),
		Scanner:  scanner,
		Recorder: mgr.GetEventRecorder("secscan-operator-test"),
	}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	if err := (&IngressReconciler{
		Client:   mgr.GetClient(),
		Scheme:   mgr.GetScheme(),
		Recorder: mgr.GetEventRecorder("secscan-operator-test"),
	}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("manager: %v", err)
		}
	}()

	public := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://example.com"})
	private := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "http://10.0.0.1"})

	// Wait for the controller to act: it runs in its own goroutine.
	eventually(t, 15*time.Second, func() bool {
		got := get(t, public)
		return got.Status.Grade == "B" &&
			meta.IsStatusConditionTrue(got.Status.Conditions, secscanv1alpha1.ConditionReady)
	}, "public HeaderScan never got grade B / Ready=True")

	eventually(t, 15*time.Second, func() bool {
		return meta.IsStatusConditionTrue(get(t, private).Status.Conditions, secscanv1alpha1.ConditionBlockedByPolicy)
	}, "private HeaderScan never got BlockedByPolicy=True")

	// Ingress discovery: annotate an Ingress, and both controllers chain
	// up: Ingress -> HeaderScan created -> scanned -> grade in status.
	ing := newIngress(t, map[string]string{AnnotationScan: "true"}, nil, "shop.example.com")
	eventually(t, 15*time.Second, func() bool {
		hs, ok := ownedScans(t, ing)["http://shop.example.com/"]
		return ok && hs.Status.Grade == "B"
	}, "annotated Ingress never got a scanned HeaderScan")
}

// eventually polls cond until it is true or timeout passes.
func eventually(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal(msg)
}

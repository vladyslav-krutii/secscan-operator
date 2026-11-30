package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	dto "github.com/prometheus/client_model/go"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
	"github.com/vladyslav-krutii/secscan-operator/pkg/secscan"
)

// series returns the value of the gauge series for one HeaderScan, and
// whether such a series exists at all. The metric variables are global, so
// tests filter by namespace/name instead of counting everything.
func series(t *testing.T, g *prometheus.GaugeVec, hs *secscanv1alpha1.HeaderScan) (value float64, url string, ok bool) {
	t.Helper()
	ch := make(chan prometheus.Metric, 100)
	g.Collect(ch)
	close(ch)
	for m := range ch {
		var pb dto.Metric
		if err := m.Write(&pb); err != nil {
			t.Fatal(err)
		}
		labels := map[string]string{}
		for _, l := range pb.GetLabel() {
			labels[l.GetName()] = l.GetValue()
		}
		if labels["namespace"] == hs.Namespace && labels["name"] == hs.Name {
			return pb.GetGauge().GetValue(), labels["url"], true
		}
	}
	return 0, "", false
}

func TestMetricsAfterGoodScan(t *testing.T) {
	h := newHarness(t)
	h.scanner.set(result(secscan.GradeA, 95), nil)
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://example.com", MinGrade: "B"})
	successBefore := testutil.ToFloat64(scansTotal.WithLabelValues(resultSuccess))

	h.reconcile(hs)

	for _, tt := range []struct {
		name string
		g    *prometheus.GaugeVec
		want float64
	}{
		{"grade", gradeGauge, 5},        // A
		{"min_grade", minGradeGauge, 4}, // B
		{"score", scoreGauge, 95},
		{"blocked", blockedGauge, 0},
		{"interval", intervalGauge, 3600},
		{"last_scan", lastScanGauge, float64(h.clock.Now().Unix())},
	} {
		got, url, ok := series(t, tt.g, hs)
		if !ok || got != tt.want {
			t.Errorf("%s = %v (exists %v), want %v", tt.name, got, ok, tt.want)
		}
		if ok && url != "https://example.com" {
			t.Errorf("%s url label = %q", tt.name, url)
		}
	}
	if d := testutil.ToFloat64(scansTotal.WithLabelValues(resultSuccess)) - successBefore; d != 1 {
		t.Errorf("scans_total{result=success} grew by %v, want 1", d)
	}
}

func TestMetricsBlockedTarget(t *testing.T) {
	h := newHarness(t)
	h.scanner.set(nil, &secscan.APIError{StatusCode: 400, Kind: secscan.ErrBlockedByPolicy, Detail: "Blocked target: x"})
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "http://10.0.0.1"})
	blockedBefore := testutil.ToFloat64(scansTotal.WithLabelValues(resultBlocked))

	h.reconcile(hs)

	if v, _, ok := series(t, blockedGauge, hs); !ok || v != 1 {
		t.Errorf("blocked = %v (exists %v), want 1", v, ok)
	}
	// Never graded: no grade series at all, so "grade < min_grade" cannot
	// fire on missing data.
	if _, _, ok := series(t, gradeGauge, hs); ok {
		t.Error("grade series exists for a target that was never graded")
	}
	if d := testutil.ToFloat64(scansTotal.WithLabelValues(resultBlocked)) - blockedBefore; d != 1 {
		t.Errorf("scans_total{result=blocked} grew by %v, want 1", d)
	}
}

func TestMetricsFollowURLChangeAndDeletion(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.scanner.set(result(secscan.GradeB, 80), nil)
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://old.example.com"})
	h.reconcile(hs)

	// New URL: the series with the old url label must disappear.
	got := get(t, hs)
	got.Spec.URL = "https://new.example.com"
	if err := env.Client.Update(ctx, got); err != nil {
		t.Fatal(err)
	}
	h.reconcile(hs)
	if _, url, _ := series(t, scoreGauge, hs); url != "https://new.example.com" {
		t.Errorf("score url label = %q, want the new URL only", url)
	}

	// Deleted HeaderScan: all its series go.
	if err := env.Client.Delete(ctx, got); err != nil {
		t.Fatal(err)
	}
	if _, err := h.r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(hs)}); err != nil {
		t.Fatal(err)
	}
	for _, g := range targetGauges {
		if _, _, ok := series(t, g, hs); ok {
			t.Errorf("series left behind after deletion: %v", g)
		}
	}
}

func TestMetricsRestoredWithoutScanning(t *testing.T) {
	h := newHarness(t)
	h.scanner.set(result(secscan.GradeC, 65), nil)
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://example.com"})
	h.reconcile(hs)

	// Simulate an operator restart: the process forgets every series.
	forgetTarget(hs.Namespace, hs.Name)
	h.clock.Advance(time.Minute) // not due yet
	h.reconcile(hs)

	if h.scanner.callCount() != 1 {
		t.Fatalf("scanner called %d times, want 1", h.scanner.callCount())
	}
	if v, _, ok := series(t, gradeGauge, hs); !ok || v != 3 {
		t.Errorf("grade after restart = %v (exists %v), want 3 (C) restored from status", v, ok)
	}
}

// The metrics must be served by the manager: registered in
// controller-runtime's registry under their documented names.
func TestMetricsRegistered(t *testing.T) {
	families, err := metrics.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, f := range families {
		names[f.GetName()] = true
	}
	for _, want := range []string{
		"secscan_operator_scans_total",
		"secscan_operator_scan_duration_seconds",
	} {
		if !names[want] {
			t.Errorf("metric %s not registered; have %v", want, strings.Join(keysOf(names), ", "))
		}
	}
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

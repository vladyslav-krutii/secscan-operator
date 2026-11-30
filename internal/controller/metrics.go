/*
Copyright 2026 Vladyslav Krutii.

Licensed under the MIT License. See LICENSE in the repository root.
*/

package controller

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
)

// Prometheus metrics. They are registered in controller-runtime's registry,
// so they are served on the manager's existing /metrics endpoint (HTTPS +
// authn/authz) next to the built-in controller_runtime_* metrics.
//
// Prefix secscan_operator_ keeps them apart from SecScan's own secscan_*
// metrics: both may end up in the same Prometheus.
//
// Per-HeaderScan gauges are set from status on every reconcile, not only
// after a scan, so they are correct again right after an operator restart.

// Scan results, used as the "result" label of scansTotal.
const (
	resultSuccess     = "success"
	resultBelowMin    = "below_min"
	resultBlocked     = "blocked"
	resultInvalid     = "invalid"
	resultRateLimited = "rate_limited"
	resultUnavailable = "unavailable"
	resultFailed      = "failed"
)

var targetLabels = []string{"namespace", "name", "url"}

var (
	gradeGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "secscan_operator_headerscan_grade",
		Help: "Last grade of a HeaderScan as a number: A=5, B=4, C=3, D=2, F=1 (absent if never graded).",
	}, targetLabels)

	minGradeGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "secscan_operator_headerscan_min_grade",
		Help: "spec.minGrade of a HeaderScan as a number (A=5 ... F=1). Alert: grade < min_grade.",
	}, targetLabels)

	scoreGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "secscan_operator_headerscan_score",
		Help: "Last score of a HeaderScan, 0-100.",
	}, targetLabels)

	blockedGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "secscan_operator_headerscan_blocked",
		Help: "1 if SecScan's policy (SSRF guard) refused the target, else 0.",
	}, targetLabels)

	lastScanGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "secscan_operator_headerscan_last_scan_timestamp_seconds",
		Help: "Unix time of the last scan attempt of a HeaderScan.",
	}, targetLabels)

	intervalGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "secscan_operator_headerscan_interval_seconds",
		Help: "spec.interval of a HeaderScan in seconds (for staleness alerts).",
	}, targetLabels)

	scansTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "secscan_operator_scans_total",
		Help: "Scans by result: success, below_min, blocked, invalid, rate_limited, unavailable, failed.",
	}, []string{"result"})

	scanDuration = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name: "secscan_operator_scan_duration_seconds",
		Help: "Time of one scan through the SecScan API, client retries included.",
		// SecScan's own deadline is 10 s; retries can push a call past it.
		Buckets: []float64{0.25, 0.5, 1, 2, 5, 10, 20, 30, 60, 120},
	})
)

func init() {
	metrics.Registry.MustRegister(gradeGauge, minGradeGauge, scoreGauge, blockedGauge,
		lastScanGauge, intervalGauge, scansTotal, scanDuration)
	// Pre-create every result series at 0, so rate() and alerts work before
	// the first failure ever happens.
	for _, r := range []string{resultSuccess, resultBelowMin, resultBlocked, resultInvalid,
		resultRateLimited, resultUnavailable, resultFailed} {
		scansTotal.WithLabelValues(r)
	}
}

// gradeValue maps a grade to the number used in metrics (0 = no grade).
func gradeValue(g secscanv1alpha1.Grade) float64 {
	switch g {
	case "A":
		return 5
	case "B":
		return 4
	case "C":
		return 3
	case "D":
		return 2
	case "F":
		return 1
	default:
		return 0
	}
}

// targetGauges lists every per-HeaderScan gauge, for setting and deleting.
var targetGauges = []*prometheus.GaugeVec{
	gradeGauge, minGradeGauge, scoreGauge, blockedGauge, lastScanGauge, intervalGauge,
}

// forgetTarget removes all series of one HeaderScan (deleted, or its URL
// changed so the old url label is stale).
func forgetTarget(namespace, name string) {
	for _, g := range targetGauges {
		g.DeletePartialMatch(prometheus.Labels{"namespace": namespace, "name": name})
	}
}

// recordTarget sets the per-HeaderScan gauges from its status.
func recordTarget(hs *secscanv1alpha1.HeaderScan) {
	forgetTarget(hs.Namespace, hs.Name)
	labels := prometheus.Labels{"namespace": hs.Namespace, "name": hs.Name, "url": hs.Spec.URL}

	minGrade := hs.Spec.MinGrade
	if minGrade == "" {
		minGrade = DefaultMinGrade
	}
	minGradeGauge.With(labels).Set(gradeValue(minGrade))

	interval := hs.Spec.Interval.Duration
	if interval <= 0 {
		interval = DefaultInterval
	}
	intervalGauge.With(labels).Set(interval.Seconds())

	blocked := 0.0
	if isBlocked(hs) {
		blocked = 1
	}
	blockedGauge.With(labels).Set(blocked)

	// Grade and score only exist after a successful scan; an absent series
	// (not a 0) means "unknown", so alerts do not fire on missing data.
	if v := gradeValue(hs.Status.Grade); v > 0 {
		gradeGauge.With(labels).Set(v)
	}
	if hs.Status.Score != nil {
		scoreGauge.With(labels).Set(float64(*hs.Status.Score))
	}
	if hs.Status.LastScanTime != nil {
		lastScanGauge.With(labels).Set(float64(hs.Status.LastScanTime.Unix()))
	}
}

// observeScan counts one scan and its duration.
func observeScan(result string, d time.Duration) {
	scansTotal.WithLabelValues(result).Inc()
	scanDuration.Observe(d.Seconds())
}

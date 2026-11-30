package controller

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
	"github.com/vladyslav-krutii/secscan-operator/pkg/secscan"
)

// harness bundles a reconciler wired to fakes, so each test reads like
// "given this SecScan answer, after Reconcile the status is ...".
type harness struct {
	t        *testing.T
	scanner  *fakeScanner
	clock    *fakeClock
	recorder *events.FakeRecorder
	r        *HeaderScanReconciler
}

func newHarness(t *testing.T) *harness {
	h := &harness{
		t:        t,
		scanner:  &fakeScanner{},
		clock:    &fakeClock{now: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)},
		recorder: events.NewFakeRecorder(100),
	}
	h.r = &HeaderScanReconciler{
		Client:   env.Client,
		Scanner:  h.scanner,
		Recorder: h.recorder,
		Now:      h.clock.Now,
	}
	return h
}

// reconcile runs one Reconcile for hs, as controller-runtime would.
func (h *harness) reconcile(hs *secscanv1alpha1.HeaderScan) ctrl.Result {
	h.t.Helper()
	res, err := h.r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(hs)})
	if err != nil {
		h.t.Fatalf("Reconcile: %v", err)
	}
	return res
}

// events drains the fake recorder ("<type> <reason> <note>" strings).
func (h *harness) events() []string {
	var out []string
	for {
		select {
		case e := <-h.recorder.Events:
			out = append(out, e)
		default:
			return out
		}
	}
}

// wantConditions checks the status of Ready, Degraded and BlockedByPolicy,
// and that all three carry the expected reason.
func wantConditions(t *testing.T, hs *secscanv1alpha1.HeaderScan, ready, degraded, blocked metav1.ConditionStatus, reason string) {
	t.Helper()
	for typ, want := range map[string]metav1.ConditionStatus{
		secscanv1alpha1.ConditionReady:           ready,
		secscanv1alpha1.ConditionDegraded:        degraded,
		secscanv1alpha1.ConditionBlockedByPolicy: blocked,
	} {
		c := meta.FindStatusCondition(hs.Status.Conditions, typ)
		if c == nil {
			t.Errorf("condition %s missing", typ)
			continue
		}
		if c.Status != want || c.Reason != reason {
			t.Errorf("condition %s = %s/%s, want %s/%s (message %q)", typ, c.Status, c.Reason, want, reason, c.Message)
		}
	}
}

func TestReconcileGoodGrade(t *testing.T) {
	h := newHarness(t)
	h.scanner.set(result(secscan.GradeA, 95), nil)
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://example.com", MinGrade: "B"})

	res := h.reconcile(hs)

	if res.RequeueAfter != time.Hour {
		t.Errorf("RequeueAfter = %v, want the 1h interval", res.RequeueAfter)
	}
	got := get(t, hs)
	if got.Status.Grade != "A" || got.Status.Score == nil || *got.Status.Score != 95 {
		t.Errorf("status grade/score = %q/%v, want A/95", got.Status.Grade, got.Status.Score)
	}
	if got.Status.ObservedGeneration != got.Generation {
		t.Errorf("observedGeneration = %d, want %d", got.Status.ObservedGeneration, got.Generation)
	}
	wantTime := h.clock.Now()
	if got.Status.LastScanTime == nil || !got.Status.LastScanTime.Time.Equal(wantTime) {
		t.Errorf("lastScanTime = %v, want %v", got.Status.LastScanTime, wantTime)
	}
	if got.Status.NextScanTime == nil || !got.Status.NextScanTime.Time.Equal(wantTime.Add(time.Hour)) {
		t.Errorf("nextScanTime = %v, want %v", got.Status.NextScanTime, wantTime.Add(time.Hour))
	}
	wantConditions(t, got, metav1.ConditionTrue, metav1.ConditionFalse, metav1.ConditionFalse, secscanv1alpha1.ReasonScanSucceeded)
	if ev := h.events(); len(ev) != 1 || !strings.HasPrefix(ev[0], "Normal ScanSucceeded") {
		t.Errorf("events = %v, want one Normal ScanSucceeded", ev)
	}
}

func TestReconcileGradeBelowMinimum(t *testing.T) {
	h := newHarness(t)
	h.scanner.set(result(secscan.GradeD, 45, "content-security-policy", "permissions-policy"), nil)
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://example.com", MinGrade: "B"})

	h.reconcile(hs)

	got := get(t, hs)
	wantConditions(t, got, metav1.ConditionFalse, metav1.ConditionTrue, metav1.ConditionFalse, secscanv1alpha1.ReasonGradeBelowMinimum)
	if fmt.Sprint(got.Status.MissingHeaders) != "[content-security-policy permissions-policy]" {
		t.Errorf("missingHeaders = %v", got.Status.MissingHeaders)
	}
	if ev := h.events(); len(ev) != 1 || !strings.HasPrefix(ev[0], "Warning GradeBelowMinimum") {
		t.Errorf("events = %v, want one Warning GradeBelowMinimum", ev)
	}
}

func TestReconcileNotDueDoesNotScan(t *testing.T) {
	h := newHarness(t)
	h.scanner.set(result(secscan.GradeA, 95), nil)
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://example.com"})
	h.reconcile(hs) // first scan

	h.clock.Advance(20 * time.Minute)
	res := h.reconcile(hs)

	if n := h.scanner.callCount(); n != 1 {
		t.Errorf("scanner called %d times, want 1 (second reconcile was early)", n)
	}
	if res.RequeueAfter != 40*time.Minute {
		t.Errorf("RequeueAfter = %v, want the remaining 40m", res.RequeueAfter)
	}

	h.clock.Advance(40 * time.Minute) // now due
	h.reconcile(hs)
	if n := h.scanner.callCount(); n != 2 {
		t.Errorf("scanner called %d times after the interval, want 2", n)
	}
}

func TestReconcileBlockedByPolicy(t *testing.T) {
	h := newHarness(t)
	h.scanner.set(result(secscan.GradeA, 95), nil)
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "http://10.0.0.1"})
	h.reconcile(hs) // pretend it once scanned fine, to see old data cleared
	h.events()

	blocked := &secscan.APIError{StatusCode: 400, Kind: secscan.ErrBlockedByPolicy,
		Detail: "Blocked target: destination is not a public internet address"}
	h.scanner.set(nil, blocked)
	h.clock.Advance(time.Hour)
	res := h.reconcile(hs)

	if res.RequeueAfter != 0 {
		t.Errorf("RequeueAfter = %v, want 0: a blocked target is not retried", res.RequeueAfter)
	}
	got := get(t, hs)
	wantConditions(t, got, metav1.ConditionFalse, metav1.ConditionFalse, metav1.ConditionTrue, secscanv1alpha1.ReasonTargetBlocked)
	if got.Status.Grade != "" || got.Status.Score != nil || got.Status.NextScanTime != nil {
		t.Errorf("old results not cleared: grade=%q score=%v next=%v", got.Status.Grade, got.Status.Score, got.Status.NextScanTime)
	}
	c := meta.FindStatusCondition(got.Status.Conditions, secscanv1alpha1.ConditionBlockedByPolicy)
	if !strings.Contains(c.Message, "not a public internet address") {
		t.Errorf("condition message %q should carry SecScan's reason", c.Message)
	}
	if ev := h.events(); len(ev) != 1 || !strings.HasPrefix(ev[0], "Warning TargetBlocked") {
		t.Errorf("events = %v, want one Warning TargetBlocked", ev)
	}

	// Even much later, no new attempt while the spec is unchanged.
	h.clock.Advance(24 * time.Hour)
	h.reconcile(hs)
	if n := h.scanner.callCount(); n != 2 {
		t.Fatalf("scanner called %d times, want 2: blocked target must not be retried", n)
	}

	// Fixing the spec (new generation) triggers a fresh scan.
	got.Spec.URL = "https://example.com"
	if err := env.Client.Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	h.scanner.set(result(secscan.GradeA, 95), nil)
	h.reconcile(hs)
	if n := h.scanner.callCount(); n != 3 {
		t.Fatalf("scanner called %d times, want 3 after the spec change", n)
	}
	wantConditions(t, get(t, hs), metav1.ConditionTrue, metav1.ConditionFalse, metav1.ConditionFalse, secscanv1alpha1.ReasonScanSucceeded)
}

func TestReconcileRateLimitedRequeuesWithRetryAfter(t *testing.T) {
	h := newHarness(t)
	limited := &secscan.APIError{StatusCode: 429, Kind: secscan.ErrRateLimited,
		Detail: "Rate limit exceeded", RetryAfter: 45 * time.Second}
	h.scanner.set(nil, limited)
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://example.com"})

	res := h.reconcile(hs)

	if res.RequeueAfter != 45*time.Second {
		t.Errorf("RequeueAfter = %v, want Retry-After 45s", res.RequeueAfter)
	}
	got := get(t, hs)
	// SecScan's trouble says nothing about the target: Ready is Unknown.
	wantConditions(t, got, metav1.ConditionUnknown, metav1.ConditionTrue, metav1.ConditionFalse, secscanv1alpha1.ReasonRateLimited)

	// An immediate re-run (e.g. a watch event) must not hit SecScan again.
	h.reconcile(hs)
	if n := h.scanner.callCount(); n != 1 {
		t.Errorf("scanner called %d times, want 1: no hot loop", n)
	}
}

func TestRetryDelay(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		interval time.Duration
		want     time.Duration
	}{
		{"no hint", secscan.ErrUnavailable, time.Hour, MinRetryDelay},
		{"short hint", &secscan.APIError{Kind: secscan.ErrBusy, RetryAfter: time.Second}, time.Hour, MinRetryDelay},
		{"long hint", &secscan.APIError{Kind: secscan.ErrRateLimited, RetryAfter: 2 * time.Minute}, time.Hour, 2 * time.Minute},
		{"capped by interval", &secscan.APIError{Kind: secscan.ErrRateLimited, RetryAfter: 3 * time.Hour}, time.Hour, time.Hour},
	}
	for _, tt := range tests {
		if got := retryDelay(tt.err, tt.interval); got != tt.want {
			t.Errorf("%s: retryDelay = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestReconcileUnreachableKeepsLastGrade(t *testing.T) {
	h := newHarness(t)
	h.scanner.set(result(secscan.GradeB, 80), nil)
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://example.com"})
	h.reconcile(hs)

	h.scanner.set(nil, fmt.Errorf("secscan: %w: connection refused", secscan.ErrUnavailable))
	h.clock.Advance(time.Hour)
	res := h.reconcile(hs)

	if res.RequeueAfter != MinRetryDelay {
		t.Errorf("RequeueAfter = %v, want %v", res.RequeueAfter, MinRetryDelay)
	}
	got := get(t, hs)
	if got.Status.Grade != "B" {
		t.Errorf("grade = %q, want the last good grade B kept", got.Status.Grade)
	}
	wantConditions(t, got, metav1.ConditionUnknown, metav1.ConditionTrue, metav1.ConditionFalse, secscanv1alpha1.ReasonSecScanUnavailable)
}

func TestReconcileInvalidTarget(t *testing.T) {
	h := newHarness(t)
	h.scanner.set(nil, &secscan.APIError{StatusCode: 400, Kind: secscan.ErrInvalidTarget,
		Detail: "Could not resolve host 'nope.invalid'"})
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://nope.invalid"})

	res := h.reconcile(hs)

	if res.RequeueAfter != time.Hour {
		t.Errorf("RequeueAfter = %v, want the normal interval (DNS may be fixed)", res.RequeueAfter)
	}
	wantConditions(t, get(t, hs), metav1.ConditionFalse, metav1.ConditionTrue, metav1.ConditionFalse, secscanv1alpha1.ReasonInvalidTarget)
}

func TestReconcileDeletedObject(t *testing.T) {
	h := newHarness(t)
	res, err := h.r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: "default", Name: "does-not-exist"},
	})
	if err != nil || res != (ctrl.Result{}) {
		t.Fatalf("Reconcile of a missing object = %+v, %v; want empty result, nil", res, err)
	}
	if h.scanner.callCount() != 0 {
		t.Error("scanner must not be called for a deleted object")
	}
}

// Condition timestamps must only move when the status flips, so
// "since when is this Degraded?" has a true answer.
func TestLastTransitionTimeOnlyChangesOnFlip(t *testing.T) {
	h := newHarness(t)
	h.scanner.set(result(secscan.GradeA, 95), nil)
	hs := createScan(t, secscanv1alpha1.HeaderScanSpec{URL: "https://example.com"})
	h.reconcile(hs)
	first := meta.FindStatusCondition(get(t, hs).Status.Conditions, secscanv1alpha1.ConditionReady).LastTransitionTime

	// The API server stores times with second precision; move far enough
	// that a wrongly bumped timestamp would be visible.
	time.Sleep(1100 * time.Millisecond)
	h.clock.Advance(time.Hour)
	h.reconcile(hs) // same result again
	second := meta.FindStatusCondition(get(t, hs).Status.Conditions, secscanv1alpha1.ConditionReady).LastTransitionTime

	if !first.Equal(&second) {
		t.Errorf("lastTransitionTime moved from %v to %v without a status change", first, second)
	}
}

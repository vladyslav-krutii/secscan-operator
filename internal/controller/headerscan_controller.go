/*
Copyright 2026 Vladyslav Krutii.

Licensed under the MIT License. See LICENSE in the repository root.
*/

// Package controller contains the reconcilers of secscan-operator.
package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
	"github.com/vladyslav-krutii/secscan-operator/pkg/secscan"
)

const (
	// DefaultInterval is used if spec.interval is somehow empty (the CRD
	// defaults it to 1h, so this is only a safety net).
	DefaultInterval = time.Hour
	// DefaultMinGrade matches the CRD default of spec.minGrade.
	DefaultMinGrade secscanv1alpha1.Grade = "B"
	// MinRetryDelay is the shortest wait after a temporary failure, so a
	// broken SecScan is never hammered (no hot loop).
	MinRetryDelay = 30 * time.Second
	// scanTimeout bounds one Reconcile's call to SecScan, retries included.
	scanTimeout = 2 * time.Minute
)

// Scanner is the part of the SecScan client the controller uses. An
// interface, so tests can pass a fake instead of a real HTTP client.
type Scanner interface {
	Scan(ctx context.Context, target string) (*secscan.ScanResult, error)
}

// HeaderScanReconciler scans the URL of each HeaderScan through SecScan
// and writes the result into its status.
type HeaderScanReconciler struct {
	client.Client
	Scanner  Scanner
	Recorder events.EventRecorder
	// Now returns the current time; tests replace it with a fixed clock.
	Now func() time.Time
}

// RBAC markers: controller-gen turns these into config/rbac/role.yaml.
// Only what the controller needs: read HeaderScans, write their status,
// emit Events. See docs/DECISIONS.md D2.6 and D3.6.
// +kubebuilder:rbac:groups=secscan.dev,resources=headerscans,verbs=get;list;watch
// +kubebuilder:rbac:groups=secscan.dev,resources=headerscans/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Reconcile brings one HeaderScan's status up to date.
//
// It is level-triggered: it does not care *why* it was called (create,
// edit, timer, operator restart). It looks at the object and decides:
//  1. not due yet          -> come back when it is (RequeueAfter)
//  2. blocked by policy    -> do nothing until the spec changes
//  3. otherwise            -> scan, write status, schedule the next scan
func (r *HeaderScanReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var hs secscanv1alpha1.HeaderScan
	if err := r.Get(ctx, req.NamespacedName, &hs); err != nil {
		if apierrors.IsNotFound(err) {
			// Deleted: drop its metric series, so Grafana and alerts do
			// not keep showing a target that no longer exists.
			forgetTarget(req.Namespace, req.Name)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	now := r.now()
	specChanged := hs.Status.ObservedGeneration != hs.Generation

	if !specChanged {
		// SecScan refused this target. Asking again on a timer would only
		// fill SecScan's logs with blocked-target warnings; the user has to
		// change the spec (e.g. fix the URL). See D3.3.
		if isBlocked(&hs) {
			recordTarget(&hs)
			return ctrl.Result{}, nil
		}
		if next := hs.Status.NextScanTime; next != nil && now.Before(next.Time) {
			recordTarget(&hs) // metrics right after an operator restart
			return ctrl.Result{RequeueAfter: next.Sub(now)}, nil
		}
	}

	// The informer cache is shared: work on a copy and patch the
	// difference, so a concurrent spec edit is not overwritten.
	base := hs.DeepCopy()

	scanCtx, cancel := context.WithTimeout(ctx, scanTimeout)
	defer cancel()
	start := time.Now()
	result, scanErr := r.Scanner.Scan(scanCtx, hs.Spec.URL)
	elapsed := time.Since(start)
	log.V(1).Info("scan finished", "url", hs.Spec.URL, "duration", elapsed, "error", scanErr)
	observeScan(scanResultLabel(&hs, result, scanErr), elapsed)

	now = r.now()
	requeue := r.applyScanResult(&hs, result, scanErr, now)

	if err := r.Status().Patch(ctx, &hs, client.MergeFrom(base)); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		// Returning the error makes controller-runtime retry with its own
		// exponential backoff (5 ms ... ~16 min).
		return ctrl.Result{}, fmt.Errorf("updating status: %w", err)
	}
	recordTarget(&hs)
	return requeue, nil
}

// isBlocked reports whether SecScan's policy refused this HeaderScan's target.
func isBlocked(hs *secscanv1alpha1.HeaderScan) bool {
	return meta.IsStatusConditionTrue(hs.Status.Conditions, secscanv1alpha1.ConditionBlockedByPolicy)
}

// scanResultLabel turns a scan outcome into the "result" metric label.
func scanResultLabel(hs *secscanv1alpha1.HeaderScan, result *secscan.ScanResult, err error) string {
	switch {
	case err == nil:
		minimum := hs.Spec.MinGrade
		if minimum == "" {
			minimum = DefaultMinGrade
		}
		if !result.Grade.AtLeast(secscan.Grade(minimum)) {
			return resultBelowMin
		}
		return resultSuccess
	case errors.Is(err, secscan.ErrBlockedByPolicy):
		return resultBlocked
	case errors.Is(err, secscan.ErrInvalidTarget):
		return resultInvalid
	case errors.Is(err, secscan.ErrRateLimited), errors.Is(err, secscan.ErrBusy):
		return resultRateLimited
	case errors.Is(err, secscan.ErrUnavailable):
		return resultUnavailable
	default:
		return resultFailed
	}
}

// applyScanResult writes the outcome of a scan into hs.Status, emits an
// Event and returns when to reconcile again.
func (r *HeaderScanReconciler) applyScanResult(hs *secscanv1alpha1.HeaderScan, result *secscan.ScanResult, scanErr error, now time.Time) ctrl.Result {
	interval := hs.Spec.Interval.Duration
	if interval <= 0 {
		interval = DefaultInterval
	}
	st := &hs.Status
	st.ObservedGeneration = hs.Generation
	st.LastScanTime = &metav1.Time{Time: now}

	if scanErr == nil {
		r.applySuccess(hs, result)
		st.NextScanTime = &metav1.Time{Time: now.Add(interval)}
		return ctrl.Result{RequeueAfter: interval}
	}

	msg := truncate(scanErr.Error(), 512)
	switch {
	case errors.Is(scanErr, secscan.ErrBlockedByPolicy):
		// The target is out of bounds: old results would be misleading.
		st.Grade, st.Score, st.MissingHeaders, st.NextScanTime = "", nil, nil, nil
		r.setConditions(hs, metav1.ConditionFalse, metav1.ConditionFalse, metav1.ConditionTrue,
			secscanv1alpha1.ReasonTargetBlocked, msg)
		r.event(hs, corev1.EventTypeWarning, secscanv1alpha1.ReasonTargetBlocked,
			"SecScan refused the target: %s", msg)
		return ctrl.Result{} // not requeued: waits for a spec change

	case errors.Is(scanErr, secscan.ErrInvalidTarget):
		// e.g. DNS does not resolve. May be fixed later, so retry on the
		// normal schedule. The last good grade stays in status.grade.
		st.NextScanTime = &metav1.Time{Time: now.Add(interval)}
		r.setConditions(hs, metav1.ConditionFalse, metav1.ConditionTrue, metav1.ConditionFalse,
			secscanv1alpha1.ReasonInvalidTarget, msg)
		r.event(hs, corev1.EventTypeWarning, secscanv1alpha1.ReasonInvalidTarget,
			"Target could not be scanned: %s", msg)
		return ctrl.Result{RequeueAfter: interval}

	default:
		// Temporary trouble on SecScan's side (429, 503, 504, unreachable,
		// timeout). The target's headers are not known to be bad, so Ready
		// becomes Unknown instead of False: no false alarm.
		delay := retryDelay(scanErr, interval)
		st.NextScanTime = &metav1.Time{Time: now.Add(delay)}
		reason := temporaryReason(scanErr)
		r.setConditions(hs, metav1.ConditionUnknown, metav1.ConditionTrue, metav1.ConditionFalse, reason, msg)
		r.event(hs, corev1.EventTypeWarning, reason, "Scan failed, retrying in %s: %s", delay, msg)
		return ctrl.Result{RequeueAfter: delay}
	}
}

// applySuccess copies a successful result into the status.
func (r *HeaderScanReconciler) applySuccess(hs *secscanv1alpha1.HeaderScan, result *secscan.ScanResult) {
	st := &hs.Status
	score := int32(result.Score) //nolint:gosec // G115: validated 0..100 by the client
	st.Grade = secscanv1alpha1.Grade(result.Grade)
	st.Score = &score
	st.MissingHeaders = result.MissingHeaders()

	minimum := secscan.Grade(hs.Spec.MinGrade)
	if minimum == "" {
		minimum = secscan.Grade(DefaultMinGrade)
	}
	if result.Grade.AtLeast(minimum) {
		msg := fmt.Sprintf("Grade %s (score %d) meets the minimum %s", result.Grade, result.Score, minimum)
		r.setConditions(hs, metav1.ConditionTrue, metav1.ConditionFalse, metav1.ConditionFalse,
			secscanv1alpha1.ReasonScanSucceeded, msg)
		r.event(hs, corev1.EventTypeNormal, secscanv1alpha1.ReasonScanSucceeded, "%s", msg)
		return
	}
	msg := fmt.Sprintf("Grade %s (score %d) is below the minimum %s", result.Grade, result.Score, minimum)
	if len(st.MissingHeaders) > 0 {
		msg += fmt.Sprintf("; missing: %v", st.MissingHeaders)
	}
	r.setConditions(hs, metav1.ConditionFalse, metav1.ConditionTrue, metav1.ConditionFalse,
		secscanv1alpha1.ReasonGradeBelowMinimum, msg)
	r.event(hs, corev1.EventTypeWarning, secscanv1alpha1.ReasonGradeBelowMinimum, "%s", msg)
}

// setConditions sets all three conditions at once, so they never
// contradict each other. meta.SetStatusCondition only bumps
// lastTransitionTime when a condition's status actually changes.
func (r *HeaderScanReconciler) setConditions(hs *secscanv1alpha1.HeaderScan, ready, degraded, blocked metav1.ConditionStatus, reason, message string) {
	for _, c := range []struct {
		typ    string
		status metav1.ConditionStatus
	}{
		{secscanv1alpha1.ConditionReady, ready},
		{secscanv1alpha1.ConditionDegraded, degraded},
		{secscanv1alpha1.ConditionBlockedByPolicy, blocked},
	} {
		meta.SetStatusCondition(&hs.Status.Conditions, metav1.Condition{
			Type:               c.typ,
			Status:             c.status,
			Reason:             reason,
			Message:            message,
			ObservedGeneration: hs.Generation,
		})
	}
}

// event records a Kubernetes Event on the HeaderScan (kubectl describe hs).
func (r *HeaderScanReconciler) event(hs *secscanv1alpha1.HeaderScan, eventType, reason, note string, args ...any) {
	if r.Recorder == nil {
		return
	}
	r.Recorder.Eventf(hs, nil, eventType, reason, "Scan", note, args...)
}

func (r *HeaderScanReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// retryDelay decides how long to wait after a temporary failure: what
// SecScan asked for (Retry-After), but at least MinRetryDelay and never
// longer than the normal interval.
func retryDelay(err error, interval time.Duration) time.Duration {
	delay := MinRetryDelay
	var apiErr *secscan.APIError
	if errors.As(err, &apiErr) && apiErr.RetryAfter > delay {
		delay = apiErr.RetryAfter
	}
	return min(delay, interval)
}

// temporaryReason maps a temporary error to a condition reason.
func temporaryReason(err error) string {
	switch {
	case errors.Is(err, secscan.ErrRateLimited), errors.Is(err, secscan.ErrBusy):
		return secscanv1alpha1.ReasonRateLimited
	case errors.Is(err, secscan.ErrUnavailable):
		return secscanv1alpha1.ReasonSecScanUnavailable
	default:
		return secscanv1alpha1.ReasonScanFailed
	}
}

// truncate keeps condition messages and events short.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// SetupWithManager registers the controller with the manager.
func (r *HeaderScanReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		// GenerationChangedPredicate: only spec edits trigger a reconcile,
		// not our own status patches (they do not bump metadata.generation).
		// Without it every status write would wake the controller again.
		For(&secscanv1alpha1.HeaderScan{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("headerscan").
		Complete(r)
}

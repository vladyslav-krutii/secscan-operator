/*
Copyright 2026 Vladyslav Krutii.

Licensed under the MIT License. See LICENSE in the repository root.
*/

// Package controller contains the reconcilers of secscan-operator.
package controller

import (
	"context"

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
)

// HeaderScanReconciler reconciles a HeaderScan object
type HeaderScanReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// RBAC markers: controller-gen turns these into config/rbac/role.yaml.
// Only what the controller needs: read HeaderScans, write their status.
// (kubebuilder's default also grants create/update/delete and finalizers;
// removed - see docs/DECISIONS.md D2.6.)
// +kubebuilder:rbac:groups=secscan.dev,resources=headerscans,verbs=get;list;watch
// +kubebuilder:rbac:groups=secscan.dev,resources=headerscans/status,verbs=get;update;patch

// Reconcile is called whenever a HeaderScan changes (and, from Phase 3, when
// its interval elapses). Phase 2 only registers the controller; the scan
// logic arrives in Phase 3.
func (r *HeaderScanReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logf.FromContext(ctx).V(1).Info("reconcile", "headerscan", req.NamespacedName)
	return ctrl.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *HeaderScanReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&secscanv1alpha1.HeaderScan{}).
		Named("headerscan").
		Complete(r)
}

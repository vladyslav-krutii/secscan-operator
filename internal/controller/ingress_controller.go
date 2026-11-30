/*
Copyright 2026 Vladyslav Krutii.

Licensed under the MIT License. See LICENSE in the repository root.
*/

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
)

// Annotations a user puts on an Ingress, and the label/annotation the
// operator puts on the HeaderScans it creates.
const (
	// AnnotationScan opts an Ingress in: secscan.dev/scan: "true".
	AnnotationScan = "secscan.dev/scan"
	// AnnotationInterval optionally sets spec.interval, e.g. "6h".
	AnnotationInterval = "secscan.dev/interval"
	// AnnotationMinGrade optionally sets spec.minGrade, e.g. "A".
	AnnotationMinGrade = "secscan.dev/min-grade"

	// LabelIngress marks a HeaderScan as created for an Ingress. The value
	// is the Ingress UID: names can be 253 chars, label values only 63.
	LabelIngress = "secscan.dev/ingress-uid"
	// AnnotationHost records which Ingress host a HeaderScan scans.
	AnnotationHost = "secscan.dev/host"
)

// IngressReconciler keeps one HeaderScan per host of every Ingress that
// has the annotation secscan.dev/scan: "true".
type IngressReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder
}

// +kubebuilder:rbac:groups=networking.k8s.io,resources=ingresses,verbs=get;list;watch
// +kubebuilder:rbac:groups=secscan.dev,resources=headerscans,verbs=create;update;patch;delete

// Reconcile makes the HeaderScans owned by one Ingress match its hosts:
// create the missing ones, update changed ones, delete the leftovers.
func (r *IngressReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := logf.FromContext(ctx)

	var ing networkingv1.Ingress
	if err := r.Get(ctx, req.NamespacedName, &ing); err != nil {
		// Deleted Ingress: Kubernetes garbage collection removes the
		// HeaderScans through their ownerReferences. Nothing to do.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !ing.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil // being deleted: GC will clean up
	}

	desired := map[string]bool{} // HeaderScan name -> wanted
	var errs []error

	if ing.Annotations[AnnotationScan] == "true" {
		for _, t := range targets(&ing) {
			name := headerScanName(ing.Name, t.host)
			desired[name] = true
			if err := r.ensureHeaderScan(ctx, &ing, name, t); err != nil {
				errs = append(errs, err)
			}
		}
	}

	if err := r.deleteLeftovers(ctx, &ing, desired); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		// Retried with backoff; one bad host does not block the others.
		return ctrl.Result{}, errors.Join(errs...)
	}
	log.V(1).Info("ingress synced", "headerscans", len(desired))
	return ctrl.Result{}, nil
}

// errNotOurs: an object with the name we want belongs to someone else.
var errNotOurs = errors.New("name already taken")

// target is one URL to scan, derived from an Ingress host.
type target struct {
	host string
	url  string
}

// targets returns one target per distinct host of the Ingress. Hosts listed
// under spec.tls are scanned over https, others over http. Wildcard hosts
// ("*.example.com") name no single site, so they are skipped.
func targets(ing *networkingv1.Ingress) []target {
	tlsHosts := map[string]bool{}
	for _, tls := range ing.Spec.TLS {
		for _, h := range tls.Hosts {
			tlsHosts[h] = true
		}
	}

	seen := map[string]bool{}
	var out []target
	for _, rule := range ing.Spec.Rules {
		h := rule.Host
		if h == "" || strings.HasPrefix(h, "*") || seen[h] {
			continue
		}
		seen[h] = true
		scheme := "http"
		if tlsHosts[h] {
			scheme = "https"
		}
		out = append(out, target{host: h, url: scheme + "://" + h + "/"})
	}
	slices.SortFunc(out, func(a, b target) int { return strings.Compare(a.host, b.host) })
	return out
}

// headerScanName is deterministic (same Ingress + host = same name) and
// always a valid object name: the Ingress name, cut short, plus a hash of
// the host, e.g. "shop-3f2a9c1b0d".
func headerScanName(ingressName, host string) string {
	sum := sha256.Sum256([]byte(host))
	prefix := ingressName
	if len(prefix) > 40 {
		prefix = strings.TrimRight(prefix[:40], "-.")
	}
	return prefix + "-" + hex.EncodeToString(sum[:5])
}

// ensureHeaderScan creates or updates the HeaderScan for one host.
func (r *IngressReconciler) ensureHeaderScan(ctx context.Context, ing *networkingv1.Ingress, name string, t target) error {
	hs := &secscanv1alpha1.HeaderScan{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ing.Namespace},
	}

	// CreateOrUpdate: get the object (or start from the empty one above),
	// let the function set the fields we own, then create or update only
	// if something changed.
	op, err := controllerutil.CreateOrUpdate(ctx, r.Client, hs, func() error {
		// A HeaderScan with this name that someone else made is not ours
		// to overwrite. SetControllerReference alone is NOT enough: it only
		// refuses when another *controller* owns the object, and would
		// happily adopt a hand-made HeaderScan that has no owner at all
		// (found by TestIngressDoesNotTakeOverForeignHeaderScan).
		if hs.ResourceVersion != "" && !metav1.IsControlledBy(hs, ing) {
			return fmt.Errorf("%w: HeaderScan %s exists and is not managed by this Ingress", errNotOurs, hs.Name)
		}
		if err := controllerutil.SetControllerReference(ing, hs, r.Scheme); err != nil {
			return err
		}
		if hs.Labels == nil {
			hs.Labels = map[string]string{}
		}
		hs.Labels[LabelIngress] = string(ing.UID)
		hs.Labels["app.kubernetes.io/managed-by"] = "secscan-operator"
		if hs.Annotations == nil {
			hs.Annotations = map[string]string{}
		}
		hs.Annotations[AnnotationHost] = t.host

		// Defaults are written out explicitly (same values as the CRD
		// defaults). Leaving them empty would let the API server fill them
		// in, and CreateOrUpdate would then see a "change" on every run
		// and send a pointless Update.
		hs.Spec.URL = t.url
		hs.Spec.Interval = metav1.Duration{Duration: DefaultInterval}
		if v := ing.Annotations[AnnotationInterval]; v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("annotation %s=%q: %w", AnnotationInterval, v, err)
			}
			hs.Spec.Interval = metav1.Duration{Duration: d}
		}
		hs.Spec.MinGrade = DefaultMinGrade
		if v := strings.TrimSpace(ing.Annotations[AnnotationMinGrade]); v != "" {
			// Upper-cased here; the CRD enum (A-F) validates it.
			hs.Spec.MinGrade = secscanv1alpha1.Grade(strings.ToUpper(v))
		}
		return nil
	})
	if err != nil {
		// Typical causes: name taken by a foreign HeaderScan, or an
		// annotation value the CRD rejects (interval "1m", min-grade "E").
		// Tell the user on the Ingress, where they made the mistake.
		r.event(ing, corev1.EventTypeWarning, "HeaderScanFailed",
			"Could not create or update HeaderScan %s for host %s: %s", name, t.host, truncate(err.Error(), 400))
		return fmt.Errorf("headerscan %s/%s: %w", ing.Namespace, name, err)
	}
	if op == controllerutil.OperationResultCreated {
		r.event(ing, corev1.EventTypeNormal, "HeaderScanCreated", "Created HeaderScan %s for %s", name, t.url)
	}
	return nil
}

// deleteLeftovers removes HeaderScans this Ingress owns but no longer
// needs: a host was removed, or the annotation was removed or set to false.
func (r *IngressReconciler) deleteLeftovers(ctx context.Context, ing *networkingv1.Ingress, desired map[string]bool) error {
	var list secscanv1alpha1.HeaderScanList
	if err := r.List(ctx, &list,
		client.InNamespace(ing.Namespace),
		client.MatchingLabels{LabelIngress: string(ing.UID)},
	); err != nil {
		return fmt.Errorf("listing headerscans: %w", err)
	}

	var errs []error
	for i := range list.Items {
		hs := &list.Items[i]
		// Double check through the ownerReference, not only the label:
		// labels can be set by anyone who can edit the HeaderScan.
		if desired[hs.Name] || !metav1.IsControlledBy(hs, ing) {
			continue
		}
		if err := r.Delete(ctx, hs); err != nil && !apierrors.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("deleting headerscan %s: %w", hs.Name, err))
			continue
		}
		r.event(ing, corev1.EventTypeNormal, "HeaderScanDeleted", "Deleted HeaderScan %s (host %s)", hs.Name, hs.Annotations[AnnotationHost])
	}
	return errors.Join(errs...)
}

func (r *IngressReconciler) event(ing *networkingv1.Ingress, eventType, reason, note string, args ...any) {
	if r.Recorder == nil {
		return
	}
	r.Recorder.Eventf(ing, nil, eventType, reason, "Discover", note, args...)
}

// SetupWithManager registers the controller with the manager.
func (r *IngressReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		// Annotation edits do not bump an Ingress's generation, so react to
		// either a spec change (hosts, TLS) or an annotation change.
		For(&networkingv1.Ingress{}, builder.WithPredicates(predicate.Or(
			predicate.GenerationChangedPredicate{},
			predicate.AnnotationChangedPredicate{},
		))).
		// Owns: if someone deletes or edits a HeaderScan we created, the
		// owning Ingress is reconciled and the HeaderScan restored. Status
		// updates (every scan) do not bump generation and are ignored.
		Owns(&secscanv1alpha1.HeaderScan{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("ingress-discovery").
		Complete(r)
}

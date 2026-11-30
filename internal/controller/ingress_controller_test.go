package controller

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
)

// newIngress builds an Ingress with one rule per host, all pointing at a
// dummy backend Service (the API server requires a backend per path).
func newIngress(t *testing.T, annotations map[string]string, tlsHosts []string, hosts ...string) *networkingv1.Ingress {
	t.Helper()
	pathType := networkingv1.PathTypePrefix
	backend := networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{
		Name: "web", Port: networkingv1.ServiceBackendPort{Number: 80},
	}}

	name := strings.ToLower(strings.NewReplacer("/", "-", "_", "-").Replace(t.Name()))
	if len(name) > 40 {
		name = name[len(name)-40:]
	}
	ing := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName: strings.Trim(name, "-") + "-",
			Namespace:    "default",
			Annotations:  annotations,
		},
	}
	for _, h := range hosts {
		ing.Spec.Rules = append(ing.Spec.Rules, networkingv1.IngressRule{
			Host: h,
			IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{Path: "/", PathType: &pathType, Backend: backend}},
			}},
		})
	}
	if len(tlsHosts) > 0 {
		ing.Spec.TLS = []networkingv1.IngressTLS{{Hosts: tlsHosts, SecretName: "tls"}}
	}
	if err := env.Client.Create(context.Background(), ing); err != nil {
		t.Fatalf("create Ingress: %v", err)
	}
	t.Cleanup(func() { _ = env.Client.Delete(context.Background(), ing) })
	return ing
}

func newIngressReconciler() (*IngressReconciler, *events.FakeRecorder) {
	rec := events.NewFakeRecorder(100)
	return &IngressReconciler{Client: env.Client, Scheme: env.Scheme, Recorder: rec}, rec
}

func reconcileIngress(t *testing.T, r *IngressReconciler, ing *networkingv1.Ingress) error {
	t.Helper()
	_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ing)})
	return err
}

// ownedScans lists the HeaderScans labelled for this Ingress, by URL.
func ownedScans(t *testing.T, ing *networkingv1.Ingress) map[string]secscanv1alpha1.HeaderScan {
	t.Helper()
	var list secscanv1alpha1.HeaderScanList
	if err := env.Client.List(context.Background(), &list, client.InNamespace(ing.Namespace),
		client.MatchingLabels{LabelIngress: string(ing.UID)}); err != nil {
		t.Fatal(err)
	}
	out := map[string]secscanv1alpha1.HeaderScan{}
	for _, hs := range list.Items {
		out[hs.Spec.URL] = hs
	}
	return out
}

func drain(rec *events.FakeRecorder) []string {
	var out []string
	for {
		select {
		case e := <-rec.Events:
			out = append(out, e)
		default:
			return out
		}
	}
}

func TestIngressCreatesOneHeaderScanPerHost(t *testing.T) {
	r, rec := newIngressReconciler()
	ing := newIngress(t,
		map[string]string{AnnotationScan: "true", AnnotationInterval: "6h", AnnotationMinGrade: "a"},
		[]string{"shop.example.com"},
		"shop.example.com", "blog.example.com",
		"shop.example.com", // duplicate host: one HeaderScan
		"*.example.com",    // wildcard: no single site, skipped
		"",                 // no host (default backend): skipped
	)

	if err := reconcileIngress(t, r, ing); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	scans := ownedScans(t, ing)
	if len(scans) != 2 {
		t.Fatalf("got %d HeaderScans (%v), want 2", len(scans), keys(scans))
	}
	shop, ok := scans["https://shop.example.com/"] // listed under spec.tls
	if !ok {
		t.Fatalf("no https HeaderScan for the TLS host, got %v", keys(scans))
	}
	if _, ok := scans["http://blog.example.com/"]; !ok {
		t.Errorf("no http HeaderScan for the non-TLS host, got %v", keys(scans))
	}

	if !metav1.IsControlledBy(&shop, ing) {
		t.Errorf("HeaderScan is not controlled by the Ingress: %+v", shop.OwnerReferences)
	}
	if shop.Spec.Interval.Duration != 6*time.Hour || shop.Spec.MinGrade != "A" {
		t.Errorf("interval/minGrade = %v/%q, want 6h/A from the annotations", shop.Spec.Interval.Duration, shop.Spec.MinGrade)
	}
	if shop.Annotations[AnnotationHost] != "shop.example.com" {
		t.Errorf("host annotation = %q", shop.Annotations[AnnotationHost])
	}
	if ev := drain(rec); len(ev) != 2 || !strings.HasPrefix(ev[0], "Normal HeaderScanCreated") {
		t.Errorf("events = %v, want two Normal HeaderScanCreated", ev)
	}
}

func TestIngressWithoutAnnotationIsIgnored(t *testing.T) {
	r, _ := newIngressReconciler()
	for _, ann := range []map[string]string{nil, {AnnotationScan: "false"}, {AnnotationScan: "yes"}} {
		ing := newIngress(t, ann, nil, "app.example.com")
		if err := reconcileIngress(t, r, ing); err != nil {
			t.Fatal(err)
		}
		if n := len(ownedScans(t, ing)); n != 0 {
			t.Errorf("annotations %v: %d HeaderScans, want 0 (opt-in only with \"true\")", ann, n)
		}
	}
}

func TestIngressReconcileIsIdempotent(t *testing.T) {
	r, _ := newIngressReconciler()
	ing := newIngress(t, map[string]string{AnnotationScan: "true"}, nil, "app.example.com")
	if err := reconcileIngress(t, r, ing); err != nil {
		t.Fatal(err)
	}
	before := ownedScans(t, ing)["http://app.example.com/"].ResourceVersion

	if err := reconcileIngress(t, r, ing); err != nil {
		t.Fatal(err)
	}
	after := ownedScans(t, ing)["http://app.example.com/"].ResourceVersion
	if before != after {
		t.Errorf("resourceVersion %s -> %s: a reconcile with no changes must not write", before, after)
	}
}

func TestIngressCleanup(t *testing.T) {
	ctx := context.Background()
	r, _ := newIngressReconciler()
	ing := newIngress(t, map[string]string{AnnotationScan: "true"}, nil, "a.example.com", "b.example.com")
	if err := reconcileIngress(t, r, ing); err != nil {
		t.Fatal(err)
	}

	// Remove host b: its HeaderScan goes, a stays.
	ing.Spec.Rules = ing.Spec.Rules[:1]
	if err := env.Client.Update(ctx, ing); err != nil {
		t.Fatal(err)
	}
	if err := reconcileIngress(t, r, ing); err != nil {
		t.Fatal(err)
	}
	if got := keys(ownedScans(t, ing)); len(got) != 1 || got[0] != "http://a.example.com/" {
		t.Fatalf("after removing host b: %v, want only a", got)
	}

	// Opt out: every HeaderScan of this Ingress goes.
	ing.Annotations[AnnotationScan] = "false"
	if err := env.Client.Update(ctx, ing); err != nil {
		t.Fatal(err)
	}
	if err := reconcileIngress(t, r, ing); err != nil {
		t.Fatal(err)
	}
	if n := len(ownedScans(t, ing)); n != 0 {
		t.Fatalf("after opt-out: %d HeaderScans, want 0", n)
	}
}

// A HeaderScan the user created by hand must never be overwritten or
// deleted, even if its name or labels collide with ours.
func TestIngressDoesNotTakeOverForeignHeaderScan(t *testing.T) {
	ctx := context.Background()
	r, rec := newIngressReconciler()
	ing := newIngress(t, nil, nil, "app.example.com") // not annotated yet

	foreign := &secscanv1alpha1.HeaderScan{
		ObjectMeta: metav1.ObjectMeta{
			Name:      headerScanName(ing.Name, "app.example.com"),
			Namespace: ing.Namespace,
			// Even a forged label must not make it look like ours.
			Labels: map[string]string{LabelIngress: string(ing.UID)},
		},
		Spec: secscanv1alpha1.HeaderScanSpec{URL: "https://hand-made.example.com"},
	}
	if err := env.Client.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Client.Delete(ctx, foreign) })

	// Opt-out run: the forged label must not get it deleted.
	if err := reconcileIngress(t, r, ing); err != nil {
		t.Fatal(err)
	}
	// Opt-in run: the name is taken by someone else's object.
	ing.Annotations = map[string]string{AnnotationScan: "true"}
	if err := env.Client.Update(ctx, ing); err != nil {
		t.Fatal(err)
	}
	if err := reconcileIngress(t, r, ing); err == nil {
		t.Error("Reconcile succeeded, want an error for the name collision")
	}

	var got secscanv1alpha1.HeaderScan
	if err := env.Client.Get(ctx, client.ObjectKeyFromObject(foreign), &got); err != nil {
		t.Fatalf("foreign HeaderScan is gone: %v", err)
	}
	if got.Spec.URL != "https://hand-made.example.com" || len(got.OwnerReferences) != 0 {
		t.Errorf("foreign HeaderScan was modified: url=%q owners=%v", got.Spec.URL, got.OwnerReferences)
	}
	if ev := strings.Join(drain(rec), "\n"); !strings.Contains(ev, "Warning HeaderScanFailed") {
		t.Errorf("want a Warning HeaderScanFailed event on the Ingress, got:\n%s", ev)
	}
}

func TestIngressBadAnnotationIsReported(t *testing.T) {
	r, rec := newIngressReconciler()
	for _, ann := range []map[string]string{
		{AnnotationScan: "true", AnnotationInterval: "1m"},     // CRD: at least 5m
		{AnnotationScan: "true", AnnotationInterval: "hourly"}, // not a duration
		{AnnotationScan: "true", AnnotationMinGrade: "E"},      // CRD enum
	} {
		ing := newIngress(t, ann, nil, "app.example.com")
		if err := reconcileIngress(t, r, ing); err == nil {
			t.Errorf("annotations %v: Reconcile succeeded, want an error", ann)
		}
		if n := len(ownedScans(t, ing)); n != 0 {
			t.Errorf("annotations %v: %d HeaderScans created, want 0", ann, n)
		}
	}
	if ev := strings.Join(drain(rec), "\n"); strings.Count(ev, "Warning HeaderScanFailed") != 3 {
		t.Errorf("want 3 Warning HeaderScanFailed events, got:\n%s", ev)
	}
}

func TestHeaderScanName(t *testing.T) {
	dns1123 := regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	long := strings.Repeat("very-long-ingress-name-", 10)
	for _, ingName := range []string{"shop", long} {
		a := headerScanName(ingName, "a.example.com")
		if a != headerScanName(ingName, "a.example.com") {
			t.Error("name is not deterministic")
		}
		if a == headerScanName(ingName, "b.example.com") {
			t.Error("different hosts must give different names")
		}
		if len(a) > 63 || !dns1123.MatchString(a) {
			t.Errorf("headerScanName(%q) = %q: not a valid DNS label", ingName, a)
		}
	}
}

func keys(m map[string]secscanv1alpha1.HeaderScan) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

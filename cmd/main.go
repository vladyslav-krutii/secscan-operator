/*
Copyright 2026 Vladyslav Krutii.

Licensed under the MIT License. See LICENSE in the repository root.
*/

// Command manager runs the secscan-operator controllers.
//
// Based on the kubebuilder v4.16 scaffold, trimmed: no webhook server (the
// operator has no webhooks, so no port 9443 is opened) and production
// (JSON) logging by default.
package main

import (
	"crypto/tls"
	"flag"
	"os"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
	"github.com/vladyslav-krutii/secscan-operator/internal/controller"
	"github.com/vladyslav-krutii/secscan-operator/internal/version"
	"github.com/vladyslav-krutii/secscan-operator/pkg/secscan"
)

var (
	// scheme maps Go types <-> Kubernetes kinds (apiVersion + kind), so the
	// client knows how to (de)serialize built-in objects and HeaderScan.
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(secscanv1alpha1.AddToScheme(scheme))
}

func main() {
	var (
		metricsAddr          string
		metricsCertPath      string
		probeAddr            string
		enableLeaderElection bool
		secureMetrics        bool
		enableHTTP2          bool
		secscanURL           string
		secscanRatePerMinute int
		secscanTimeout       time.Duration
		ingressDiscovery     bool
	)
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0",
		"Address of the metrics endpoint: :8443 for HTTPS, :8080 for HTTP, 0 to disable.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"Directory with tls.crt/tls.key for the metrics server (default: self-signed).")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "Address of the /healthz and /readyz probes.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election, so only one replica reconciles at a time.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"Serve metrics over HTTPS with authn/authz (TokenReview + SubjectAccessReview).")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"Enable HTTP/2 for the metrics server (off: CVE-2023-44487 'Rapid Reset').")
	flag.StringVar(&secscanURL, "secscan-url", "http://secscan.secscan.svc.cluster.local",
		"Base URL of the SecScan API (the Service in the secscan namespace).")
	flag.IntVar(&secscanRatePerMinute, "secscan-rate-limit", secscan.DefaultRatePerMinute,
		"Maximum SecScan requests per minute from this operator (SecScan allows 10/min per client).")
	flag.DurationVar(&secscanTimeout, "secscan-timeout", secscan.DefaultTimeout,
		"Timeout of one HTTP request to SecScan.")
	flag.BoolVar(&ingressDiscovery, "enable-ingress-discovery", true,
		"Create a HeaderScan for every host of an Ingress annotated secscan.dev/scan: \"true\".")
	opts := zap.Options{Development: false}
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))

	var tlsOpts []func(*tls.Config)
	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, func(c *tls.Config) { c.NextProtos = []string{"http/1.1"} })
	}

	metricsOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
		CertDir:       metricsCertPath,
	}
	if secureMetrics {
		// Only callers allowed to GET /metrics (RBAC) may scrape.
		metricsOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsOptions,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "secscan-operator.secscan.dev",
	})
	if err != nil {
		setupLog.Error(err, "Failed to create manager")
		os.Exit(1)
	}

	// One client for all HeaderScans: its rate limiter is shared, so the
	// whole operator stays under SecScan's per-client limit. Few, short
	// retries inside a Reconcile; longer waits become a requeue instead.
	scanner, err := secscan.New(secscanURL,
		secscan.WithRateLimit(secscanRatePerMinute),
		secscan.WithTimeout(secscanTimeout),
		secscan.WithRetries(2, secscan.Backoff{Base: time.Second, Max: 10 * time.Second}),
		secscan.WithUserAgent("secscan-operator/"+version.Version),
	)
	if err != nil {
		setupLog.Error(err, "Invalid --secscan-url")
		os.Exit(1)
	}

	if err := (&controller.HeaderScanReconciler{
		Client:   mgr.GetClient(),
		Scanner:  scanner,
		Recorder: mgr.GetEventRecorder("secscan-operator"),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "headerscan")
		os.Exit(1)
	}
	if ingressDiscovery {
		if err := (&controller.IngressReconciler{
			Client:   mgr.GetClient(),
			Scheme:   mgr.GetScheme(),
			Recorder: mgr.GetEventRecorder("secscan-operator"),
		}).SetupWithManager(mgr); err != nil {
			setupLog.Error(err, "Failed to create controller", "controller", "ingress-discovery")
			os.Exit(1)
		}
	}
	// +kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("Starting manager", "version", version.String(), "secscanURL", secscanURL)
	// SetupSignalHandler cancels the context on SIGTERM (pod shutdown).
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "Failed to run manager")
		os.Exit(1)
	}
}

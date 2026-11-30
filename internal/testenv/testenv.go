// Package testenv starts a real kube-apiserver + etcd for tests (envtest)
// with the HeaderScan CRD installed.
//
// envtest runs the actual API server binaries, so CRD schema and CEL
// validation, defaulting and the status subresource behave exactly as in a
// cluster. There is no kubelet and no controllers: pods never run, garbage
// collection does not happen.
package testenv

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	k8sruntime "k8s.io/apimachinery/pkg/runtime"

	secscanv1alpha1 "github.com/vladyslav-krutii/secscan-operator/api/v1alpha1"
)

// Env is a running test API server.
type Env struct {
	Config *rest.Config
	Client client.Client
	Scheme *k8sruntime.Scheme
	env    *envtest.Environment
}

// repoRoot returns the repository root, found from this file's location,
// so tests work no matter which package directory `go test` runs in.
func repoRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

// binaryDir finds the envtest binaries: $KUBEBUILDER_ASSETS (set by
// `make test`) or the first version downloaded into bin/k8s by
// `make setup-envtest`.
func binaryDir() (string, error) {
	if dir := os.Getenv("KUBEBUILDER_ASSETS"); dir != "" {
		// setup-envtest may print a path relative to the repo root, but
		// `go test` runs each package in its own directory.
		// envtest also reads the variable itself, so fix it there too.
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(repoRoot(), dir)
			if err := os.Setenv("KUBEBUILDER_ASSETS", dir); err != nil {
				return "", err
			}
		}
		return dir, nil
	}
	base := filepath.Join(repoRoot(), "bin", "k8s")
	entries, err := os.ReadDir(base)
	if err == nil {
		for _, e := range entries {
			if e.IsDir() {
				return filepath.Join(base, e.Name()), nil
			}
		}
	}
	// Fail loudly instead of skipping: a skipped test in CI looks green.
	return "", fmt.Errorf("envtest binaries not found: run `make setup-envtest` or `make test`")
}

// Start launches the API server and installs the CRDs from config/crd/bases.
func Start() (*Env, error) {
	dir, err := binaryDir()
	if err != nil {
		return nil, err
	}

	scheme := k8sruntime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		return nil, err
	}
	if err := secscanv1alpha1.AddToScheme(scheme); err != nil {
		return nil, err
	}

	env := &envtest.Environment{
		BinaryAssetsDirectory: dir,
		CRDDirectoryPaths:     []string{filepath.Join(repoRoot(), "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
		Scheme:                scheme,
	}
	cfg, err := env.Start()
	if err != nil {
		return nil, fmt.Errorf("starting envtest: %w", err)
	}

	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		_ = env.Stop()
		return nil, fmt.Errorf("creating client: %w", err)
	}
	return &Env{Config: cfg, Client: c, Scheme: scheme, env: env}, nil
}

// Stop shuts the API server and etcd down.
func (e *Env) Stop() error { return e.env.Stop() }

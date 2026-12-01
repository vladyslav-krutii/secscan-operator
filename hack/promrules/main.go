// Command promrules writes the rule groups of a PrometheusRule manifest as
// a plain Prometheus rule file, so promtool can check and unit-test them:
//
//	go run ./hack/promrules config/monitoring/prometheus-rules.yaml bin/alerts.rules.yaml
//
// The PrometheusRule stays the single source of truth; this only unwraps
// its spec (a PrometheusRule's spec has exactly the rule-file format).
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"sigs.k8s.io/yaml"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: promrules <prometheusrule.yaml> <output rule file>")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "promrules:", err)
		os.Exit(1)
	}
}

func run(src, dst string) error {
	data, err := os.ReadFile(src) // #nosec G304 G703 -- dev tool, the path comes from our Makefile
	if err != nil {
		return err
	}

	var rule struct {
		Kind string         `json:"kind"`
		Spec map[string]any `json:"spec"`
	}
	if err := yaml.Unmarshal(data, &rule); err != nil {
		return err
	}
	if rule.Kind != "PrometheusRule" || rule.Spec["groups"] == nil {
		return fmt.Errorf("%s is not a PrometheusRule with spec.groups", src)
	}

	out, err := yaml.Marshal(rule.Spec)
	if err != nil {
		return err
	}
	// Written here, not by shell redirection, so the output directory can be
	// created the same way on Linux and Windows.
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil { // #nosec G703 -- dev tool, the path comes from our Makefile
		return err
	}
	header := []byte("# Generated from a PrometheusRule by hack/promrules. Do not edit.\n")
	// 0644, not 0600: promtool runs in a container as user "nobody" and must
	// be able to read the file (the rules are not secret). With 0600 this
	// passed on Windows, where Docker Desktop ignores file modes, but failed
	// in CI on Linux.
	return os.WriteFile(dst, append(header, out...), 0o644) // #nosec G306 G703 -- public content, must be readable by promtool
}

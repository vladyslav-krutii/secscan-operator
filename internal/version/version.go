// Package version holds build information for the secscan binaries.
//
// The variables are plain strings so the linker can overwrite them at build
// time: go build -ldflags "-X <module>/internal/version.Version=v0.1.0".
// Without ldflags (go run, go test) the defaults below are used.
package version

import "fmt"

var (
	// Version is the release tag, e.g. "v0.1.0".
	Version = "dev"
	// Commit is the git commit the binary was built from.
	Commit = "none"
)

// String returns a one-line, human-readable version, e.g. "v0.1.0 (abc1234)".
func String() string {
	return fmt.Sprintf("%s (%s)", Version, Commit)
}

// Command secscan is the command-line client for the SecScan API.
//
// Phase 0 only prints the version; the scan command arrives in Phase 1.
package main

import (
	"fmt"

	"github.com/vladyslav-krutii/secscan-operator/internal/version"
)

func main() {
	fmt.Println("secscan", version.String())
}

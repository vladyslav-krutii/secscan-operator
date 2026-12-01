// Command help prints the documented targets of a Makefile.
//
// A target is documented when its line looks like "name: deps ## text".
// It is a tiny Go program instead of the usual grep/awk one-liner so that
// `make help` also works on Windows, where grep and awk are not installed.
package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: help <Makefile>")
		os.Exit(2)
	}
	// The path comes from our own Makefile, not from untrusted input.
	f, err := os.Open(os.Args[1]) // #nosec G304 G703 -- dev tool, the path comes from our Makefile

	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		target, rest, ok := strings.Cut(scanner.Text(), ":")
		if !ok || strings.ContainsAny(target, " \t=$") {
			continue
		}
		_, text, documented := strings.Cut(rest, "## ")
		if documented {
			fmt.Printf("  %-10s %s\n", target, text)
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

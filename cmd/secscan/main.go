// Command secscan is the command-line client for the SecScan API.
//
// All logic is in internal/cli; main only wires up the process: arguments,
// stdout/stderr, Ctrl+C and the exit code.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/vladyslav-krutii/secscan-operator/internal/cli"
)

func main() {
	// Ctrl+C cancels the context, so an in-flight scan or backoff wait
	// stops cleanly instead of the process being killed mid-request.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := cli.Execute(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

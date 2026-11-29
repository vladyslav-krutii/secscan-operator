// Package cli implements the secscan command-line tool.
//
// It lives in internal/ so main.go stays tiny and the commands can be
// tested in-process: tests call Execute with their own args and buffers
// instead of running a binary.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/vladyslav-krutii/secscan-operator/internal/version"
)

// Exit codes. CI pipelines branch on these, so they are part of the CLI's
// contract and documented in the README.
const (
	ExitOK         = 0 // scan done, grade at or above --fail-below
	ExitBelowGrade = 1 // scan done, grade below --fail-below
	ExitUsage      = 2 // bad flags or arguments
	ExitBlocked    = 3 // SecScan's policy (SSRF guard) refused the target
	ExitScanFailed = 4 // scan could not be completed (network, timeout, ...)
)

// exitError carries an exit code up to Execute.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

// DefaultAPIURL is used when neither --api nor SECSCAN_API_URL is set.
const DefaultAPIURL = "http://localhost:8000"

// options are the flags shared by all commands.
type options struct {
	apiURL  string
	timeout time.Duration
}

// NewRootCommand builds the command tree. out and errOut replace
// stdout/stderr so tests can capture what the commands print.
func NewRootCommand(out, errOut io.Writer) *cobra.Command {
	opts := &options{}

	root := &cobra.Command{
		Use:   "secscan",
		Short: "Grade a URL's HTTP security headers with the SecScan API",
		Long: `secscan asks a SecScan API server to grade the HTTP security headers
of a URL (A-F) and prints the result. With --fail-below it works as a CI gate.

Exit codes: 0 ok, 1 grade below --fail-below, 2 usage error,
3 target blocked by SecScan policy, 4 scan failed.`,
		// We print errors ourselves (Execute) and do not want the usage
		// text dumped after every runtime error.
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.SetOut(out)
	root.SetErr(errOut)

	defaultAPI := os.Getenv("SECSCAN_API_URL")
	if defaultAPI == "" {
		defaultAPI = DefaultAPIURL
	}
	root.PersistentFlags().StringVar(&opts.apiURL, "api", defaultAPI,
		"SecScan API base URL (env SECSCAN_API_URL)")
	root.PersistentFlags().DurationVar(&opts.timeout, "timeout", 2*time.Minute,
		"total time budget for the command, including retries")

	root.AddCommand(newScanCommand(opts), newVersionCommand())
	return root
}

func newVersionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), "secscan", version.String())
		},
	}
}

// Execute runs the CLI with args and returns the process exit code.
func Execute(ctx context.Context, args []string, out, errOut io.Writer) int {
	root := NewRootCommand(out, errOut)
	root.SetArgs(args)

	err := root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	fmt.Fprintln(errOut, "Error:", err)

	var ee *exitError
	if errors.As(err, &ee) {
		return ee.code
	}
	// Anything cobra itself rejected (unknown flag, wrong arg count).
	return ExitUsage
}

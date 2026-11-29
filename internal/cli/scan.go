package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/vladyslav-krutii/secscan-operator/internal/version"
	"github.com/vladyslav-krutii/secscan-operator/pkg/secscan"
)

// Output formats accepted by -o.
const (
	formatTable = "table"
	formatJSON  = "json"
	formatSARIF = "sarif"
)

func newScanCommand(opts *options) *cobra.Command {
	var (
		output    string
		failBelow string
	)

	cmd := &cobra.Command{
		Use:   "scan <url>",
		Short: "Scan one URL and print its security-header grade",
		Example: `  secscan scan https://github.com
  secscan scan https://example.com -o json
  secscan scan https://example.com -o sarif > secscan.sarif
  secscan scan https://example.com --fail-below B   # CI gate`,
		Args: cobra.ExactArgs(1),
		// PreRunE validates flags before any network call, so a typo is
		// a usage error (exit 2), not a failed scan.
		PreRunE: func(_ *cobra.Command, _ []string) error {
			switch output {
			case formatTable, formatJSON, formatSARIF:
			default:
				return fmt.Errorf("invalid output %q: want table, json or sarif", output)
			}
			if failBelow != "" {
				if _, err := secscan.ParseGrade(failBelow); err != nil {
					return fmt.Errorf("--fail-below: %w", err)
				}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return runScan(cmd, opts, args[0], output, failBelow)
		},
	}

	cmd.Flags().StringVarP(&output, "output", "o", formatTable, "output format: table, json or sarif")
	cmd.Flags().StringVar(&failBelow, "fail-below", "",
		"exit with code 1 if the grade is worse than this (A, B, C, D, F)")
	return cmd
}

func runScan(cmd *cobra.Command, opts *options, target, output, failBelow string) error {
	client, err := secscan.New(opts.apiURL,
		secscan.WithUserAgent("secscan-cli/"+version.Version))
	if err != nil {
		return err // bad --api value: usage error
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), opts.timeout)
	defer cancel()

	result, err := client.Scan(ctx, target)
	if err != nil {
		code := ExitScanFailed
		if errors.Is(err, secscan.ErrBlockedByPolicy) {
			code = ExitBlocked
		}
		return &exitError{code: code, err: err}
	}

	out := cmd.OutOrStdout()
	switch output {
	case formatJSON:
		err = writeJSON(out, result)
	case formatSARIF:
		err = writeSARIF(out, result)
	default:
		err = writeTable(out, result)
	}
	if err != nil {
		return &exitError{code: ExitScanFailed, err: fmt.Errorf("writing output: %w", err)}
	}

	// The result is printed first, then the gate decides the exit code, so
	// a failing CI job still shows what was wrong.
	if failBelow != "" {
		minimum, _ := secscan.ParseGrade(failBelow) // validated in PreRunE
		if !result.Grade.AtLeast(minimum) {
			return &exitError{
				code: ExitBelowGrade,
				err:  fmt.Errorf("grade %s is below the required %s", result.Grade, minimum),
			}
		}
	}
	return nil
}

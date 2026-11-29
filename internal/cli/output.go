package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/vladyslav-krutii/secscan-operator/internal/version"
	"github.com/vladyslav-krutii/secscan-operator/pkg/secscan"
)

// writeTable prints a human-readable summary, one row per header.
func writeTable(w io.Writer, r *secscan.ScanResult) error {
	fmt.Fprintf(w, "URL:    %s\n", r.URL)
	fmt.Fprintf(w, "Grade:  %s (%d/100)\n\n", r.Grade, r.Score)

	// tabwriter aligns columns: cells are separated by \t, padding 2.
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "HEADER\tSTATUS\tPOINTS\tNOTES")
	for _, h := range r.Headers {
		status, notes := "present", strings.Join(h.Issues, "; ")
		if !h.Present {
			status = "MISSING"
			if h.Advice != nil {
				notes = *h.Advice
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\t%s\n", h.Name, status, h.Points, notes)
	}
	return tw.Flush()
}

// writeJSON prints the SecScan result unchanged, indented.
func writeJSON(w io.Writer, r *secscan.ScanResult) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(r)
}

// --- SARIF 2.1.0 -----------------------------------------------------------
//
// SARIF is the JSON format code-scanning tools exchange (GitHub code
// scanning reads it). Only the fields we fill are modelled here.
// Spec: https://docs.oasis-open.org/sarif/sarif/v2.1.0/sarif-v2.1.0.html

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool       sarifTool      `json:"tool"`
	Results    []sarifResult  `json:"results"`
	Properties map[string]any `json:"properties,omitempty"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name           string      `json:"name"`
	Version        string      `json:"version"`
	InformationURI string      `json:"informationUri"`
	Rules          []sarifRule `json:"rules"`
}

type sarifRule struct {
	ID               string       `json:"id"`
	ShortDescription sarifMessage `json:"shortDescription"`
}

type sarifResult struct {
	RuleID    string          `json:"ruleId"`
	Level     string          `json:"level"` // "error", "warning", "note"
	Message   sarifMessage    `json:"message"`
	Locations []sarifLocation `json:"locations"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

// writeSARIF reports a missing header as an "error" and every issue of a
// present header as a "warning". The scanned URL is the location: there is
// no source file, the finding is about a live site.
func writeSARIF(w io.Writer, r *secscan.ScanResult) error {
	location := []sarifLocation{{PhysicalLocation: sarifPhysicalLocation{
		ArtifactLocation: sarifArtifactLocation{URI: r.URL},
	}}}

	rules := []sarifRule{}
	results := []sarifResult{}
	for _, h := range r.Headers {
		ruleID := "secscan/" + h.Name
		rules = append(rules, sarifRule{
			ID:               ruleID,
			ShortDescription: sarifMessage{Text: "Security header " + h.Name},
		})

		if !h.Present {
			text := "Missing security header " + h.Name
			if h.Advice != nil {
				text += ": " + *h.Advice
			}
			results = append(results, sarifResult{
				RuleID: ruleID, Level: "error",
				Message: sarifMessage{Text: text}, Locations: location,
			})
			continue
		}
		for _, issue := range h.Issues {
			results = append(results, sarifResult{
				RuleID: ruleID, Level: "warning",
				Message: sarifMessage{Text: issue}, Locations: location,
			})
		}
	}

	log := sarifLog{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs: []sarifRun{{
			Tool: sarifTool{Driver: sarifDriver{
				Name:           "secscan",
				Version:        version.Version,
				InformationURI: "https://github.com/vladyslav-krutii/secscan-operator",
				Rules:          rules,
			}},
			Results:    results,
			Properties: map[string]any{"grade": r.Grade, "score": r.Score},
		}},
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(log)
}

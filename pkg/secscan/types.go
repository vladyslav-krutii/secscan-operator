package secscan

// ScanResult is the JSON body of a successful GET /scan response.
// The field names mirror ScanResponse in SecScan's app/main.go.
type ScanResult struct {
	URL        string        `json:"url"`
	StatusCode int           `json:"status_code"`
	Score      int           `json:"score"`
	Grade      Grade         `json:"grade"`
	Headers    []HeaderCheck `json:"headers"`
}

// HeaderCheck is the verdict for one security header.
type HeaderCheck struct {
	Name    string `json:"name"`
	Present bool   `json:"present"`
	// Value and Advice are null in the JSON when they do not apply, so they
	// are pointers: nil means "absent", "" would mean "present but empty".
	Value  *string  `json:"value"`
	Advice *string  `json:"advice"`
	Points int      `json:"points"`
	Issues []string `json:"issues"`
}

// MissingHeaders returns the names of the headers the target did not send,
// in the order SecScan reported them.
func (r *ScanResult) MissingHeaders() []string {
	missing := []string{}
	for _, h := range r.Headers {
		if !h.Present {
			missing = append(missing, h.Name)
		}
	}
	return missing
}

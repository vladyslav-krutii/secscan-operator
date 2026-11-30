/*
Copyright 2026 Vladyslav Krutii.

Licensed under the MIT License. See LICENSE in the repository root.
*/

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// The "+kubebuilder:..." comments below are markers: controller-gen reads
// them and writes the OpenAPI schema and CEL rules of the CRD
// (config/crd/bases/secscan.dev_headerscans.yaml). The API server then
// rejects invalid objects before the controller ever sees them.
// Run `make manifests generate` after changing this file.

// Grade is a SecScan letter grade, A (best) to F (worst).
// +kubebuilder:validation:Enum=A;B;C;D;F
type Grade string

// HeaderScanSpec is what the user asks for: which URL to grade, how often,
// and which grade counts as good enough.
type HeaderScanSpec struct {
	// url is the page whose HTTP security headers are graded. It is sent
	// as-is to the SecScan API; SecScan decides whether the target is
	// allowed (its SSRF guard refuses private and internal addresses; the
	// operator then reports the BlockedByPolicy condition).
	// +required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:XValidation:rule="isURL(self)",message="url must be an absolute URL such as https://example.com"
	// +kubebuilder:validation:XValidation:rule="!isURL(self) || url(self).getScheme() in ['http', 'https']",message="url scheme must be http or https"
	// +kubebuilder:validation:XValidation:rule="!isURL(self) || url(self).getHostname() != ''",message="url must include a host"
	// +kubebuilder:validation:XValidation:rule="!self.matches('^[a-zA-Z]+://[^/?#]*@')",message="url must not contain credentials (user:password@host)"
	URL string `json:"url"`

	// interval is the time between two scans, as a Go duration ("30m",
	// "1h", "24h"). At least 5m, so many HeaderScans together stay far
	// below SecScan's rate limit; at most 168h (one week).
	// +optional
	// +kubebuilder:default="1h"
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ns|us|ms|s|m|h))+$`
	// +kubebuilder:validation:XValidation:rule="duration(self) >= duration('5m')",message="interval must be at least 5m"
	// +kubebuilder:validation:XValidation:rule="duration(self) <= duration('168h')",message="interval must be at most 168h"
	//
	// omitzero, not omitempty: Duration is a struct, and omitempty never
	// skips structs, so a Go client would send "0s" and the default above
	// would never apply (found by TestDefaultsAreApplied).
	Interval metav1.Duration `json:"interval,omitzero"`

	// minGrade is the worst acceptable grade. A scan below it sets the
	// Degraded condition and fires an alert (Phase 5).
	// +optional
	// +kubebuilder:default=B
	MinGrade Grade `json:"minGrade,omitempty"`
}

// HeaderScanStatus is what the operator observed. Only the operator writes
// it (through the /status subresource); users never edit it.
type HeaderScanStatus struct {
	// grade of the last successful scan.
	// +optional
	Grade Grade `json:"grade,omitempty"`

	// score of the last successful scan, 0-100. A pointer, because 0 is a
	// real score and must not be confused with "not scanned yet".
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	Score *int32 `json:"score,omitempty"`

	// missingHeaders lists the graded security headers the target did
	// not send.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=32
	MissingHeaders []string `json:"missingHeaders,omitempty"`

	// lastScanTime is when the last scan attempt finished (successful or not).
	// +optional
	LastScanTime *metav1.Time `json:"lastScanTime,omitempty"`

	// nextScanTime is when the operator plans the next scan.
	// +optional
	NextScanTime *metav1.Time `json:"nextScanTime,omitempty"`

	// observedGeneration is the metadata.generation the status was
	// computed for. If it is lower than metadata.generation, the spec
	// changed and the status is stale.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// conditions: Ready, Degraded and BlockedByPolicy (see the Condition*
	// constants for their meaning).
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// Condition types.
const (
	// ConditionReady is True when the last scan succeeded and its grade is
	// at least spec.minGrade.
	ConditionReady = "Ready"
	// ConditionDegraded is True when the grade is below spec.minGrade or
	// the scan failed for a reason that may go away (SecScan unreachable,
	// rate limited, target timeout).
	ConditionDegraded = "Degraded"
	// ConditionBlockedByPolicy is True when SecScan's SSRF guard refused
	// the target. It will not be retried until the spec changes: the
	// operator never works around SecScan's policy.
	ConditionBlockedByPolicy = "BlockedByPolicy"
)

// Condition reasons (CamelCase, as Kubernetes API conventions require).
const (
	ReasonScanSucceeded      = "ScanSucceeded"
	ReasonGradeBelowMinimum  = "GradeBelowMinimum"
	ReasonTargetBlocked      = "TargetBlocked"
	ReasonInvalidTarget      = "InvalidTarget"
	ReasonRateLimited        = "RateLimited"
	ReasonSecScanUnavailable = "SecScanUnavailable"
	ReasonScanFailed         = "ScanFailed"
)

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=hs,categories=secscan
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.spec.url`
// +kubebuilder:printcolumn:name="Grade",type=string,JSONPath=`.status.grade`
// +kubebuilder:printcolumn:name="Score",type=integer,JSONPath=`.status.score`
// +kubebuilder:printcolumn:name="Min",type=string,JSONPath=`.spec.minGrade`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Last Scan",type=date,JSONPath=`.status.lastScanTime`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// HeaderScan grades the HTTP security headers of one URL, periodically,
// through the SecScan API.
type HeaderScan struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of HeaderScan
	// +required
	Spec HeaderScanSpec `json:"spec"`

	// status defines the observed state of HeaderScan
	// +optional
	Status HeaderScanStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// HeaderScanList contains a list of HeaderScan
type HeaderScanList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []HeaderScan `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &HeaderScan{}, &HeaderScanList{})
		return nil
	})
}

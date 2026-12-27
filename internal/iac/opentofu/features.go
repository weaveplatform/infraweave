package opentofu

import "github.com/weaveplatform/infraweave/internal/iac/version"

// Feature is a feature of OpenTofu that its release decides, a value of
// OpenTofuFeature.
type Feature string

// The features and what each release adds.
const (
	// ConcisePlan is -concise on plan.
	ConcisePlan Feature = "CONCISE_PLAN"
	// Concise is -concise on apply and destroy.
	Concise Feature = "CONCISE"
	// StateEncryption is the encryption of state and plan files.
	StateEncryption Feature = "STATE_ENCRYPTION"
	// OtelTracing is OpenTelemetry traces of a command.
	OtelTracing Feature = "OTEL_TRACING"
	// CPUProfiling is the profile written to TOFU_CPU_PROFILE.
	CPUProfiling Feature = "CPU_PROFILING"
	// EphemeralResources are values that reach no state or plan.
	EphemeralResources Feature = "EPHEMERAL_RESOURCES"
	// JSONInto is -json-into, the structured log beside the readable one.
	JSONInto Feature = "JSON_INTO"
)

// features are each feature with the first release that has it, in the
// order they are answered.
//
// ref: report 20 section 4.3
// ref: Spacelift as observed, 2026-12-24
var features = []FeatureCheck{
	{Feature: Concise, Required: ConciseApplyRelease},
	{Feature: ConcisePlan, Required: ConciseRelease},
	{Feature: CPUProfiling, Required: CPUProfilingRelease},
	{Feature: EphemeralResources, Required: version.Version{Segments: []int64{1, 11, 0}}},
	{Feature: JSONInto, Required: version.Version{Segments: []int64{1, 12, 0}}},
	{Feature: OtelTracing, Required: version.Version{Segments: []int64{1, 10, 0}}},
	{Feature: StateEncryption, Required: version.Version{Segments: []int64{1, 7, 0}}},
}

// FeatureCheck is a feature, the first release that has it, and whether a
// version constraint's releases do.
type FeatureCheck struct {
	Feature   Feature
	Required  version.Version
	Supported bool
}

// CheckFeatures checks every feature against the lowest release cs admit,
// as ValidateSettings judges concise, since a run may take that one. No
// constraints mean the newest release, which has every feature.
func CheckFeatures(cs version.Constraints) []FeatureCheck {
	lowest, bounded := cs.Lowest()
	out := make([]FeatureCheck, len(features))
	for i, f := range features {
		f.Supported = len(cs) == 0 || (bounded && lowest.Compare(f.Required) >= 0)
		out[i] = f
	}
	return out
}

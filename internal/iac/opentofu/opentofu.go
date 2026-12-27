package opentofu

import (
	"encoding/json"

	"github.com/weaveplatform/infraweave/internal/iac/internal/settings"
	"github.com/weaveplatform/infraweave/internal/iac/version"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Kind is the member of a stack input's vendorConfig that holds OpenTofu's
// settings.
const Kind = "opentofu"

// WorkflowTools are the values of OpenTofuWorkflowTool.
var WorkflowTools = []string{"OPENTOFU", "CUSTOM"}

// ConciseRelease is the first OpenTofu release whose plan takes
// -concise; apply and destroy take it from ConciseApplyRelease.
// CPUProfilingRelease is the first that writes a CPU profile to
// TOFU_CPU_PROFILE; an earlier one ignores it.
//
// ref: report 20 section 4.3
var (
	ConciseRelease      = version.Version{Segments: []int64{1, 7, 0}}
	ConciseApplyRelease = version.Version{Segments: []int64{1, 10, 0}}
	CPUProfilingRelease = version.Version{Segments: []int64{1, 11, 0}}
)

// ValidateSettings checks a stack's OpenTofu settings: the version
// constraint's syntax, the workflow tool, the workspace name and the types
// of the boolean switches. With concise on, a constraint whose lowest
// release is below ConciseRelease is refused, since a run on that release
// would fail on the flag. Whether enableCPUProfiling suits the release the
// constraint resolves to is decided with that release, not here. It
// refuses no field it does not know, which is the input schema's to
// refuse.
func ValidateSettings(s json.RawMessage) []kernel.FieldError {
	c := settings.New(s)
	c.Version("version")
	c.Enum("workflowTool", WorkflowTools...)
	c.Workspace("workspace")
	c.Bool("externalStateAccessEnabled")
	c.Bool("useSmartSanitization")
	c.Bool("concise")
	c.Bool("enableCPUProfiling")
	c.Bool("lockfileReadonly")
	errs := c.Errors()
	if len(errs) > 0 {
		return errs
	}
	var v struct {
		Version *string `json:"version"`
		Concise *bool   `json:"concise"`
	}
	if json.Unmarshal(s, &v) != nil || v.Concise == nil || !*v.Concise || v.Version == nil {
		return nil
	}
	cs, err := version.ParseConstraints(*v.Version)
	if err != nil {
		return nil
	}
	if lowest, ok := cs.Lowest(); ok && lowest.Compare(ConciseRelease) < 0 {
		return []kernel.FieldError{{
			Pointer: "/concise", Reason: kernel.ReasonRule,
			Message: "The concise field needs OpenTofu " + ConciseRelease.String() +
				" or later, and the version field admits " + lowest.String() + ".",
		}}
	}
	return nil
}

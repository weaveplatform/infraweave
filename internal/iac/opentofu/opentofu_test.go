package opentofu_test

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/iac"
	"github.com/weaveplatform/infraweave/internal/iac/iactest"
)

func TestUnitContract(t *testing.T) {
	v, ok := iac.Lookup(iac.OpenTofu)
	if !ok {
		t.Fatal("opentofu is not registered")
	}
	plans, err := iactest.Recorded(t, "internal/iac/plan/testdata/tofu")
	if err != nil {
		t.Fatal(err)
	}
	drifted, err := iactest.Drifted(t, "test/fixtures/vendor-documents/opentofu",
		"registry.opentofu.org")
	if err != nil {
		t.Fatal(err)
	}
	plans = append(plans, drifted...)
	iactest.Run(t, v, []iactest.Case{
		{Name: "every setting", Settings: `{"version": "1.8.3", "workflowTool": "OPENTOFU",
			"workspace": "default", "externalStateAccessEnabled": false, "useSmartSanitization": true,
			"concise": true, "enableCPUProfiling": false,
			"lockfileReadonly": true}`},
		{Name: "a range", Settings: `{"version": "~> 1.8, != 1.8.1"}`},
		{Name: "a read-only lock file on an old release", Settings: `{"version": "1.6.0", "lockfileReadonly": true}`},
		{Name: "a custom tool", Settings: `{"workflowTool": "CUSTOM"}`},
		{
			Name:     "a version that does not parse",
			Settings: `{"version": "latest"}`,
			Refused:  []string{"/version"},
		},
		{
			Name: "Terraform's tool name", Settings: `{"workflowTool": "TERRAFORM_FOSS"}`,
			Refused: []string{"/workflowTool"},
		},
		{
			Name:     "a tool that is a number",
			Settings: `{"workflowTool": 3}`,
			Refused:  []string{"/workflowTool"},
		},
		{
			Name:     "a workspace with a percent",
			Settings: `{"workspace": "a%b"}`,
			Refused:  []string{"/workspace"},
		},
		{Name: "concise on a range from 1.7", Settings: `{"version": ">= 1.7, < 2.0", "concise": true}`},
		{Name: "concise with no version", Settings: `{"concise": true}`},
		{Name: "concise off on an old release", Settings: `{"version": "1.6.3", "concise": false}`},
		{
			Name:     "concise on a range that admits 1.6",
			Settings: `{"version": "~> 1.6", "concise": true}`,
			Refused:  []string{"/concise"},
		},
		{
			Name:     "concise on an open range",
			Settings: `{"version": "< 1.9", "concise": true}`,
			Refused:  []string{"/concise"},
		},
		{
			Name:     "switches that are strings",
			Settings: `{"concise": "on", "enableCPUProfiling": "off", "lockfileReadonly": "yes"}`,
			Refused:  []string{"/concise", "/enableCPUProfiling", "/lockfileReadonly"},
		},
	}, plans...)
}

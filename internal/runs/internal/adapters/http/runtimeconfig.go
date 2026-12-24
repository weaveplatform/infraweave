package http

import (
	"encoding/json"

	api "github.com/weaveplatform/infraweave/internal/platform/gen/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/runtimeconfig"
)

// customOf projects the validated typed trigger input without its sealed values.
func customOf(raw json.RawMessage) *api.RuntimeConfig {
	if len(raw) == 0 {
		return nil
	}
	input, err := runtimeconfig.Read(raw)
	if err != nil {
		return nil
	}
	return resolvedOf(&runtimeconfig.Record{Configuration: input.Public()})
}

// resolvedOf projects only the public configuration. Execution metadata is
// an internal storage detail and never enters a run read or its YAML.
func resolvedOf(record *runtimeconfig.Record) *api.RuntimeConfig {
	if record == nil {
		return nil
	}
	c := record.Configuration
	out := &api.RuntimeConfig{
		AfterApply: c.AfterApply, AfterDestroy: c.AfterDestroy, AfterInit: c.AfterInit,
		AfterPerform: c.AfterPerform, AfterPlan: c.AfterPlan, AfterRun: c.AfterRun,
		BeforeApply: c.BeforeApply, BeforeDestroy: c.BeforeDestroy, BeforeInit: c.BeforeInit,
		BeforePerform: c.BeforePerform, BeforePlan: c.BeforePlan,
		ProjectRoot: c.ProjectRoot, RunnerImage: c.RunnerImage,
		TerraformVersion:       c.TerraformVersion,
		TerraformWorkflowTool:  api.TerraformWorkflowTool(c.TerraformWorkflowTool),
		GitSparseCheckoutPaths: c.GitSparseCheckoutPaths, Environment: []api.EnvVar{}, Yaml: c.YAML,
	}
	for _, v := range c.Environment {
		out.Environment = append(out.Environment, api.EnvVar{Key: v.Key, Value: ""})
	}
	if t := c.Terraform; t != nil {
		out.Terraform = &api.TerraformRuntimeConfig{
			Version: t.Version, WorkflowTool: api.TerraformWorkflowTool(t.WorkflowTool),
		}
	}
	if t := c.OpenTofu; t != nil {
		out.Opentofu = &api.OpenTofuRuntimeConfig{
			Version: t.Version, WorkflowTool: api.OpenTofuWorkflowTool(t.WorkflowTool),
			Concise: t.Concise, EnableCPUProfiling: t.EnableCPUProfiling,
			ExternalStateAccessEnabled: t.ExternalStateAccessEnabled, UseSmartSanitization: t.UseSmartSanitization,
			LockfileReadonly: t.LockfileReadonly,
		}
	}
	if t := c.Terragrunt; t != nil {
		out.Terragrunt = &api.TerragruntRuntimeConfig{
			TerragruntVersion: t.TerragruntVersion, TerraformVersion: t.TerraformVersion,
			Tool: api.TerragruntTool(t.Tool), UseRunAll: t.UseRunAll,
			UseSmartSanitization: t.UseSmartSanitization, UseStateManagement: t.UseStateManagement,
			PrefixResourceNamesWithModuleName: t.PrefixResourceNamesWithModuleName,
		}
	}
	return out
}

// RuntimeConfigs is runsapi.RuntimeConfigs: Check parses a custom runtime
// configuration as a trigger's, and Public projects the stored form as a
// run's customRuntimeConfig.
type RuntimeConfigs struct{}

var _ runsapi.RuntimeConfigs = RuntimeConfigs{}

// Check parses raw for a stack of vendor; a refused setting is the
// parser's *kernel.Invalid.
func (RuntimeConfigs) Check(raw json.RawMessage, vendor string) (runsapi.CheckedRuntimeConfig, error) {
	in, err := runtimeconfig.Parse(raw, vendor)
	if err != nil {
		return runsapi.CheckedRuntimeConfig{}, err //nolint:wrapcheck // the parser names each refused setting
	}
	out := runsapi.CheckedRuntimeConfig{Stored: in.Stored()}
	for _, v := range in.Environment {
		out.Environment = append(out.Environment, runsapi.Variable{Name: v.Key, Value: v.Value})
	}
	return out, nil
}

// Public is stored as the API's RuntimeConfig, as JSON; a stored form
// Check did not write is an error.
func (RuntimeConfigs) Public(stored json.RawMessage) (json.RawMessage, error) {
	input, err := runtimeconfig.Read(stored)
	if err != nil {
		return nil, err //nolint:wrapcheck // the reader names the configuration
	}
	out, err := json.Marshal(resolvedOf(&runtimeconfig.Record{Configuration: input.Public()}))
	return out, err //nolint:wrapcheck // the API's types always encode
}

package api

import "encoding/json"

// Variable is one environment variable of a custom runtime configuration:
// its name and its value, which no read answers.
type Variable struct {
	Name  string
	Value string
}

// CheckedRuntimeConfig is a custom runtime configuration RuntimeConfigs
// accepted: Stored, the typed configuration with every variable's value
// left out, which a caller may keep as it is, and Environment, the
// variables with their values, which a caller keeps sealed.
type CheckedRuntimeConfig struct {
	Stored      json.RawMessage
	Environment []Variable
}

// RuntimeConfigs checks and shows a custom runtime configuration as a
// run trigger does, for a domain that keeps one to hand to the runs it
// creates later. Check parses raw, a RuntimeConfigInput as JSON, for a
// stack of vendor; a refused setting is a *kernel.Invalid pointing under
// /runtimeConfig, naming the key and never its value. Public is the stored
// configuration as the API's RuntimeConfig, as JSON, every variable's
// value left out.
//
// ref: decision 0008 § "The run specification and its secrets"
type RuntimeConfigs interface {
	Check(raw json.RawMessage, vendor string) (CheckedRuntimeConfig, error)
	Public(stored json.RawMessage) (json.RawMessage, error)
}

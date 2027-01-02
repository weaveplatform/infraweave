package layout

import (
	"maps"
	"slices"
)

// Imports is what the declared graph allows a domain beyond its own tree,
// kernel and platform.
type Imports struct {
	// APIs are the domains whose api package it may import.
	APIs []string
	// IaC tells whether it may import the iac tree.
	IaC bool
}

// graph is the declared graph, written only here. internal/app constructs the
// domains in an order the graph allows, so an entry that closes a cycle fails
// internal/app's TestAccSchemaDependencies.
//
// ref: decision 0004
var graph = map[string]Imports{
	"features":      {},
	"access":        {APIs: []string{"features"}, IaC: true},
	"workers":       {APIs: []string{"features", "access"}},
	"vendors":       {APIs: []string{"features", "access"}, IaC: true},
	"stacks":        {APIs: []string{"features", "access", "vendors", "workers"}, IaC: true},
	"configuration": {APIs: []string{"features", "access", "stacks"}, IaC: true},
	"policies":      {APIs: []string{"features", "access", "stacks"}},
	"cloud":         {APIs: []string{"features", "access", "stacks", "workers"}},
	"runs": {APIs: []string{
		"features", "access", "stacks", "configuration", "cloud", "policies", "workers", "vendors",
	}, IaC: true},
	"state": {APIs: []string{"features", "access", "stacks", "runs"}},
	"registry": {APIs: []string{
		"features", "access", "workers", "stacks", "configuration", "policies", "runs", "cloud",
	}, IaC: true},
	"vcs": {APIs: []string{
		"features", "access", "stacks", "configuration", "workers", "runs", "registry", "policies",
	}},
	"schedules": {APIs: []string{"features", "access", "stacks", "runs"}},
	"events": {APIs: []string{
		"features", "access", "workers", "stacks", "runs", "vcs", "policies", "registry",
	}},
}

// Graph is each domain and the domains whose api it may import.
func Graph() map[string][]string {
	out := make(map[string][]string, len(graph))
	for d, i := range graph {
		out[d] = slices.Clone(i.APIs)
	}
	return out
}

// Domains are the domains' names, sorted.
func Domains() []string { return slices.Sorted(maps.Keys(graph)) }

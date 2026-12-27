package specref

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	refgen "github.com/weaveplatform/infraweave/test/specref"
)

// ErrUnknownProduct is returned for a product name no reference has.
var ErrUnknownProduct = errors.New("specref: unknown product")

// Product is one Spacelift product's reference: a directory of pinned
// snapshots and a hand-written mapping, and the document and coverage report
// generated from them. Each product reads its own sources, keeps its own
// sources.lock.yaml and titles its own document and report; scaffold and
// parity read any product's document through Spec.
type Product struct {
	// Name selects the product on the command line: specref --product.
	Name string
	// Dir is the reference directory, relative to the repository root.
	Dir string
	// Spec is the generated document's file name in Dir.
	Spec string
	// Introspection is the file in Dir of the GraphQL schema Spec projects; a
	// product projected from its clients' calls has none.
	Introspection string
	// Baseline is the parity baseline that accepts what the served API
	// lacks of the reference.
	Baseline string
	// Register and Report are the inventory's outputs, relative to the
	// repository root; a product without an inventory report has no Report.
	Register string
	Report   string
	// TerraformCalls is the file in Dir that maps each Terraform resource
	// and data source of the capabilities register to the root fields it
	// calls; a product with no provider records has none.
	TerraformCalls string

	// owns says which served operations, by first tag, belong to the
	// product, since one served document holds every product.
	owns      func(tag string) bool
	generate  func(ctx context.Context, dir string) (*refgen.Generated, error)
	pins      func(lock []byte) (map[string]string, error)
	inventory func(dir string, out InventoryOutputs, check bool) error
}

// Deploy is Spacelift's IaC orchestration product, projected from its
// GraphQL schema, the spacelift-api-bruno collection and its Terraform
// provider.
//
// ref: report 02
var Deploy = Product{
	Name:          "deploy",
	Dir:           "api/reference/spacelift",
	Spec:          refgen.FileSpec,
	Introspection: refgen.FileIntrospection,
	Baseline:      "api/parity-baseline.deploy.json",
	Register:      "docs/data/graphql-inventory.json",
	Report:        "docs/research/reference/29-data-model-inventory.md",
	// The capabilities register's resource and data-source records are
	// Deploy's provider, terraform-provider-spacelift.
	TerraformCalls: refgen.FileTerraformOps,
	owns:           func(tag string) bool { return !flowsTag(tag) },
	generate: func(ctx context.Context, dir string) (*refgen.Generated, error) {
		src, err := refgen.ReadSources(dir)
		if err != nil {
			return nil, fmt.Errorf("deploy sources: %w", err)
		}
		g, err := refgen.Generate(ctx, src)
		if err != nil {
			return nil, fmt.Errorf("deploy reference: %w", err)
		}
		return g, nil
	},
	pins: deployPins,
	inventory: func(dir string, out InventoryOutputs, check bool) error {
		if check {
			return CheckInventory(dir, out)
		}
		return InventoryFile(dir, out)
	},
}

// Flows is Spacelift's workflow product, projected from the RPC paths its
// clients terraform-provider-flows and flowctl call.
//
// ref: report 02, "Flows: RPC to REST"
var Flows = Product{
	Name:     "flows",
	Dir:      "api/reference/spacelift-flows",
	Spec:     FileFlowsSpec,
	Baseline: "api/parity-baseline.flows.json",
	Register: "docs/data/flows-sdk-inventory.json",
	owns:     flowsTag,
	generate: func(ctx context.Context, dir string) (*refgen.Generated, error) {
		src, err := ReadFlowsSources(dir)
		if err != nil {
			return nil, err
		}
		return GenerateFlows(ctx, src)
	},
	pins:      flowsPins,
	inventory: flowsInventory,
}

// FlowsTagPrefix opens every Flows tag, so that no Flows tag collides with
// Deploy's own Flows tag, which holds the operations linking a Deploy
// account to Flows.
const FlowsTagPrefix = "Flows "

func flowsTag(tag string) bool { return strings.HasPrefix(tag, FlowsTagPrefix) }

// Products lists every product with a reference, in a fixed order.
func Products() []Product { return []Product{Deploy, Flows} }

// Inventory writes the product's inventory from the snapshots in dir, or
// with check fails with ErrDrift when the committed inventory is stale.
func (p Product) Inventory(dir string, out InventoryOutputs, check bool) error {
	return p.inventory(dir, out, check)
}

// Parity decides the outcome of each of the product's reference operations
// over the served operations whose first tag is the product's, so another
// product's operations are not reported infraweave-only. The zero Product
// compares every served operation.
func (p Product) Parity(in ParityInput) (*ParityReport, error) {
	return compareParity(in, p.owns)
}

// ProductNamed is the product called name.
func ProductNamed(name string) (Product, error) {
	for _, p := range Products() {
		if p.Name == name {
			return p, nil
		}
	}
	names := make([]string, 0, len(Products()))
	for _, p := range Products() {
		names = append(names, p.Name)
	}
	return Product{}, fmt.Errorf("%w %q; want one of %s", ErrUnknownProduct, name,
		strings.Join(names, ", "))
}

// Generate builds the product's document and coverage report from the
// sources in dir, without writing them.
func (p Product) Generate(ctx context.Context, dir string) (*refgen.Generated, error) {
	return p.generate(ctx, dir)
}

// GenerateDir regenerates the product's reference in dir in place.
func (p Product) GenerateDir(ctx context.Context, dir string) (*refgen.Generated, error) {
	g, err := p.generate(ctx, dir)
	if err != nil {
		return nil, err
	}
	return g, writeFiles(dir, p.outputs(g))
}

// CheckDir fails with ErrDrift when the committed document or report in dir
// is not what the committed sources generate.
func (p Product) CheckDir(ctx context.Context, dir string) error {
	g, err := p.generate(ctx, dir)
	if err != nil {
		return err
	}
	if err := refgen.CheckFiles(dir, p.outputs(g)); err != nil {
		return fmt.Errorf("%s reference: %w", p.Name, err)
	}
	return nil
}

func (p Product) outputs(g *refgen.Generated) map[string][]byte {
	return map[string][]byte{p.Spec: g.Spec, refgen.FileCoverage: g.Coverage}
}

// Pins are the fetch settings the product's sources.lock.yaml in dir pins,
// keyed by specref fetch's flag names, so a fetch nobody overrides
// refetches what the lock names. They are nil when dir has no lock yet.
func (p Product) Pins(dir string) (map[string]string, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil //nolint:nilnil // no lock yet means no pins, as documented
	}
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", dir, err)
	}
	defer root.Close()
	data, err := root.ReadFile(refgen.FileLock)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil //nolint:nilnil // no lock yet means no pins, as documented
	}
	if err != nil {
		return nil, fmt.Errorf("read lock: %w", err)
	}
	return p.pins(data)
}

func deployPins(data []byte) (map[string]string, error) {
	var lock refgen.Lock
	if err := yaml.Unmarshal(data, &lock); err != nil {
		return nil, fmt.Errorf("decode lock: %w", err)
	}
	return map[string]string{
		"endpoint":         lock.Introspection.Endpoint,
		"bruno-repo":       lock.Bruno.Repository,
		"bruno-ref":        lock.Bruno.Ref,
		"provider-repo":    lock.Provider.Repository,
		"provider-version": strings.TrimPrefix(lock.Provider.Ref, "v"),
	}, nil
}

func flowsPins(data []byte) (map[string]string, error) {
	var lock FlowsLock
	if err := yaml.Unmarshal(data, &lock); err != nil {
		return nil, fmt.Errorf("decode lock: %w", err)
	}
	pins := map[string]string{
		"flows-provider-repo": lock.Provider.Repository,
		"flows-provider-ref":  lock.Provider.Ref,
		"flowctl-repo":        lock.Flowctl.Repository,
		"flowctl-ref":         lock.Flowctl.Ref,
		"sdk-package":         lock.SDK.Package,
		"sdk-version":         lock.SDK.Version,
		"templates":           lock.Templates.Index,
		"registry":            lock.Registry.Manifest,
	}
	// A pin the lock lacks leaves the flag's own default in place.
	for k, v := range pins {
		if v == "" {
			delete(pins, k)
		}
	}
	return pins, nil
}

// sortedKeys returns m's keys in order.
func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

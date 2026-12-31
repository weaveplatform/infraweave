package capabilityprofile

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// The scheduled runs that capability profile files declare: each runs part
// of a local-machine capability profile in a way no pull request does.
const (
	// ScheduledRunPostgresNext is the nightly run on the next PostgreSQL
	// major, declared by postgresNext.
	ScheduledRunPostgresNext = "postgres-next"
	// ScheduledRunStress is the weekly run under stress, declared by stress.
	ScheduledRunStress = "stress"
	// ScheduledRunVendorsUpstream is the nightly run against the vendors'
	// real release indexes, declared by vendorsUpstream.
	ScheduledRunVendorsUpstream = "vendors-upstream"
)

// ScheduledRuns are the names Catalog.ScheduledRun takes.
var ScheduledRuns = []string{ScheduledRunPostgresNext, ScheduledRunStress, ScheduledRunVendorsUpstream}

// ErrUnknownScheduledRun is returned for a name that is none of
// ScheduledRuns, or that no capability profile file declares.
var ErrUnknownScheduledRun = errors.New("unknown scheduled run")

// PostgresNext is a capability profile file's postgresNext key: the part
// of the capability profile the nightly next-PostgreSQL run runs, with
// INFRAWEAVE_POSTGRES=next on local-testcontainers, and what reruns it.
type PostgresNext struct {
	// ParallelJobPartitions are the pull request parallel job partitions
	// it runs of a capability profile placed in them, in the order its
	// matrix lists them; a capability profile of any other placement runs
	// whole and names none.
	ParallelJobPartitions []string `yaml:"parallelJobPartitions,omitempty"`
	// Packages are go list patterns, ./<path>, and Paths are paths
	// relative to the repository, one ending in / standing for all below
	// it: a change to either reruns every file's part of the run.
	Packages []string `yaml:"packages,omitempty"`
	Paths    []string `yaml:"paths,omitempty"`
}

// Stress is a capability profile file's stress key: the pull request
// parallel job partitions the weekly stress run runs, in the order its
// matrix lists them.
type Stress struct {
	ParallelJobPartitions []string `yaml:"parallelJobPartitions"`
}

// VendorsUpstream is a capability profile file's vendorsUpstream key: the
// go test function that reads the vendors' real release indexes.
type VendorsUpstream struct {
	// Package is the test's package, ./<path>, relative to the repository.
	Package string `yaml:"package"`
	// Test is the function's name.
	Test string `yaml:"test"`
}

// ScheduledRun is what a scheduled run covers: a change to any of it since
// the run's last pass reruns it.
type ScheduledRun struct {
	// Packages are go list patterns, whose dependencies and tests count.
	Packages []string
	// Paths are the declaring files, so a run whose declaration grows runs
	// again, and the paths they declare.
	Paths []string
	// ParallelJobPartitions are the parallel job partitions it runs.
	ParallelJobPartitions []string
}

// ScheduledRun is what the capability profile files declare the scheduled
// run name to cover. The next-PostgreSQL run's parallel job partitions are
// left out: it covers how the stores behave on the next major, and its
// packages and paths are what can change that.
func (c *Catalog) ScheduledRun(name string) (ScheduledRun, error) {
	var run ScheduledRun
	declared := false
	for _, d := range c.Definitions() {
		switch {
		case name == ScheduledRunPostgresNext && d.PostgresNext != nil:
			run.Packages = append(run.Packages, d.PostgresNext.Packages...)
			run.Paths = append(run.Paths, d.PostgresNext.Paths...)
		case name == ScheduledRunStress && d.Stress != nil:
			run.ParallelJobPartitions = append(run.ParallelJobPartitions, d.Stress.ParallelJobPartitions...)
		case name == ScheduledRunVendorsUpstream && d.VendorsUpstream != nil:
			run.Packages = append(run.Packages, d.VendorsUpstream.Package)
		default:
			continue
		}
		declared = true
		run.Paths = append(run.Paths, path.Join("test/lab/hosting-environments", d.HostingEnvironment, d.Name+".yaml"))
	}
	if !declared {
		return ScheduledRun{}, fmt.Errorf("%w: no capability profile file declares %q; the scheduled runs are %s",
			ErrUnknownScheduledRun, name, strings.Join(ScheduledRuns, ", "))
	}
	return run, nil
}

// upstreamTest is a test that needs a real dependency, by its name.
var upstreamTest = regexp.MustCompile(`^TestAcc[A-Za-z0-9]+$`)

// validateScheduledRuns holds each scheduled run's key to what the run can
// run: a capability profile on local-machine's local-testcontainers, and
// partitions of p, packages and paths a checkout can hold.
func (d Definition) validateScheduledRuns(p *Placement) error {
	for key, declared := range map[string]bool{
		"postgresNext": d.PostgresNext != nil, "stress": d.Stress != nil, "vendorsUpstream": d.VendorsUpstream != nil,
	} {
		if declared && (d.HostingEnvironment != HostingEnvironmentLocalMachine || d.ProvisionedTestInfrastructure != InfrastructureLocalTestcontainers) {
			return fmt.Errorf("%w: %s runs on %s's %s, not %s's %s", ErrInvalidDefinition, key,
				HostingEnvironmentLocalMachine, InfrastructureLocalTestcontainers, d.HostingEnvironment, d.ProvisionedTestInfrastructure)
		}
	}
	if err := d.validatePostgresNext(p); err != nil {
		return err
	}
	if d.Stress != nil {
		if d.GherkinPlacement != PlacementParallelJobPartitions {
			return fmt.Errorf("%w: stress.parallelJobPartitions belong to a capability profile placed in %s",
				ErrInvalidDefinition, PlacementParallelJobPartitions)
		}
		if err := declaredPartitions("stress", d.Stress.ParallelJobPartitions, p); err != nil {
			return err
		}
	}
	if u := d.VendorsUpstream; u != nil {
		switch {
		case d.Runs != RunsGoPackages:
			return fmt.Errorf("%w: vendorsUpstream belongs to a capability profile that runs %s", ErrInvalidDefinition, RunsGoPackages)
		case !repositoryPackage(u.Package) || strings.Contains(u.Package, "..."):
			return fmt.Errorf("%w: vendorsUpstream.package %q is not one package, ./<path>", ErrInvalidDefinition, u.Package)
		case !upstreamTest.MatchString(u.Test):
			return fmt.Errorf("%w: vendorsUpstream.test %q is not a TestAcc function", ErrInvalidDefinition, u.Test)
		}
	}
	return nil
}

// validatePostgresNext holds postgresNext to naming the partitions of a
// capability profile placed in them and none of one that runs whole, and
// to packages and paths of the repository.
func (d Definition) validatePostgresNext(p *Placement) error {
	n := d.PostgresNext
	if n == nil {
		return nil
	}
	for _, pkg := range n.Packages {
		if !repositoryPackage(pkg) {
			return fmt.Errorf("%w: postgresNext.packages: %q is not a pattern of the repository's packages, ./<path>", ErrInvalidDefinition, pkg)
		}
	}
	for _, name := range n.Paths {
		if _, err := path.Match(name, ""); err != nil || !within(strings.TrimSuffix(name, "/")) {
			return fmt.Errorf("%w: postgresNext.paths: %q is not a clean path of the repository", ErrInvalidDefinition, name)
		}
	}
	if d.GherkinPlacement == PlacementParallelJobPartitions {
		return declaredPartitions("postgresNext", n.ParallelJobPartitions, p)
	}
	if len(n.ParallelJobPartitions) > 0 {
		return fmt.Errorf("%w: postgresNext.parallelJobPartitions belong to a capability profile placed in %s; this one runs whole",
			ErrInvalidDefinition, PlacementParallelJobPartitions)
	}
	return nil
}

// declaredPartitions holds names, key's parallelJobPartitions, to at least
// one of p's parallel job partitions, each once.
func declaredPartitions(key string, names []string, p *Placement) error {
	if len(names) == 0 {
		return fmt.Errorf("%w: %s.parallelJobPartitions names none of the parallel job partitions it runs", ErrInvalidDefinition, key)
	}
	for i, name := range names {
		if !slices.ContainsFunc(p.ParallelJobPartitions, func(q PlacementGroup) bool { return q.Name == name }) || slices.Contains(names[:i], name) {
			return fmt.Errorf("%w: %s.parallelJobPartitions: %q is not a parallel job partition of %s once",
				ErrInvalidDefinition, key, name, PlacementFile)
		}
	}
	return nil
}

// repositoryPackage reports whether pattern is ./ and a clean path below
// the repository's root.
func repositoryPackage(pattern string) bool {
	rel, ok := strings.CutPrefix(pattern, "./")
	return ok && within(rel)
}

// within reports whether p is a clean path below the repository's root.
func within(p string) bool {
	return p != "" && p != "." && path.Clean(p) == p && !path.IsAbs(p) && p != ".." && !strings.HasPrefix(p, "../")
}

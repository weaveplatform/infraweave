package cloudplatform

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/weaveplatform/infraweave/test/lab/suite"
)

// ErrPreflight is returned when a suite cannot safely provision every cloud it names.
var ErrPreflight = errors.New("cloud preflight failed")

// Provider checks the prerequisites of one managed cloud. Its errors must
// be safe to report without printing account identifiers or credentials.
type Provider interface {
	Identifiers() map[string]*regexp.Regexp
	CheckIdentity(context.Context, map[string]string) error
	CheckQuota(ctx context.Context, ids map[string]string, vcpus int, createCluster bool) error
	CheckCluster(context.Context, map[string]string, ClusterRequest) error
}

// Preflight checks a validated managed-cloud suite. It returns private inputs
// for provisioning only if every selected cloud passed.
func Preflight(ctx context.Context, repo string, s suite.Suite, paths map[string]string, providers map[string]Provider) (map[string]Inputs, error) {
	host := s.PlatformCloud()
	if s.Bounds == nil || !slices.Contains(s.Clouds, host) {
		return nil, fmt.Errorf("%w: the suite needs bounds and a hosting cloud", ErrPreflight)
	}
	var problems []error
	inputs := make(map[string]Inputs, len(s.Clouds))
	for _, cloud := range s.Clouds {
		in, err := checkCloud(ctx, repo, cloud, paths[cloud], cloud == host, s.Bounds, providers[cloud])
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", cloud, err))
			continue
		}
		inputs[cloud] = in
	}
	for _, cloud := range slices.Sorted(maps.Keys(paths)) {
		if !slices.Contains(s.Clouds, cloud) {
			problems = append(problems, fmt.Errorf("%s: %w: inputs name a cloud the suite does not select", cloud, ErrInputs))
		}
	}
	if problem := errors.Join(problems...); problem != nil {
		return nil, fmt.Errorf("%w: %w", ErrPreflight, problem)
	}
	return inputs, nil
}

func checkCloud(ctx context.Context, repo, cloud, path string, host bool, bounds *suite.Bounds, provider Provider) (Inputs, error) {
	if provider == nil || !slices.Contains(suite.Clouds, cloud) {
		return Inputs{}, fmt.Errorf("%w: no provider registered", ErrPreflight)
	}
	if err := checkRoots(repo, cloud, host); err != nil {
		return Inputs{}, err
	}
	input, err := readInputs(cloud, path, provider.Identifiers(), host, bounds.PoolCapacity)
	if err != nil {
		return Inputs{}, err
	}
	if err := provider.CheckIdentity(ctx, input.Identifiers); err != nil {
		return Inputs{}, fmt.Errorf("credentials: %w", err)
	}
	creating := input.ClusterRequest.Mode == "create"
	if err := provider.CheckQuota(ctx, input.Identifiers, bounds.VCPUs, creating); err != nil {
		return Inputs{}, fmt.Errorf("quota: %w", err)
	}
	if !creating {
		if err := provider.CheckCluster(ctx, input.Identifiers, input.ClusterRequest); err != nil {
			return Inputs{}, fmt.Errorf("existing cluster: %w", err)
		}
	}
	return input, nil
}

func checkRoots(repo, cloud string, host bool) error {
	roots := []string{rootPath(repo, cloud, Cluster), rootPath(repo, cloud, Deployment)}
	if host {
		roots = append(roots, rootPath(repo, cloud, Host))
	}
	for _, stage := range roots {
		for _, file := range []string{"versions.tf", ".terraform.lock.hcl"} {
			info, err := os.Stat(filepath.Join(stage, file))
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("%w: %s requires %s", ErrPreflight, filepath.Base(stage), file)
			}
		}
	}
	return nil
}

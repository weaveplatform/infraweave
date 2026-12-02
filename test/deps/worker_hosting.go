package deps

import (
	"maps"
	"slices"
)

// WorkerHosting returns the managed cloud worker installations of the
// borrowed deployment. It fails, and never provisions a substitute, when
// the run deployed no managed cloud workers.
func (d *Dependencies) WorkerHosting() ([]WorkerHosting, error) {
	if d.lab == nil || len(d.lab.Workers) == 0 {
		return nil, sectionError(sectionWorkers, "this run deployed no managed cloud workers")
	}
	return slices.Clone(d.lab.Workers), nil
}

// Platform returns the deployed platform of the borrowed deployment and
// what onboarding created on it, or fails when the run deployed none.
func (d *Dependencies) Platform() (*DeployedPlatform, error) {
	if d.lab == nil || d.lab.Platform == nil {
		return nil, sectionError(sectionPlatform, "this run deployed no platform")
	}
	p := *d.lab.Platform
	p.KeyFiles = maps.Clone(p.KeyFiles)
	return &p, nil
}

// VCS returns how the borrowed vcs run's provider reaches its scenarios,
// or fails when the run is not a vcs suite's.
func (d *Dependencies) VCS() (*VCSLab, error) {
	if d.lab == nil || d.lab.VCS == nil {
		return nil, sectionError(sectionVCS, "this run deployed no VCS lab")
	}
	v := *d.lab.VCS
	if v.GitHub != nil {
		github := *v.GitHub
		v.GitHub = &github
	}
	return &v, nil
}

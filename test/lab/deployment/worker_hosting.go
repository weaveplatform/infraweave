package deployment

import (
	"maps"
	"slices"
)

// WorkerHosting returns the managed cloud worker installations of the
// borrowed deployment. It fails, and never provisions a substitute, when
// the run deployed no managed cloud workers.
func (d *Deployment) WorkerHosting() ([]WorkerHosting, error) {
	if d == nil || len(d.Workers) == 0 {
		return nil, sectionError(sectionWorkers, "this run deployed no managed cloud workers")
	}
	return slices.Clone(d.Workers), nil
}

// PlatformSettings returns the deployed platform of the borrowed deployment and
// what onboarding created on it, or fails when the run deployed none.
func (d *Deployment) PlatformSettings() (*DeployedPlatform, error) {
	if d == nil || d.Platform == nil {
		return nil, sectionError(sectionPlatform, "this run deployed no platform")
	}
	p := *d.Platform
	p.KeyFiles = maps.Clone(p.KeyFiles)
	return &p, nil
}

// VCSSettings returns how the borrowed vcs run's provider reaches its scenarios,
// or fails when the run is not a vcs suite's.
func (d *Deployment) VCSSettings() (*VCSLab, error) {
	if d == nil || d.VCS == nil {
		return nil, sectionError(sectionVCS, "this run deployed no VCS lab")
	}
	v := *d.VCS
	if v.GitHub != nil {
		github := *v.GitHub
		v.GitHub = &github
	}
	return &v, nil
}

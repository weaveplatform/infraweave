package deployment

import (
	"maps"
	"slices"
)

// WorkerHosting returns the managed cloud worker installations m names. It
// fails, and never names a substitute, when there is no manifest or the
// run deployed no managed cloud workers.
func (m *Manifest) WorkerHosting() ([]WorkerHosting, error) {
	if m == nil || len(m.Workers) == 0 {
		return nil, sectionError(sectionWorkers, "this run deployed no managed cloud workers")
	}
	return slices.Clone(m.Workers), nil
}

// DeployedPlatform returns a copy of the deployed platform m names and
// what onboarding created on it, or fails when the run deployed none.
func (m *Manifest) DeployedPlatform() (*Platform, error) {
	if m == nil || m.Platform == nil {
		return nil, sectionError(sectionPlatform, "this run deployed no platform")
	}
	p := *m.Platform
	p.KeyFiles = maps.Clone(p.KeyFiles)
	return &p, nil
}

// DeployedVCS returns a copy of how the vcs run's provider reaches its
// scenarios, or fails when the run is not a vcs suite's.
func (m *Manifest) DeployedVCS() (*VCS, error) {
	if m == nil || m.VCS == nil {
		return nil, sectionError(sectionVCS, "this run deployed no VCS provider")
	}
	v := *m.VCS
	if v.GitHub != nil {
		github := *v.GitHub
		v.GitHub = &github
	}
	return &v, nil
}

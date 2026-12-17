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

// DeployedRelyingParties returns a copy of the credential federation relying
// parties m names, or fails when the run applied none.
func (m *Manifest) DeployedRelyingParties() ([]RelyingParty, error) {
	if m == nil || len(m.RelyingParties) == 0 {
		return nil, sectionError(sectionRelyingParties, "this run applied no credential federation relying parties")
	}
	out := slices.Clone(m.RelyingParties)
	for i := range out {
		out[i].Principal = maps.Clone(out[i].Principal)
	}
	return out, nil
}

// DeployedFederation returns a copy of the federation identifiers m
// names, or fails when the run names none.
func (m *Manifest) DeployedFederation() (*Federation, error) {
	if m == nil || m.Federation == nil {
		return nil, sectionError(sectionFederation, "this run names no federation identifiers")
	}
	f := Federation{}
	if a := m.Federation.Azure; a != nil {
		azure := *a
		f.Azure = &azure
	}
	if g := m.Federation.GCP; g != nil {
		gcp := *g
		f.GCP = &gcp
	}
	return &f, nil
}

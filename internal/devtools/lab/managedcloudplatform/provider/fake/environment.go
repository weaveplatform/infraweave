package fake

import (
	"slices"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// fixtureRoles maps each root role a cloud run applies with Terraform to
// the fixture root that stands in for it. The runner services root is absent: it runs on the runner's
// Docker, which a fake run has as a real one does.
var fixtureRoles = map[capabilityprofile.RootRole]string{
	capabilityprofile.RootHostingDeployment:    RootHosting,
	capabilityprofile.RootRunSources:           RootRunSources,
	capabilityprofile.RootWorkerCluster:        RootCluster,
	capabilityprofile.RootWorkerPoolDeployment: RootPoolDeployment,
	capabilityprofile.RootCredentialFederation: RootCredentialFederation,
}

// Environment is e with each cloud root's path replaced by the fixture
// root of its role, so a run of e's managed cloud platform applies the
// fixture roots against a Cloud; the runner services root keeps its real
// path. e itself is left as it was.
func Environment(e capabilityprofile.Environment) capabilityprofile.Environment {
	if e.ManagedCloudPlatform == nil {
		return e
	}
	m := *e.ManagedCloudPlatform
	m.Roots = slices.Clone(m.Roots)
	m.WorkerPoolClouds = slices.Clone(m.WorkerPoolClouds)
	m.CapabilityProfiles = slices.Clone(m.CapabilityProfiles)
	m.Prerequisites = slices.Clone(m.Prerequisites)
	for i, r := range m.Roots {
		if kind, ok := fixtureRoles[r.Role]; ok {
			m.Roots[i].Path = Root(kind)
		}
	}
	e.ManagedCloudPlatform = &m
	return e
}

package fake_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// Each role Terraform applies becomes the fixture root of its kind, the runner
// services root stays the real one, the order and every other field are
// kept, and the environment handed in is left as it was.
func TestUnitEnvironmentSwapsEachRoleForItsFixtureRoot(t *testing.T) {
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	want := map[capabilityprofile.RootRole]string{
		capabilityprofile.RootHostingDeployment:    fake.Root(fake.RootHosting),
		capabilityprofile.RootRunSources:           fake.Root(fake.RootRunSources),
		capabilityprofile.RootWorkerCluster:        fake.Root(fake.RootCluster),
		capabilityprofile.RootWorkerPoolDeployment: fake.Root(fake.RootPoolDeployment),
		capabilityprofile.RootCredentialFederation: fake.Root(fake.RootCredentialFederation),
	}
	for _, cloud := range capabilityprofile.WorkerPoolClouds {
		committed, err := c.Environment(cloud)
		if err != nil {
			t.Fatal(err)
		}
		before := slices.Clone(committed.ManagedCloudPlatform.Roots)
		swapped := fake.Environment(committed)
		got, m := swapped.ManagedCloudPlatform, committed.ManagedCloudPlatform
		if !slices.Equal(m.Roots, before) {
			t.Errorf("%s: Environment changed the roots it was handed: %v", cloud, m.Roots)
		}
		if swapped.Name != committed.Name || swapped.Digest != committed.Digest || got.Bounds != m.Bounds ||
			!slices.Equal(got.WorkerPoolClouds, m.WorkerPoolClouds) || !slices.Equal(got.CapabilityProfiles, m.CapabilityProfiles) ||
			!reflect.DeepEqual(got.Prerequisites, m.Prerequisites) || len(got.Roots) != len(m.Roots) {
			t.Fatalf("%s: Environment changed more than the root paths: %+v", cloud, got)
		}
		for i, r := range got.Roots {
			path, swaps := want[r.Role]
			if !swaps {
				path = m.Roots[i].Path
			}
			if r.Role != m.Roots[i].Role || r.Cloud() != m.Roots[i].Cloud() || r.Path != path {
				t.Errorf("%s: root %d = %+v; want role %s of %q at %s", cloud, i, r, m.Roots[i].Role, m.Roots[i].Cloud(), path)
			}
		}
		if services, ok := got.Root(capabilityprofile.RootRunnerServices, ""); !ok || services.Path != "test/terraform/local-docker-services" {
			t.Errorf("%s: runner-services root %+v, %v; want the real one", cloud, services, ok)
		}
	}
	if e := fake.Environment(capabilityprofile.Environment{Name: "aws"}); e.ManagedCloudPlatform != nil || e.Name != "aws" {
		t.Errorf("an environment without a managed cloud platform = %+v", e)
	}
}

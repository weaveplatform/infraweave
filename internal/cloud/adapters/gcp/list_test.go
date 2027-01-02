package gcp

import (
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
)

func TestUnitListReadsEveryPageOfTheProjectsAccountsWithThePrefix(t *testing.T) {
	f, c, _ := gcpHost(t, false)
	want := make([]string, 0, 3)
	for _, id := range []string{"iw-01jc0000000000000000000001", "iw-01jc0000000000000000000002", "iw-01jc0000000000000000000003"} {
		want = append(want, f.AddCreated(project, id).Email)
	}
	f.AddCreated(project, "terraform-deployer")
	accounts, err := c.List(t.Context(), "iw-")
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, 3)
	for _, a := range accounts {
		got = append(got, a.Email)
	}
	if !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}
	f.FailNext(gcpfake.FaultDenied, 1)
	var refused *integration.GCPRefused
	if _, err := c.List(t.Context(), "iw-"); !errors.As(err, &refused) || refused.Status != 403 {
		t.Errorf("a refused listing = %v", err)
	}
}

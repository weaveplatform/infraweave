package azure

import (
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
)

func TestUnitOwnedApplicationsReadsEveryPageOfTheOperatorsOwn(t *testing.T) {
	f := start(t)
	want := make([]string, 0, 3)
	for _, name := range []string{"infraweave-acme-01", "infraweave-acme-02", "infraweave-acme-03"} {
		want = append(want, f.fake.AddOwned(client, name).ID)
	}
	f.fake.AddOwned("another-operator", "infraweave-globex-01")
	c := f.client()
	apps, err := c.OwnedApplications(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, 3)
	for _, a := range apps {
		got = append(got, a.ObjectID)
	}
	if !slices.Equal(got, want) {
		t.Errorf("listed %v, want %v", got, want)
	}

	f.fake.FailNext(entrafake.FaultMalformed, 1)
	var g *GraphError
	if _, err := c.OwnedApplications(t.Context()); !errors.As(err, &g) || g.Code != "MalformedAnswer" {
		t.Errorf("a malformed page = %v", err)
	}
	f.fake.FailNext(entrafake.FaultServerError, 100)
	if _, err := c.OwnedApplications(t.Context()); !errors.As(err, &g) || g.Status != 500 {
		t.Errorf("a failing Graph = %v", err)
	}
}

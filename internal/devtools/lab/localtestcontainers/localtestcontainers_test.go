package localtestcontainers_test

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/localtestcontainers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
)

func TestUnitContainersProvisionsNothing(t *testing.T) {
	var p testinfrastructure.Provisioner = localtestcontainers.Provisioner{}
	r := testinfrastructure.Run{Directory: t.TempDir()}
	if pre, err := p.Preflight(t.Context(), r); err != nil || pre != (testinfrastructure.Prerequisites{}) {
		t.Errorf("Preflight = %+v, %v", pre, err)
	}
	j, err := p.Up(t.Context(), r)
	if err != nil || j.Owner != "" {
		t.Errorf("Up = %+v, %v; want a journal without an owner", j, err)
	}
	d, err := p.Attach(t.Context(), r, j)
	if err != nil || d.Schema != 0 {
		t.Errorf("Attach = %+v, %v; want no manifest", d, err)
	}
	if err := p.Diagnostics(t.Context(), r); err != nil {
		t.Errorf("Diagnostics = %v", err)
	}
	if c, err := p.Down(t.Context(), r); err != nil || !c.Passed || c.Before != nil || c.Owner != "" {
		t.Errorf("Down = %+v, %v", c, err)
	}
}

package localdockerservices_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
)

// The server a deployed capability profile runs against is elsewhere: the
// runner starts neither a server nor Dex, and issues no certificate for
// them.
func TestUnitServicesAloneStartNoServerForADeployedProfile(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"200"}}
	p := h.platform(root(t))
	p.ServicesAlone = true
	s := &server{}
	p.Deployed = s
	r := deployedRun(t)
	j, err := p.Up(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if h.variables["dex"] != nil || h.variables["server"] != nil || len(s.hooks) != 0 {
		t.Errorf("the services' variables %v; the server's hooks %v", h.variables, s.hooks)
	}
	for _, service := range []string{pki.Dex, pki.Server} {
		if _, err := os.Stat(filepath.Join(r.Directory, localdockerservices.PKIDirectory, pki.CertificateOf(service))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s's certificate: %v", service, err)
		}
	}
	m, err := p.Attach(t.Context(), r, j)
	if err != nil {
		t.Fatal(err)
	}
	if m.Services == nil || m.Services.Gitea.URL == "" || m.Services.Dex != nil || m.Platform != nil {
		t.Errorf("the manifest %+v", m)
	}
}

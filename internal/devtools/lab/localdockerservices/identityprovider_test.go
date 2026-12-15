package localdockerservices_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
)

// identityProvider is an IdentityProvider that sets the dex variable to
// issuer once Dex's certificate exists, and records the certificates it
// found.
type identityProvider struct {
	issuer   string
	err      error
	prepared bool
	dexCert  bool
	server   bool
}

func (i *identityProvider) Prepare(_ context.Context, r testinfrastructure.Run, v *localdockerservices.Variables) error {
	i.prepared = true
	dir := filepath.Join(r.Directory, localdockerservices.PKIDirectory)
	_, err := os.Stat(filepath.Join(dir, pki.CertificateOf(pki.Dex)))
	i.dexCert = err == nil
	_, err = os.Stat(filepath.Join(dir, pki.CertificateOf(pki.Server)))
	i.server = err == nil
	if i.err != nil {
		return i.err
	}
	if i.issuer != "" {
		v.Dex = &localdockerservices.DexVariables{Image: "dex", Issuer: i.issuer, ClientID: "infraweave-lab"}
	}
	return nil
}

func TestUnitIdentityProviderAppliesDexWithoutAServer(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"200"}}
	p := h.platform(root(t))
	idp := &identityProvider{issuer: "https://unit.trycloudflare.com"}
	p.IdentityProvider = idp
	// A deployed suite's run applies Dex alone too: the deployment it
	// serves is not on this runner.
	r := deployedRun(t)
	j, err := p.Up(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	if !idp.prepared || !idp.dexCert || idp.server {
		t.Errorf("Prepare ran %t, with Dex's certificate %t and the server front's %t", idp.prepared, idp.dexCert, idp.server)
	}
	dex, _ := h.variables["dex"].(map[string]any)
	if dex["issuer"] != idp.issuer || h.variables["server"] != nil {
		t.Errorf("the root's variables %v", h.variables)
	}
	if j.Issuer != idp.issuer {
		t.Errorf("the journal Up returned records issuer %q", j.Issuer)
	}
	recorded, err := journal.Read(r.Directory)
	if err != nil || recorded.Issuer != idp.issuer {
		t.Errorf("the written journal = %+v, %v", recorded, err)
	}
	m, err := p.Attach(t.Context(), r, j)
	if err != nil || m.Services.Dex == nil || m.Services.Dex.Issuer != idp.issuer || m.Platform != nil {
		t.Errorf("manifest %+v, %v", m, err)
	}
	if c, err := p.Down(t.Context(), r); err != nil || !c.Passed {
		t.Errorf("Down = %+v, %v", c, err)
	}
}

func TestUnitIdentityProviderOutputWithAServerIsRefused(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"200"}}
	p := h.platform(root(t))
	p.IdentityProvider = &identityProvider{issuer: "https://unit.trycloudflare.com"}
	r, _ := newRun(t)
	h.outputHook = func() map[string]any {
		out := h.servicesOutput()
		out["server"] = map[string]any{"container": strings.Repeat("f", 64), "image": "sha256:" + strings.Repeat("0", 64)}
		return out
	}
	if _, err := p.Up(t.Context(), r); !errors.Is(err, localdockerservices.ErrOutput) || !strings.Contains(err.Error(), "Dex alone") {
		t.Fatalf("Up with a server in the output = %v", err)
	}
	if h.ran("docker exec") {
		t.Error("the services were bootstrapped from a refused output")
	}
}

func TestUnitIdentityProviderOutputWithoutDexIsRefused(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"200"}}
	p := h.platform(root(t))
	p.IdentityProvider = &identityProvider{issuer: "https://unit.trycloudflare.com"}
	r, _ := newRun(t)
	h.outputHook = func() map[string]any {
		out := h.servicesOutput()
		delete(out, "dex")
		return out
	}
	if _, err := p.Up(t.Context(), r); !errors.Is(err, localdockerservices.ErrOutput) {
		t.Fatalf("Up without Dex in the output = %v", err)
	}
}

func TestUnitAFailedIdentityProviderAppliesNothing(t *testing.T) {
	for name, idp := range map[string]*identityProvider{
		"fails":           {err: errHook},
		"sets no dex var": {},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			p := h.platform(root(t))
			p.IdentityProvider = idp
			r, _ := newRun(t)
			if _, err := p.Up(t.Context(), r); !errors.Is(err, localdockerservices.ErrIdentityProvider) || h.ran("terraform apply") {
				t.Errorf("Up = %v; applied %t", err, h.ran("terraform apply"))
			}
		})
	}
}

// A Deployed takes precedence: the server and Dex are both applied on
// the runner, and the IdentityProvider is never asked.
func TestUnitADeployedServerOutranksTheIdentityProvider(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"200"}}
	p := h.platform(root(t))
	idp := &identityProvider{issuer: "https://unit.trycloudflare.com"}
	p.IdentityProvider = idp
	p.Deployed = &server{}
	if _, err := p.Up(t.Context(), deployedRun(t)); err != nil {
		t.Fatal(err)
	}
	if idp.prepared || h.variables["server"] == nil {
		t.Errorf("IdentityProvider prepared %t; variables %v", idp.prepared, h.variables)
	}
}

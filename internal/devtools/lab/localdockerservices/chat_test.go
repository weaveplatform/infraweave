package localdockerservices_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

func TestUnitAChatSectionMakesThePlatformTheHostedChatServices(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	chat := deployment.Chat{Service: "slack", RelayURL: "http://127.0.0.1:8766", Channel: "C0EXAMPLE", Member: "U0EXAMPLE"}
	p.Chat = &chat
	if p.Name() != capabilityprofile.InfrastructureHostedChatServices {
		t.Errorf("named %s", p.Name())
	}
	r := up(t, h, p)
	if j, err := journal.Read(r.Directory); err != nil || j.ProvisionedTestInfrastructure != string(capabilityprofile.InfrastructureHostedChatServices) {
		t.Errorf("the journal, which a cleanup in another process reads, is %+v, %v", j, err)
	}
	d, err := p.Attach(t.Context(), r, journal.Deployment{Owner: r.Owner})
	if err != nil || d.DeployedOn != capabilityprofile.InfrastructureHostedChatServices || d.Services == nil || d.Chat == nil || *d.Chat != chat || d.VCS != nil {
		t.Fatalf("manifest %+v, %v", d, err)
	}
	p.Chat = &deployment.Chat{Service: "slack"}
	if _, err := p.Attach(t.Context(), r, journal.Deployment{Owner: r.Owner}); !errors.Is(err, deployment.ErrManifest) {
		t.Errorf("Attach with a section a manifest refuses = %v", err)
	}
}

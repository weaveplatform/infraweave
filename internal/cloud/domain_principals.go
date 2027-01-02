package cloud

import (
	"context"
	"errors"
	"fmt"

	"github.com/aws/aws-sdk-go-v2/service/sts"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
)

// PrincipalsDeps are what Principals takes: the cloud settings, the
// platform assertions cloud.azure.identity platform signs in with, and,
// for a test, the STS client's options, the Graph client's and the
// Google Cloud client's.
type PrincipalsDeps struct {
	Settings   Settings
	Assertions accessapi.PlatformAssertions
	STS        []func(*sts.Options)
	Graph      azure.Options
	GCP        gcp.Options
}

// Principals is the cloudapi.Principals of the installation d.Settings
// names: the operator application's owned applications under
// cloud.azure, and the iw- service accounts of cloud.gcp.project, each
// reached with the identity the server's own deletions use. It fails
// when cloud.gcp's settings build no Google Cloud client.
func Principals(d PrincipalsDeps) (cloudapi.Principals, error) {
	var p principals
	if d.Settings.Azure.Configured() {
		graph := d.Graph
		if graph.AWS == nil {
			graph.AWS = hostidentity.NewAWS(d.Settings.AWS.STSEndpoint, d.STS...)
		}
		if graph.Platform == nil && d.Assertions != nil {
			graph.Platform = platform{d.Assertions}
		}
		p.apps = azure.New(d.Settings.Azure, graph)
	}
	sas, err := serviceAccounts(Deps{Settings: d.Settings, STS: d.STS, GCP: d.GCP})
	if err != nil {
		return nil, err
	}
	p.sas = sas
	return p, nil
}

// principals lists and deletes through the Graph and Google Cloud
// clients, either nil when its cloud is not configured.
type principals struct {
	apps *azure.Client
	sas  *gcp.Client
}

// ErrPrincipalKind is a Principal of a kind no configured cloud holds.
var ErrPrincipalKind = errors.New("cloud: no configured cloud holds principals of this kind")

func (p principals) List(ctx context.Context) ([]cloudapi.Principal, error) {
	var out []cloudapi.Principal
	if p.apps != nil {
		apps, err := p.apps.OwnedApplications(ctx)
		if err != nil {
			return nil, fmt.Errorf("cloud: %w", err)
		}
		for _, a := range apps {
			out = append(out, cloudapi.Principal{Kind: cloudapi.PrincipalEntraApplication, ID: a.ObjectID, Name: a.DisplayName})
		}
	}
	if p.sas != nil {
		accounts, err := p.sas.List(ctx, integration.GCPAccountPrefix)
		if err != nil {
			return nil, fmt.Errorf("cloud: %w", err)
		}
		for _, a := range accounts {
			out = append(out, cloudapi.Principal{Kind: cloudapi.PrincipalGCPServiceAccount, ID: a.Email, Name: a.Email})
		}
	}
	return out, nil
}

func (p principals) Delete(ctx context.Context, pr cloudapi.Principal) error {
	var err error
	switch {
	case pr.Kind == cloudapi.PrincipalEntraApplication && p.apps != nil:
		err = p.apps.DeleteApplication(ctx, pr.ID)
	case pr.Kind == cloudapi.PrincipalGCPServiceAccount && p.sas != nil:
		err = p.sas.Delete(ctx, pr.ID)
	default:
		return fmt.Errorf("%w: %s %s", ErrPrincipalKind, pr.Kind, pr.ID)
	}
	if err != nil {
		return fmt.Errorf("cloud: %w", err)
	}
	return nil
}

// AzureSignsInAsPlatform reports whether cloud.azure signs in to Entra ID
// with the server's own platform assertion, which only a process holding
// the platform's federation key, inside the cluster, can sign.
func (s Settings) AzureSignsInAsPlatform() bool {
	return s.Azure.Configured() && s.Azure.Identity == azure.IdentityPlatform
}

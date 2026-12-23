package managedcloudplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// FederationProfile is the capability profile whose run applies the
// credential federation roots of its run-deploys-into clouds.
const FederationProfile = "cloud-credential-federation"

// ErrFederation is returned when a credential federation stage cannot be
// applied or reports relying parties other than its cloud's.
var ErrFederation = errors.New("the credential federation relying parties")

// sha256Hex is a lowercase SHA-256 in hex.
var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// federationTargets are the run-deploys-into clouds whose credential
// federation roots the run applies, in the order environment.yaml lists
// their roots: none unless the run selects FederationProfile, which an
// empty selection does; then the clouds Settings.RunDeploysIntoClouds
// narrows to, or every one the profile's file declares. A cloud without
// a root is an error, never skipped.
func (p *Platform) federationTargets(environment string, m *capabilityprofile.ManagedCloudPlatform) ([]string, error) {
	selected := p.Settings.CapabilityProfiles
	if !slices.Contains(m.CapabilityProfiles, FederationProfile) || len(selected) > 0 && !slices.Contains(selected, FederationProfile) {
		return nil, nil
	}
	want := p.Settings.RunDeploysIntoClouds
	if len(want) == 0 {
		d, err := p.definition(environment, FederationProfile)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrFederation, err)
		}
		want = d.Dimensions[capabilityprofile.DimensionRunDeploysIntoCloud]
	}
	var out []string
	for _, r := range m.Roots {
		if r.Role == capabilityprofile.RootCredentialFederation && slices.Contains(want, r.Cloud()) {
			out = append(out, r.Cloud())
		}
	}
	for _, c := range want {
		if !slices.Contains(out, c) {
			return nil, fmt.Errorf("%w: %s has no %s root for %s", ErrFederation, environment, capabilityprofile.RootCredentialFederation, c)
		}
	}
	return out, nil
}

// federationStage is the credential federation root of target, kept at
// runs/<owner>/<target>/credential-federation/ and journalled under
// target.
func federationStage(m *capabilityprofile.ManagedCloudPlatform, target string) stages.Stage {
	r, _ := m.Root(capabilityprofile.RootCredentialFederation, target) // federationTargets found it
	return stages.Stage{Cloud: target, Role: r.Role, Root: r.Path}
}

// federation is what every credential federation root takes from the
// onboarded deployment: the deployment's issuer, its public URL; the aud
// of the account's tokens, the issuer's host and the account's slug; the
// account's slug; and the run space the runs are in.
type federation struct {
	issuer, audience, account, space string
	hosting                          string
	owner                            string
	ownership                        journal.Ownership
}

// federate applies the credential federation root of each target after
// onboarding and worker attach, holds each stage's relying_parties output
// to its cloud and its inventory to the run, and journals both under the
// target, then the manifest's federation section under the hosting
// cloud. A run that selects no FederationProfile applies nothing.
func (p *Platform) federate(ctx context.Context, e *stages.Engine, m *capabilityprofile.ManagedCloudPlatform, clouds map[string]inputs.Cloud, h hosted) error {
	targets, err := p.federationTargets(e.Journal.HostingEnvironment(), m)
	if err != nil || len(targets) == 0 {
		return err
	}
	u, err := url.Parse(h.Platform.PublicURL)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%w: the deployment's public URL names no host", ErrFederation)
	}
	ev := h.Record.Evidence()
	if ev.Account == "" || h.Record.RunSpaceID == "" {
		return fmt.Errorf("%w: onboarding recorded no account slug or run space", ErrFederation)
	}
	f := federation{
		issuer: h.Platform.PublicURL, audience: u.Host + "/" + ev.Account, account: ev.Account, space: h.Record.RunSpaceID,
		hosting: e.Journal.HostingEnvironment(), owner: e.Journal.Owner(), ownership: e.Journal.Ownership(),
	}
	workers, err := attachedWorkers(e.Journal.Value(), m.WorkerPoolClouds)
	if err != nil {
		return err
	}
	section := deployment.Federation{}
	for _, target := range targets {
		vars, err := p.federationVariables(ctx, f, target, clouds, workers)
		if err != nil {
			return err
		}
		if err := p.relyingParties(ctx, e, federationStage(m, target), target, vars); err != nil {
			return err
		}
		if err := federationSection(&section, f, target, vars, clouds); err != nil {
			return err
		}
	}
	if section.Azure == nil && section.GCP == nil {
		return nil
	}
	raw, err := json.Marshal(section)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFederation, err)
	}
	if err := e.Journal.Record(f.hosting, func(c *journal.Cloud) { c.Federation = raw }); err != nil {
		return fmt.Errorf("%w: %w", ErrFederation, err)
	}
	return nil
}

// attachedWorkers are the worker installations the journal records for
// each worker pool cloud, with the identity its pools declare; a cloud
// whose pools never attached is absent.
func attachedWorkers(j *journal.Deployment, clouds []string) (map[string]deployment.WorkerHosting, error) {
	out := map[string]deployment.WorkerHosting{}
	for _, cloud := range clouds {
		entry := j.Clouds[cloud]
		if entry == nil || len(entry.Hosting) == 0 {
			continue
		}
		var h HostingRecord
		if err := json.Unmarshal(entry.Hosting, &h); err != nil {
			return nil, fmt.Errorf("%w: the journalled %s hosting: %w", ErrFederation, cloud, err)
		}
		out[cloud] = deployment.WorkerHosting{Provider: cloud, Owner: j.Owner, Identity: h.Identity}
	}
	return out, nil
}

// workerIdentity is one worker pool cloud's entry of the gcp root's
// worker_identities: what its launchers present to Google.
type workerIdentity struct {
	Issuer   string `json:"issuer"`
	Subject  string `json:"subject"`
	Audience string `json:"audience"`
	// TokenAudience is the aud of the token requested for Audience.
	TokenAudience string `json:"token_audience"` //nolint:tagliatelle // the root's variable
}

// awsRoleScope is the aws root's role_scope: the IAM path and permissions
// boundary of the CI role's stages, from the cluster root's stage_scope.
type awsRoleScope struct {
	IAMPath             string `json:"iam_path"`             //nolint:tagliatelle // the root's variable
	PermissionsBoundary string `json:"permissions_boundary"` //nolint:tagliatelle // the root's variable
}

// federationVariables are target's root's variables: the ownership and
// f, the target provider's identifier variables, and on aws the account
// slug, the server's principal, each attached pool's launcher principal,
// and the CI role's scope and the landing zone role when the inputs name
// them; on gcp what each attached pool's launchers present. A pool cloud
// that is not attached is null, so its root creates no worker party.
func (p *Platform) federationVariables(ctx context.Context, f federation, target string, clouds map[string]inputs.Cloud,
	workers map[string]deployment.WorkerHosting,
) (map[string]any, error) {
	vars := map[string]any{"ownership": f.ownership, "issuer": f.issuer, "audience": f.audience, "space_id": f.space}
	pr, err := p.providers().Lookup(target)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFederation, err)
	}
	root, ok := pr.(provider.RelyingPartyRoot)
	if !ok {
		return nil, fmt.Errorf("%w: the %s provider names no relying-party root variables", ErrFederation, target)
	}
	ids := provider.Identifiers(clouds[target].Identifiers)
	own, err := root.RelyingPartyVariables(ids)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFederation, err)
	}
	maps.Copy(vars, own)
	principals := map[string]provider.TrustedPrincipal{}
	for _, cloud := range slices.Sorted(maps.Keys(workers)) {
		pool, err := p.providers().Lookup(cloud)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrFederation, err)
		}
		tp, err := pool.WorkerPrincipal(ctx, workers[cloud], provider.Target{Cloud: target, Identifiers: ids})
		if err != nil {
			return nil, fmt.Errorf("%w: the %s launchers into %s: %w", ErrFederation, cloud, target, err)
		}
		principals[cloud] = tp
	}
	switch target {
	case provider.CloudAWS:
		return p.awsFederationVariables(ctx, vars, f, clouds, principals)
	case provider.CloudGCP:
		identities := map[string]*workerIdentity{}
		for _, cloud := range capabilityprofile.WorkerPoolClouds {
			identities[cloud] = nil
			if tp, ok := principals[cloud]; ok {
				identities[cloud] = &workerIdentity{Issuer: tp.Issuer, Subject: tp.Subject, Audience: tp.Audience, TokenAudience: tp.TokenAudience}
			}
		}
		vars["worker_identities"] = identities
	}
	return vars, nil
}

// awsFederationVariables adds the aws root's own variables to vars.
func (p *Platform) awsFederationVariables(ctx context.Context, vars map[string]any, f federation, clouds map[string]inputs.Cloud,
	principals map[string]provider.TrustedPrincipal,
) (map[string]any, error) {
	vars["account_slug"] = f.account
	arn, err := inputs.Clouds(clouds).ServerPrincipalARN(f.hosting, provider.CloudAWS)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFederation, err)
	}
	host, err := p.providers().Lookup(f.hosting)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrFederation, err)
	}
	server, err := host.ServerPrincipal(ctx, provider.Deployment{
		Owner: f.owner, Identifiers: provider.Identifiers(clouds[f.hosting].Identifiers), ServerPrincipalARN: arn,
	}, provider.CloudAWS)
	if err != nil {
		return nil, fmt.Errorf("%w: the server into aws: %w", ErrFederation, err)
	}
	vars["server_principal_arn"] = server.ARN
	arns := map[string]*string{}
	for _, cloud := range capabilityprofile.WorkerPoolClouds {
		arns[cloud] = nil
		if tp, ok := principals[cloud]; ok {
			arns[cloud] = &tp.ARN
		}
	}
	vars["worker_principal_arns"] = arns
	aws := clouds[provider.CloudAWS]
	if raw, ok := aws.Cluster["stage_scope"]; ok {
		var scope awsRoleScope
		if err := json.Unmarshal(raw, &scope); err != nil {
			return nil, fmt.Errorf("%w: the aws inputs' cluster.stage_scope: %w", ErrFederation, err)
		}
		vars["role_scope"] = scope
	}
	if raw, ok := aws.Hosting["landing_zone_role_arn"]; ok {
		vars["landing_zone_role_arn"] = raw
	}
	return vars, nil
}

// relyingPartyOutput is one entry of a credential federation root's
// relying_parties output, as the roots print it.
type relyingPartyOutput struct {
	Cloud                 string            `json:"cloud"`
	CredentialIssuingPath string            `json:"credential_issuing_path"` //nolint:tagliatelle // the root's output
	WorkerPoolCloud       *string           `json:"worker_pool_cloud"`       //nolint:tagliatelle // the root's output
	Name                  string            `json:"name"`
	Expect                string            `json:"expect"`
	Grant                 string            `json:"grant"`
	Stack                 string            `json:"stack"`
	Principal             map[string]string `json:"principal"`
	Value                 struct {
		Locator string `json:"locator"`
		SHA256  string `json:"sha256"`
	} `json:"value"`
}

// relyingParties applies target's credential federation stage with vars
// and journals its relying parties, in the manifest's shape, and its
// inventory under target, which the cloud's readback then covers.
func (p *Platform) relyingParties(ctx context.Context, e *stages.Engine, st stages.Stage, target string, vars map[string]any) error {
	raw, err := e.Apply(ctx, st, vars)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFederation, err)
	}
	parties, err := checkRelyingParties(raw, target)
	if err != nil {
		return err
	}
	inventory, err := e.Output(ctx, st, "inventory")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFederation, err)
	}
	_, entries, err := e.Inventory(inventory)
	if err != nil {
		return fmt.Errorf("%w: the %s inventory: %w", ErrFederation, target, err)
	}
	record, err := json.Marshal(parties)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrFederation, err)
	}
	if err := e.Journal.Record(target, func(c *journal.Cloud) {
		c.RelyingParties, c.RelyingPartiesInventory = record, entries
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrFederation, err)
	}
	return nil
}

// checkRelyingParties decodes raw, a relying_parties output, holding it
// to exactly the roots' keys, at least one entry, each of target, named,
// and with a value hash, and returns its entries in the manifest's shape.
// The manifest's own validation holds the paths, expectations and grants.
func checkRelyingParties(raw json.RawMessage, target string) ([]deployment.RelyingParty, error) {
	var parties []relyingPartyOutput
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&parties); err != nil || len(parties) == 0 {
		return nil, fmt.Errorf("%w: the %s relying_parties output is not a list of relying parties: %w", ErrFederation, target, err)
	}
	out := make([]deployment.RelyingParty, 0, len(parties))
	for _, rp := range parties {
		if rp.Cloud != target || rp.Name == "" || !sha256Hex.MatchString(rp.Value.SHA256) {
			return nil, fmt.Errorf("%w: the %s relying_parties output holds an entry of another cloud, without a name or without a value hash",
				ErrFederation, target)
		}
		pool := ""
		if rp.WorkerPoolCloud != nil {
			pool = *rp.WorkerPoolCloud
		}
		out = append(out, deployment.RelyingParty{
			Cloud: rp.Cloud, CredentialIssuingPath: rp.CredentialIssuingPath, WorkerPoolCloud: pool, Name: rp.Name,
			Expect: rp.Expect, Grant: rp.Grant, Stack: rp.Stack, Principal: rp.Principal,
			Value: deployment.RelyingPartyValue{Locator: rp.Value.Locator, SHA256: rp.Value.SHA256},
		})
	}
	return out, nil
}

// federationSection adds target's identifiers a grant step needs to s:
// on azure the tenant, the subscription its root's variables name, the
// client ID of the principal that owns the applications the server
// creates and that of the grant principal the steps sign in as; on gcp
// the federation project. A cloud whose root takes no
// such variable, as a fake cloud's, adds nothing.
func federationSection(s *deployment.Federation, f federation, target string, vars map[string]any, clouds map[string]inputs.Cloud) error {
	switch target {
	case provider.CloudAzure:
		subscription, _ := vars["subscription_id"].(string)
		if subscription == "" {
			return nil
		}
		operator, err := inputs.Clouds(clouds).ApplicationOwnerClientID(f.hosting)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrFederation, err)
		}
		grant, err := inputs.Clouds(clouds).GrantClientID()
		if err != nil {
			return fmt.Errorf("%w: %w", ErrFederation, err)
		}
		tenant := clouds[provider.CloudAzure].ServerTrust.TenantID
		if tenant == "" {
			return fmt.Errorf("%w: the inputs of azure hold no serverTrust.tenantId", ErrFederation)
		}
		s.Azure = &deployment.FederationAzure{TenantID: tenant, SubscriptionID: subscription, OperatorClientID: operator, GrantClientID: grant}
	case provider.CloudGCP:
		if project, _ := vars["project_id"].(string); project != "" {
			s.GCP = &deployment.FederationGCP{Project: project}
		}
	}
	return nil
}

// journalledFederation is the manifest's relyingParties and federation
// sections from the journal: every run-deploys-into cloud's relying
// parties, in the order of clouds, and the hosting cloud's federation
// section. A run that applied no credential federation stage has neither.
func journalledFederation(j journal.Deployment, clouds []string) ([]deployment.RelyingParty, *deployment.Federation, error) {
	var parties []deployment.RelyingParty
	for _, cloud := range clouds {
		entry := j.Clouds[cloud]
		if entry == nil || len(entry.RelyingParties) == 0 {
			continue
		}
		var rp []deployment.RelyingParty
		if err := json.Unmarshal(entry.RelyingParties, &rp); err != nil {
			return nil, nil, fmt.Errorf("%w: the journalled %s relying parties: %w", ErrManifest, cloud, err)
		}
		parties = append(parties, rp...)
	}
	host := j.Clouds[j.HostingEnvironment]
	if len(parties) == 0 || host == nil || len(host.Federation) == 0 {
		return parties, nil, nil
	}
	var f deployment.Federation
	if err := json.Unmarshal(host.Federation, &f); err != nil {
		return nil, nil, fmt.Errorf("%w: the journalled federation section: %w", ErrManifest, err)
	}
	return parties, &f, nil
}

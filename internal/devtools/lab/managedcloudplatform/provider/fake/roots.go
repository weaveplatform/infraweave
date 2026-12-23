package fake

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// RootsDirectory holds the fixture roots, relative to the repository.
const RootsDirectory = "internal/devtools/lab/managedcloudplatform/provider/fake/roots"

// The fixture root kinds, each a directory of RootsDirectory.
const (
	RootHosting        = "hosting"
	RootCluster        = "cluster"
	RootPoolDeployment = "pool-deployment"
	RootRunSources     = "run-sources"
	// RootCredentialFederation stands in for a run-deploys-into cloud's
	// relying-party root.
	RootCredentialFederation = "credential-federation" //nolint:gosec // G101 reads the root kind's name as a credential
)

// errNoRoot is returned for a root kind no fixture root has.
var errNoRoot = errors.New("no fixture root of the kind")

// errNoOrganization is returned for a run-sources apply without
// TF_VAR_organization, which Terraform refuses as a missing variable.
var errNoOrganization = errors.New("No value for required variable: organization") //nolint:staticcheck,revive // Terraform's message

// RootKinds are the fixture root kinds.
var RootKinds = []string{RootHosting, RootCluster, RootPoolDeployment, RootRunSources, RootCredentialFederation}

// Root is the fixture root of kind, relative to the repository.
func Root(kind string) string { return path.Join(RootsDirectory, kind) }

// required are the variables each fixture root declares without a
// default, which a plan without them refuses as Terraform does.
var required = map[string][]string{
	RootHosting:        {"ownership", "provider_name", "domain_name", "operator_keys", "image"},
	RootCluster:        {"ownership", "cloud", "cluster_id", "name", "endpoint", "ca_certificate"},
	RootPoolDeployment: {"ownership", "cloud", "cluster_stage", "cluster", "server", "pools", "module_revision", "artifacts"},
	// The organization and the token come from TF_VAR_organization and
	// TF_VAR_token, never the variables file.
	RootRunSources: {"ownership"},
	// The credential federation root takes the cloud it records in from
	// its target_cloud, which the fake provider's RelyingPartyVariables
	// names.
	RootCredentialFederation: {"ownership", "issuer", "audience", "space_id", RelyingPartyVariable},
}

// variables are what a stage's variables file holds, as the fixture roots
// read them.
type variables struct {
	Ownership struct {
		Owner              string            `json:"owner"`
		HostingEnvironment string            `json:"hosting_environment"` //nolint:tagliatelle // the roots' variable
		ExpiresAt          string            `json:"expires_at"`          //nolint:tagliatelle // the roots' variable
		Labels             map[string]string `json:"labels"`
	} `json:"ownership"`
	Cloud         json.RawMessage `json:"cloud"`
	CloudProvider struct {
		Provider string `json:"provider"`
	} `json:"-"`
	ProviderName  string `json:"provider_name"` //nolint:tagliatelle // the roots' variable
	DomainName    string `json:"domain_name"`   //nolint:tagliatelle // the roots' variable
	ClusterID     string `json:"cluster_id"`    //nolint:tagliatelle // the roots' variable
	Name          string `json:"name"`
	Endpoint      string `json:"endpoint"`
	CACertificate string `json:"ca_certificate"` //nolint:tagliatelle // the roots' variable
	ClusterStage  struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Owned bool   `json:"owned"`
	} `json:"cluster_stage"` //nolint:tagliatelle // the roots' variable
	Pools []struct {
		ResourceName string          `json:"resource_name"` //nolint:tagliatelle // the roots' variable
		Capacity     json.RawMessage `json:"capacity"`
	} `json:"pools"`
	ModuleRevision string `json:"module_revision"` //nolint:tagliatelle // the roots' variable
	Artifacts      struct {
		ControllerImage string          `json:"controller_image"` //nolint:tagliatelle // the roots' variable
		BootstrapImage  string          `json:"bootstrap_image"`  //nolint:tagliatelle // the roots' variable
		RunnerImages    json.RawMessage `json:"runner_images"`    //nolint:tagliatelle // the roots' variable
	} `json:"artifacts"`
	ReportedOwner string            `json:"reported_owner"` //nolint:tagliatelle // the roots' variable
	Launcher      map[string]string `json:"launcher"`
	Issuer        string            `json:"issuer"`
	Audience      string            `json:"audience"`
	SpaceID       string            `json:"space_id"`     //nolint:tagliatelle // the roots' variable
	TargetCloud   string            `json:"target_cloud"` //nolint:tagliatelle // the roots' variable
	Fail          bool              `json:"fail"`
	// Organization is the run-sources root's, which TF_VAR_organization
	// sets, never the variables file.
	Organization string `json:"-"`
}

// applied is what applying a fixture root creates: its one resource, by
// its address, and its outputs.
type applied struct {
	Address string
	Record  Record
	Outputs map[string]any
}

// labels are the ownership labels with the owner and expiry set, as the
// fixture roots merge them.
func (v variables) labels() map[string]string {
	out := maps.Clone(v.Ownership.Labels)
	if out == nil {
		out = map[string]string{}
	}
	out[OwnerLabel] = v.Ownership.Owner
	out[ExpiresAtLabel] = v.Ownership.ExpiresAt
	return out
}

func inventory(r Record, owner, lifecycle string) []any {
	return []any{map[string]any{
		"kind": r.Kind, "id": r.ID, "scope": r.Scope, "owned": true, "owner": owner, "lifecycle": lifecycle,
	}}
}

// Issuer is where the hosting fixture root says it serves the run's Dex
// for a deployment at domain.
func Issuer(domain string) string { return "https://" + domain + ":8443/dex" }

// apply returns what the fixture root of kind creates and prints for v,
// as its main.tf does.
func apply(kind string, v variables) (applied, error) {
	owner := v.Ownership.Owner
	switch kind {
	case RootHosting:
		r := Record{Kind: KindPlatform, ID: "platform/" + owner, Scope: "region", Labels: v.labels()}
		return applied{Address: "terraform_data.platform", Record: r, Outputs: map[string]any{
			"platform": map[string]any{
				"schema": 1, "kind": "platform", "provider": v.ProviderName, "owner": owner,
				"hosting_environment": v.Ownership.HostingEnvironment, "public_url": "https://" + v.DomainName,
				"issuer": Issuer(v.DomainName),
			},
			"inventory": inventory(r, owner, "deployment"),
		}}, nil
	case RootCluster:
		r := Record{Kind: KindCluster, ID: v.ClusterID, Scope: "region", State: ClusterReadyState, Labels: v.labels()}
		return applied{Address: "terraform_data.cluster", Record: r, Outputs: map[string]any{
			"cluster": map[string]any{
				"schema": 1, "kind": "worker-cluster", "owner": owner, "hosting_environment": v.Ownership.HostingEnvironment,
				"provider": v.CloudProvider.Provider, "id": v.ClusterID, "name": v.Name, "endpoint": v.Endpoint,
				"ca_certificate": v.CACertificate, "owned": true, "inventory": inventory(r, owner, "cluster"),
			},
		}}, nil
	case RootPoolDeployment:
		return applyPoolDeployment(v), nil
	case RootRunSources:
		return applyRunSources(v)
	case RootCredentialFederation:
		return applyCredentialFederation(v), nil
	}
	return applied{}, fmt.Errorf("%w: %q", errNoRoot, kind)
}

// applyRunSources is the run-sources root's repository, named for the
// owner as the real root names it, recorded in the hosting cloud's
// directory without labels.
func applyRunSources(v variables) (applied, error) {
	if v.Organization == "" {
		return applied{}, errNoOrganization
	}
	owner := v.Ownership.Owner
	name := journal.SourcesRepository(owner)
	r := Record{Kind: KindGitHubRepository, ID: v.Organization + "/" + name, Scope: "global"}
	return applied{Address: "terraform_data.sources", Record: r, Outputs: map[string]any{
		"sources": map[string]any{
			"provider": "github", "organization": v.Organization, "name": name,
			"url": "https://github.com/" + v.Organization + "/" + name + ".git",
		},
		"inventory": []any{map[string]any{
			"kind": "github:repository", "id": r.ID, "scope": "global", "owned": true, "owner": owner, "lifecycle": "deployment",
		}},
	}}, nil
}

func applyPoolDeployment(v variables) applied {
	owner := v.Ownership.Owner
	r := Record{Kind: KindNamespace, ID: v.ClusterStage.ID + "/namespace/iw-workers", Scope: v.ClusterStage.ID, Labels: v.labels()}
	reported := owner
	if v.ReportedOwner != "" {
		reported = v.ReportedOwner
	}
	uid := sha256.Sum256([]byte(r.ID))
	chart := sha256.Sum256([]byte("chart"))
	pools := make([]any, 0, len(v.Pools))
	for _, p := range v.Pools {
		pools = append(pools, map[string]any{
			"resource_name": p.ResourceName, "resource_uid": "uid-" + p.ResourceName, "mode": "Managed",
			"requested_pool_id": nil, "capacity": p.Capacity, "credentials_ref": "pool-credentials",
		})
	}
	return applied{Address: "terraform_data.installation", Record: r, Outputs: map[string]any{
		"hosting": map[string]any{
			"schema": 1, "kind": "worker-hosting", "hosting_environment": v.Ownership.HostingEnvironment, "expires_at": v.Ownership.ExpiresAt,
			"owner": reported, "cloud": v.Cloud,
			"cluster": map[string]any{
				"id": v.ClusterStage.ID, "name": v.ClusterStage.Name, "cluster_id": "fake-" + v.CloudProvider.Provider,
				"kubernetes_version": "1.34", "managed_profile": "fixture", "owned": v.ClusterStage.Owned,
				"network_ids": []string{"network-1"},
			},
			"namespace": map[string]any{"name": "iw-workers", "uid": hex.EncodeToString(uid[:16]), "owned": true},
			"installation": map[string]any{
				"release_name": "infraweave-workers", "chart_version": "0.1.0", "chart_sha256": hex.EncodeToString(chart[:]),
				"controller_service_account": "controller", "run_service_account": "run", "crds_owned": true,
			},
			"artifacts": map[string]any{
				"module_revision": v.ModuleRevision, "controller_image": v.Artifacts.ControllerImage,
				"bootstrap_image": v.Artifacts.BootstrapImage, "runner_images": v.Artifacts.RunnerImages,
			},
			"pools":     pools,
			"resources": map[string]any{"controller": map[string]any{}},
			"inventory": inventory(r, owner, "setup"),
		},
		"launcher_identity": launcherIdentity(v.Launcher),
	}}
}

// parseVariables decodes a variables file and returns the required
// variables of kind it lacks.
func parseVariables(kind string, raw []byte) (variables, []string, error) {
	var v variables
	var present map[string]json.RawMessage
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &present); err != nil {
			return v, nil, fmt.Errorf("the variables file: %w", err)
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			return v, nil, fmt.Errorf("the variables file: %w", err)
		}
	}
	if len(v.Cloud) > 0 {
		if err := json.Unmarshal(v.Cloud, &v.CloudProvider); err != nil {
			return v, nil, fmt.Errorf("the cloud variable: %w", err)
		}
	}
	var missing []string
	for _, name := range required[kind] {
		if _, ok := present[name]; !ok {
			missing = append(missing, name)
		}
	}
	return v, slices.Clip(missing), nil
}

// launcherIdentity is the launcher_identity output the pool deployment
// fixture root prints for its launcher variable: nil without one, and
// otherwise the identity of the worker pool cloud whose shape it has.
func launcherIdentity(l map[string]string) any {
	switch {
	case l == nil:
		return nil
	case l["web_identity_issuer"] != "":
		return map[string]any{"provider": "AWS_IAM_ROLE", "issuer": l["web_identity_issuer"], "subject": l["role_arn"], "aws_principal_arn": l["role_arn"]}
	case l["identity_id"] != "":
		return map[string]any{
			"provider": "KUBERNETES_SERVICE_ACCOUNT", "issuer": "https://oidc.example.test/fake/",
			"subject": "system:serviceaccount:iw-workers:workers-worker-controller", "aws_principal_arn": l["aws_role_arn"],
		}
	}
	return map[string]any{"provider": "GCP_SERVICE_ACCOUNT", "issuer": "https://accounts.google.com", "subject": l["unique_id"], "aws_principal_arn": l["aws_role_arn"]}
}

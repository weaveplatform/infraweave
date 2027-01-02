package stackshttp

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
)

// credentialReader names the computed variables of each stack in names
// and answers the Google Cloud integrations in gcp, or fails the read
// failing names with err.
type credentialReader struct {
	names   map[kernel.ULID][]string
	gcp     map[kernel.ULID]stacksapi.GCPIntegration
	legacy  map[kernel.ULID]stacksapi.LegacyAws
	err     error
	failing string
}

func (c credentialReader) CredentialVariables(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]string, error) {
	if c.failing == "variables" {
		return nil, c.err
	}
	return c.names, nil
}

func (c credentialReader) GCPIntegrations(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.GCPIntegration, error) {
	if c.failing == "gcp" {
		return nil, c.err
	}
	return c.gcp, nil
}

func (c credentialReader) LegacyAws(context.Context, kernel.AccountID, []stacksapi.Stack) (map[kernel.ULID]stacksapi.LegacyAws, error) {
	if c.failing == "legacy" {
		return nil, c.err
	}
	return c.legacy, nil
}

// storedConfig answers one stored variable for every stack.
type storedConfig struct{ unbound }

func (storedConfig) RuntimeConfig(_ context.Context, _ kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID][]stacksapi.ConfigElementWithSource, error) {
	out := map[kernel.ULID][]stacksapi.ConfigElementWithSource{}
	for _, id := range stacks {
		out[id] = []stacksapi.ConfigElementWithSource{
			{ConfigElement: stacksapi.ConfigElement{ID: "AWS_SESSION_TOKEN", Value: new("mine")}},
			{ConfigElement: stacksapi.ConfigElement{ID: "ZONE", Value: new("eu")}},
		}
	}
	return out, nil
}

// TestUnitRuntimeConfigCredentials checks that a stack's runtimeConfig
// lists each computed credential variable its cloud integrations set as a
// computed write-only element, by ID, unless a stored variable of its name
// replaces it, and that a failed read fails the view.
func TestUnitRuntimeConfigCredentials(t *testing.T) {
	t.Parallel()
	server := New(stack.New(stack.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	server.BindConfiguration(storedConfig{})
	account := kernel.NewAccountID()
	attached, bare := kernel.NewULID(), kernel.NewULID()
	stacks := []stack.Stack{
		{Settings: stacksapi.Settings{Stack: stacksapi.Stack{ID: attached, Slug: "a", Space: account.ULID}, VendorConfig: []byte(`{}`)}},
		{Settings: stacksapi.Settings{Stack: stacksapi.Stack{ID: bare, Slug: "b", Space: account.ULID}, VendorConfig: []byte(`{}`)}},
	}
	names := []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SECURITY_TOKEN", "AWS_SESSION_TOKEN"}
	server.BindCredentials(credentialReader{names: map[kernel.ULID][]string{attached: names}})
	views, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...)
	if err != nil || len(views) != 2 {
		t.Fatal(views, err)
	}
	ids := make([]string, 0, len(views[0].RuntimeConfig))
	for _, e := range views[0].RuntimeConfig {
		ids = append(ids, e.Element.Id)
		computed := e.Element.Id != "AWS_SESSION_TOKEN" && e.Element.Id != "ZONE"
		if e.Element.Runtime != computed || e.Element.WriteOnly != computed || (computed && e.Element.Value != nil) {
			t.Errorf("%s = %+v", e.Element.Id, e.Element)
		}
	}
	if !slices.Equal(ids, []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SECURITY_TOKEN", "AWS_SESSION_TOKEN", "ZONE"}) {
		t.Errorf("attached stack's elements %v", ids)
	}
	if len(views[1].RuntimeConfig) != 2 || views[1].RuntimeConfig[0].Element.Id != "AWS_SESSION_TOKEN" {
		t.Errorf("bare stack's elements %+v", views[1].RuntimeConfig)
	}
	broken := errors.New("cloud unavailable")
	for _, failing := range []string{"variables", "gcp", "legacy"} {
		server.BindCredentials(credentialReader{err: broken, failing: failing})
		if _, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...); !errors.Is(err, broken) {
			t.Fatalf("%s: err = %v", failing, err)
		}
	}
}

// TestUnitStackIntegrationsAnswerTheGCPIntegration checks that a
// stack's integrations answer its Google Cloud integration activated with
// its account and scopes, and its provider when its worker generates the
// token, and that a stack without one answers it inactive.
func TestUnitStackIntegrationsAnswerTheGCPIntegration(t *testing.T) {
	t.Parallel()
	server := New(stack.New(stack.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	server.BindConfiguration(storedConfig{})
	account := kernel.NewAccountID()
	integrated, bare, worker := kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	stacks := []stack.Stack{
		{Settings: stacksapi.Settings{Stack: stacksapi.Stack{ID: integrated, Slug: "a", Space: account.ULID}, VendorConfig: []byte(`{}`)}},
		{Settings: stacksapi.Settings{Stack: stacksapi.Stack{ID: bare, Slug: "b", Space: account.ULID}, VendorConfig: []byte(`{}`)}},
		{Settings: stacksapi.Settings{Stack: stacksapi.Stack{ID: worker, Slug: "c", Space: account.ULID}, VendorConfig: []byte(`{}`)}},
	}
	email := "iw-a@installation.iam.gserviceaccount.com"
	scopes := []string{"https://www.googleapis.com/auth/compute"}
	provider := "projects/123/locations/global/workloadIdentityPools/workers/providers/aws-hosts"
	server.BindCredentials(credentialReader{gcp: map[kernel.ULID]stacksapi.GCPIntegration{
		integrated: {ServiceAccountEmail: email, TokenScopes: scopes},
		worker:     {ServiceAccountEmail: "deploy@customer.iam.gserviceaccount.com", TokenScopes: scopes, Worker: true, WorkloadIdentityProvider: provider},
	}})
	views, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...)
	if err != nil || len(views) != 3 {
		t.Fatal(views, err)
	}
	in := views[0].Integrations
	if in == nil || !in.Gcp.Activated || in.Gcp.ServiceAccountEmail == nil || *in.Gcp.ServiceAccountEmail != email ||
		!slices.Equal(in.Gcp.TokenScopes, scopes) || in.DriftDetection != nil || in.Gcp.GenerateCredentialsInWorker ||
		in.Gcp.WorkloadIdentityProvider != nil {
		t.Fatalf("integrations = %+v", in)
	}
	// A worker-generated integration names the customer's provider.
	if w := views[2].Integrations; w == nil || !w.Gcp.GenerateCredentialsInWorker || w.Gcp.WorkloadIdentityProvider == nil ||
		*w.Gcp.WorkloadIdentityProvider != provider {
		t.Fatalf("a worker's integrations = %+v", w)
	}
	if in := views[1].Integrations; in == nil || in.Gcp.Activated || in.Gcp.TokenScopes == nil || in.Aws.Activated {
		t.Fatalf("a stack without integrations answers %+v", in)
	}
}

// TestUnitStackIntegrationsAnswerTheLegacyAwsRole checks that a stack's
// integrations answer its legacy AWS role activated, and a stack without
// one the trust policy statement and link its role would need, inactive.
func TestUnitStackIntegrationsAnswerTheLegacyAwsRole(t *testing.T) {
	t.Parallel()
	server := New(stack.New(stack.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	account := kernel.NewAccountID()
	stacks := []stack.Stack{
		{Settings: stacksapi.Settings{Stack: stacksapi.Stack{ID: kernel.NewULID(), Slug: "a"}, VendorConfig: []byte(`{}`)}},
		{Settings: stacksapi.Settings{Stack: stacksapi.Stack{ID: kernel.NewULID(), Slug: "b"}, VendorConfig: []byte(`{}`)}},
	}
	server.BindCredentials(credentialReader{legacy: map[kernel.ULID]stacksapi.LegacyAws{
		stacks[0].ID: {
			RoleARN: "arn:aws:iam::222222222222:role/l", Region: new("eu-west-1"), Duration: 900, Worker: true,
			ExternalID: "ours", Statement: "statement a", Link: "link a",
		},
		stacks[1].ID: {Statement: "statement b", Link: "link b"},
	}})
	views, err := server.views(t.Context(), kernel.Principal{AccountID: account}, stacks...)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []api.StackIntegrationAws{
		{
			Activated: true, AssumedRoleArn: new("arn:aws:iam::222222222222:role/l"), Region: new("eu-west-1"),
			DurationSeconds: new(int32(900)), GenerateCredentialsInWorker: true, ExternalID: new("ours"),
			AssumeRolePolicyStatement: "statement a", AssumeRoleLink: "link a",
		},
		{AssumeRolePolicyStatement: "statement b", AssumeRoleLink: "link b"},
	} {
		if got := views[i].Integrations.Aws; !reflect.DeepEqual(got, want) {
			t.Errorf("stack %d's aws = %+v, want %+v", i, got, want)
		}
	}
}

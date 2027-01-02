package ciidentity_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// values are the identifiers the fixtures' variables hold.
var values = map[string]string{
	"ROLE":         "arn:aws:iam::000000000000:role/writer",
	"REGION":       "eu-west-1",
	"CLIENT":       "00000000-0000-0000-0000-00000000c11e",
	"TENANT":       "00000000-0000-0000-0000-0000000te0a0",
	"SUBSCRIPTION": "00000000-0000-0000-0000-000000005ab5",
	"PROVIDER":     "projects/1/locations/global/workloadIdentityPools/pool/providers/github",
	"ACCOUNT":      "writer@project.iam.gserviceaccount.com",
}

func lookup(name string) string { return values[name] }

var (
	awsIdentity   = ciidentity.Identity{Name: "writer", AWS: &capabilityprofile.AWSIdentity{Role: "ROLE", Region: "REGION"}}
	azureIdentity = ciidentity.Identity{Name: "deleter", Azure: &capabilityprofile.AzureIdentity{
		ClientID: "CLIENT", TenantID: "TENANT", SubscriptionID: "SUBSCRIPTION",
	}}
	gcpIdentity = ciidentity.Identity{Name: "writer", GCP: &capabilityprofile.GCPIdentity{WorkloadIdentityProvider: "PROVIDER", ServiceAccount: "ACCOUNT"}}
)

// source serves the token endpoint, minting minted-for-<audience>.
func source(t *testing.T) (ciidentity.Source, *[]string) {
	t.Helper()
	s, audiences := endpoint(t, http.StatusOK, `{"value":"minted-for-AUDIENCE"}`)
	return ciidentity.Source{URL: s.URL + "/token?api-version=2.0", RequestToken: requestToken}, audiences
}

// tokenFile checks that path lies in dir, holds the token minted for
// audience and is readable by its owner alone.
func tokenFile(t *testing.T, dir, path, audience string) {
	t.Helper()
	if filepath.Dir(path) != dir {
		t.Errorf("the token file %s is not in %s", path, dir)
	}
	got, err := repofiles.Read(t, path)
	if err != nil || string(got) != "minted-for-"+audience {
		t.Errorf("the token file holds %q, %v; want the token minted for %s", got, err, audience)
	}
	private(t, path, 0o600)
}

func private(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != want {
		t.Errorf("%s has mode %v, want %v", path, info.Mode().Perm(), want)
	}
}

// environ maps a sign-in's KEY=value additions, failing on a repeat.
func environ(t *testing.T, kvs []string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, kv := range kvs {
		k, v, ok := strings.Cut(kv, "=")
		if _, seen := out[k]; !ok || seen {
			t.Fatalf("the additions %q hold %q, which is no new KEY=value", kvs, kv)
		}
		out[k] = v
	}
	return out
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func TestUnitSignInAsksForEachCloudsAudience(t *testing.T) {
	src, audiences := source(t)
	for _, id := range []ciidentity.Identity{awsIdentity, azureIdentity, gcpIdentity} {
		if _, err := src.SignIn(t.Context(), filepath.Join(t.TempDir(), id.Cloud()), id, lookup); err != nil {
			t.Fatalf("%s: %v", id.Cloud(), err)
		}
	}
	want := []string{"sts.amazonaws.com", "api://AzureADTokenExchange", "https://iam.googleapis.com/" + values["PROVIDER"]}
	if !slices.Equal(*audiences, want) {
		t.Errorf("the endpoint was asked for %q; want %q", *audiences, want)
	}
}

// Outside a job with permissions: id-token: write there is no endpoint to
// sign in through, and the error names both of its variables; an endpoint
// that refuses fails the sign-in without its token.
func TestUnitSignInFailsNamingTheMissingTokenEndpoint(t *testing.T) {
	_, err := ciidentity.FromEnviron([]string{"PATH=/bin", "GITHUB_ACTIONS=true"})
	if !errors.Is(err, ciidentity.ErrNoTokenEndpoint) {
		t.Fatalf("FromEnviron = %v", err)
	}
	for _, want := range []string{ciidentity.RequestURLVariable, ciidentity.RequestTokenVariable, "id-token: write"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("FromEnviron = %v, want it to name %s", err, want)
		}
	}
	s, _ := endpoint(t, http.StatusOK, "")
	src := ciidentity.Source{URL: s.URL + "/token?api-version=2.0", RequestToken: "wrong"}
	for _, id := range []ciidentity.Identity{awsIdentity, azureIdentity, gcpIdentity} {
		dir := t.TempDir()
		_, err := src.SignIn(t.Context(), dir, id, lookup)
		if !errors.Is(err, ciidentity.ErrSignIn) || !errors.Is(err, ciidentity.ErrToken) || !strings.Contains(err.Error(), id.Name) {
			t.Errorf("%s: SignIn through a refusing endpoint = %v", id.Cloud(), err)
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Errorf("%s: a refused sign-in left %v", id.Cloud(), entries)
		}
	}
}

func TestUnitAWSSignInNamesTheRoleAndTheTokenFile(t *testing.T) {
	src, _ := source(t)
	dir := filepath.Join(t.TempDir(), "sign-in", "writer")
	got, err := src.SignIn(t.Context(), dir, awsIdentity, lookup)
	if err != nil {
		t.Fatal(err)
	}
	env := environ(t, got)
	if want := []string{"AWS_REGION", "AWS_ROLE_ARN", "AWS_ROLE_SESSION_NAME", "AWS_WEB_IDENTITY_TOKEN_FILE"}; !slices.Equal(keys(env), want) {
		t.Errorf("the additions name %v; want %v", keys(env), want)
	}
	if env["AWS_ROLE_ARN"] != values["ROLE"] || env["AWS_REGION"] != values["REGION"] || env["AWS_ROLE_SESSION_NAME"] != "infraweave-lab-writer" {
		t.Errorf("the additions are %v", env)
	}
	if env["AWS_WEB_IDENTITY_TOKEN_FILE"] != filepath.Join(dir, "aws.jwt") {
		t.Errorf("the token file is %s", env["AWS_WEB_IDENTITY_TOKEN_FILE"])
	}
	tokenFile(t, dir, env["AWS_WEB_IDENTITY_TOKEN_FILE"], "sts.amazonaws.com")
	private(t, dir, 0o700)
}

// The Azure sign-in selects the workload identity credential, which
// azidentity's AZURE_TOKEN_CREDENTIALS names, so its default chain reads
// the token file and never probes for a managed identity.
func TestUnitAzureSignInNamesTheApplicationAndTheTokenFile(t *testing.T) {
	src, _ := source(t)
	dir := filepath.Join(t.TempDir(), "deleter")
	got, err := src.SignIn(t.Context(), dir, azureIdentity, lookup)
	if err != nil {
		t.Fatal(err)
	}
	env := environ(t, got)
	want := []string{"AZURE_CLIENT_ID", "AZURE_FEDERATED_TOKEN_FILE", "AZURE_SUBSCRIPTION_ID", "AZURE_TENANT_ID", "AZURE_TOKEN_CREDENTIALS"}
	if !slices.Equal(keys(env), want) {
		t.Errorf("the additions name %v; want %v", keys(env), want)
	}
	if env["AZURE_CLIENT_ID"] != values["CLIENT"] || env["AZURE_TENANT_ID"] != values["TENANT"] ||
		env["AZURE_SUBSCRIPTION_ID"] != values["SUBSCRIPTION"] || env["AZURE_TOKEN_CREDENTIALS"] != "WorkloadIdentityCredential" {
		t.Errorf("the additions are %v", env)
	}
	if env["AZURE_FEDERATED_TOKEN_FILE"] != filepath.Join(dir, "azure.jwt") {
		t.Errorf("the token file is %s", env["AZURE_FEDERATED_TOKEN_FILE"])
	}
	tokenFile(t, dir, env["AZURE_FEDERATED_TOKEN_FILE"], "api://AzureADTokenExchange")
}

func TestUnitGCPSignInWritesAnExternalAccountFile(t *testing.T) {
	src, _ := source(t)
	dir := filepath.Join(t.TempDir(), "writer")
	got, err := src.SignIn(t.Context(), dir, gcpIdentity, lookup)
	if err != nil {
		t.Fatal(err)
	}
	env := environ(t, got)
	credentials := filepath.Join(dir, "gcp-credentials.json")
	if !slices.Equal(keys(env), []string{"GOOGLE_APPLICATION_CREDENTIALS"}) || env["GOOGLE_APPLICATION_CREDENTIALS"] != credentials {
		t.Fatalf("the additions are %v; want GOOGLE_APPLICATION_CREDENTIALS=%s alone", env, credentials)
	}
	private(t, credentials, 0o600)
	raw, err := repofiles.Read(t, credentials)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]any
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(dir, "gcp.jwt")
	want := map[string]any{
		"type":               "external_account",
		"audience":           "//iam.googleapis.com/" + values["PROVIDER"],
		"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
		"token_url":          "https://sts.googleapis.com/v1/token",
		"service_account_impersonation_url": "https://iamcredentials.googleapis.com/v1/projects/-/serviceAccounts/" +
			values["ACCOUNT"] + ":generateAccessToken",
		"credential_source": map[string]any{"file": token, "format": map[string]any{"type": "text"}},
	}
	gotJSON, _ := json.Marshal(file)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("the credentials file is %s; want %s", gotJSON, wantJSON)
	}
	tokenFile(t, dir, token, "https://iam.googleapis.com/"+values["PROVIDER"])
}

// An identity of no single cloud, or one whose variable is unset, signs
// in as nothing and asks the endpoint for nothing.
func TestUnitSignInRefusesAnIdentityItCannotSignInAs(t *testing.T) {
	src, audiences := source(t)
	both := awsIdentity
	both.GCP = gcpIdentity.GCP
	for name, id := range map[string]ciidentity.Identity{
		"no cloud":     {Name: "writer"},
		"two clouds":   both,
		"an unset one": {Name: "writer", AWS: &capabilityprofile.AWSIdentity{Role: "ROLE", Region: "UNSET"}},
	} {
		dir := filepath.Join(t.TempDir(), "x")
		_, err := src.SignIn(t.Context(), dir, id, lookup)
		if !errors.Is(err, ciidentity.ErrSignIn) {
			t.Errorf("%s: SignIn = %v", name, err)
		}
		if _, statErr := os.Stat(dir); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("%s: SignIn created %s", name, dir)
		}
	}
	if _, err := src.SignIn(
		t.Context(),
		filepath.Join(t.TempDir(), "x"),
		ciidentity.Identity{Name: "writer", AWS: &capabilityprofile.AWSIdentity{Role: "ROLE", Region: "UNSET"}},
		lookup,
	); err == nil ||
		!strings.Contains(err.Error(), "UNSET is not set") {
		t.Errorf("an unset variable: %v; want it named", err)
	}
	if len(*audiences) != 0 {
		t.Errorf("the endpoint was asked for %q", *audiences)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []ciidentity.Identity{awsIdentity, gcpIdentity} {
		if _, err := src.SignIn(t.Context(), file, id, lookup); !errors.Is(err, ciidentity.ErrSignIn) {
			t.Errorf("%s: a file in the directory's place: %v", id.Cloud(), err)
		}
		if _, err := src.SignIn(t.Context(), filepath.Join(file, "below"), id, lookup); !errors.Is(err, ciidentity.ErrSignIn) {
			t.Errorf("%s: a directory below a file: %v", id.Cloud(), err)
		}
	}
}

func TestUnitCleanDropsEveryAmbientCloudCredential(t *testing.T) {
	ambient := []string{
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_ROLE_ARN", "AWS_WEB_IDENTITY_TOKEN_FILE",
		"AZURE_CLIENT_ID", "AZURE_CLIENT_SECRET", "AZURE_TENANT_ID", "AZURE_FEDERATED_TOKEN_FILE",
		"GOOGLE_APPLICATION_CREDENTIALS", "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE",
	}
	kept := []string{"PATH=/bin", "HOME=/home/runner", "AWS_REGION=eu-west-1", "AWS_ACCESS_KEY_ID_SUFFIX=x", "NO_EQUALS"}
	in := slices.Clone(kept)
	for _, k := range ambient {
		in = append(in, k+"=ambient")
	}
	got := ciidentity.Clean(in)
	if !slices.Equal(got, kept) {
		t.Errorf("Clean = %q; want %q", got, kept)
	}
	if len(in) != len(kept)+len(ambient) {
		t.Errorf("Clean changed its input to %q", in)
	}
}

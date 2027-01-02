package auth

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

const testCA = "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"

func TestUnitVaultConfigDiscoversTheIssuerTrustingItsCA(t *testing.T) {
	b, err := vaultConfig("https://host.docker.internal:4443", []byte(testCA))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"oidc_discovery_url": "https://host.docker.internal:4443", "bound_issuer": "https://host.docker.internal:4443",
		"oidc_discovery_ca_pem": testCA, "jwt_supported_algs": []any{"RS256", "PS256", "ES256"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("vaultConfig = %v, want %v", got, want)
	}
}

func TestUnitVaultPolicyReadsTheMountsSecretsAlone(t *testing.T) {
	b, err := vaultPolicy("jwt-7")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Policy string `json:"policy"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if want := "path \"secret/data/jwt-7/*\" {\n  capabilities = [\"read\"]\n}\n"; got.Policy != want {
		t.Fatalf("policy %q, want %q", got.Policy, want)
	}
}

func TestUnitAuthenticationConfigurationNamesTheUserBySub(t *testing.T) {
	b, err := authenticationConfiguration("https://host.docker.internal:4443", "host.docker.internal:4443/acme", []byte(testCA))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
		JWT        []struct {
			Issuer struct {
				URL                  string   `json:"url"`
				Audiences            []string `json:"audiences"`
				CertificateAuthority string   `json:"certificateAuthority"`
			} `json:"issuer"`
			ClaimMappings struct {
				Username map[string]string `json:"username"`
			} `json:"claimMappings"`
		} `json:"jwt"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got.APIVersion != "apiserver.config.k8s.io/v1" || got.Kind != "AuthenticationConfiguration" || len(got.JWT) != 1 {
		t.Fatalf("configuration %s", b)
	}
	jwt := got.JWT[0]
	if jwt.Issuer.URL != "https://host.docker.internal:4443" || jwt.Issuer.CertificateAuthority != testCA ||
		!slices.Equal(jwt.Issuer.Audiences, []string{"host.docker.internal:4443/acme"}) ||
		!reflect.DeepEqual(jwt.ClaimMappings.Username, map[string]string{"claim": "sub", "prefix": ""}) {
		t.Fatalf("authenticator %+v", jwt)
	}
}

func TestUnitProposedRunCarriesEveryFederationClaim(t *testing.T) {
	iat := time.Unix(1_800_000_000, 0)
	got := proposedRun("https://issuer.test", "issuer.test/acme", "infra", "legacy", iat)
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	if !slices.Equal(slices.Sorted(slices.Values(keys)), slices.Sorted(slices.Values(federationClaims))) {
		t.Fatalf("claims %v, want %v", keys, federationClaims)
	}
	if got["sub"] != "space:legacy:stack:infra:run_type:PROPOSED:scope:read" || got["spacePath"] != "/acme/legacy" ||
		got["exp"] != iat.Add(time.Hour).Unix() || got["nbf"] != iat.Unix() || got["aud"] != "issuer.test/acme" {
		t.Fatalf("claims %v", got)
	}
}

// TestUnitVaultRoleFixturesDecode checks each committed Vault role is a
// JSON object whose names resolve to the scenario's IDs.
func TestUnitVaultRoleFixturesDecode(t *testing.T) {
	roles, err := fs.Glob(repofiles.FS(t, "."), "test/fixtures/federation/vault/role-*.json")
	if err != nil || len(roles) == 0 {
		t.Fatalf("no role fixtures: %v", err)
	}
	for _, path := range roles {
		b, err := repofiles.Read(t, path)
		if err != nil {
			t.Fatal(err)
		}
		var role map[string]any
		if err := json.Unmarshal(b, &role); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if role["role_type"] != "jwt" || !strings.Contains(string(b), `"{vault.policy}"`) {
			t.Errorf("%s is no jwt role granting the scenario's policy", path)
		}
	}
}

func TestUnitEvidenceKeepsTheDirectoryWhenTheLogReadFails(t *testing.T) {
	out := t.TempDir()
	r := &relyingPartySteps{w: &harness.World{Suite: &harness.Suite{Out: out}, Name: "key rotation"}}
	readErr := errors.New("the Kubernetes API server's logs: the read timed out")
	err := r.writeEvidence(t.Context(), func(context.Context) ([]byte, error) { return nil, readErr })
	if !errors.Is(err, readErr) {
		t.Fatalf("writeEvidence = %v, want the read error", err)
	}
	dir := filepath.Join(out, harness.Slug("key rotation"))
	note, rerr := os.ReadFile(filepath.Join(dir, "kubernetes-api.log.error")) //nolint:forbidigo // a temporary evidence file, not a repository file
	if rerr != nil || !strings.Contains(string(note), "the read timed out") {
		t.Fatalf("error note = %q, %v", note, rerr)
	}
	if _, serr := os.Stat(filepath.Join(dir, "kubernetes-api.log")); !os.IsNotExist(serr) {
		t.Errorf("kubernetes-api.log exists after a failed read: %v", serr)
	}
}

func TestUnitEvidenceWritesTheControlPlaneLog(t *testing.T) {
	out := t.TempDir()
	r := &relyingPartySteps{w: &harness.World{Suite: &harness.Suite{Out: out}, Name: "key rotation"}}
	if err := r.writeEvidence(t.Context(), func(context.Context) ([]byte, error) { return []byte("log"), nil }); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(out, harness.Slug("key rotation"), "kubernetes-api.log")) //nolint:forbidigo // a temporary evidence file, not a repository file
	if err != nil || string(got) != "log" {
		t.Fatalf("kubernetes-api.log = %q, %v", got, err)
	}
}

package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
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
	// The test runs in its package's directory, four levels below test,
	// where harness.RepoRoot, relative to test/acceptance, does not lead.
	roles, err := filepath.Glob(filepath.Join("..", "..", "..", "..", "fixtures", "federation", "vault", "role-*.json"))
	if err != nil || len(roles) == 0 {
		t.Fatalf("no role fixtures: %v", err)
	}
	for _, path := range roles {
		b, err := os.ReadFile(path)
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

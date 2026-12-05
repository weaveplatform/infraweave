package cloudplatform

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

const validInput = `{
  "cloud":{"provider":"demo","identifiers":{"account":"123456"}},
  "cluster":{},
  "platform":{},
  "deployment":{
    "cluster":{"mode":"create","name":"lab-workers"},
    "namespace":{"name":"lab-workers","setup_owned":true},
    "management_credentials_ref":{"name":"controller","id_key":"key-id","secret_key":"key-secret"},
    "pools":[{"mode":"Managed","capacity":2,"resource_name":"lab","credentials_ref":"lab-key"}]
  },
  "setup":{}
}`

func TestUnitReadInputsValidatesPrivateWorkerFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the managed cloud runner requires POSIX private file modes")
	}
	t.Parallel()
	identifiers := map[string]*regexp.Regexp{"account": regexp.MustCompile(`^[0-9]{6}$`)}
	for _, tc := range []struct {
		name, from, to, problem string
		mode                    os.FileMode
		withoutSetup            bool
	}{
		{name: "valid"},
		{name: "valid with existing setup", withoutSetup: true},
		{
			name: "existing setup can share a preexisting Secret", from: `"credentials_ref":"lab-key"}]`,
			to: `"credentials_ref":"lab-key"},{"mode":"Managed","capacity":1,"resource_name":"sibling","credentials_ref":"lab-key"}]`, withoutSetup: true,
		},
		{
			name: "public pool can leave scope unset", from: `"credentials_ref":"lab-key"}]`,
			to: `"credentials_ref":"lab-key"},{"mode":"Public","pool_id":"public-pool","capacity":1,"resource_name":"borrowed","credentials_ref":"public-key","account":null,"space":null}]`, withoutSetup: true,
		},
		{name: "shared file", mode: 0o644, problem: "private (0600)"},
		{name: "too large", from: validInput, to: strings.Repeat(" ", inputLimit+1), problem: "64 KiB"},
		{name: "duplicates", from: `"platform":{}`, to: `"platform":{},"platform":{}`, problem: "JSON object"},
		{name: "extra document", from: validInput, to: validInput + `{}`, problem: "JSON object"},
		{name: "private key", from: `"cluster":{}`, to: `"cluster":{"unsafe":"-----BEGIN EC PRIVATE KEY-----"}`, problem: "private key material"},
		{name: "escaped private key", from: `"cluster":{}`, to: `"cluster":{"unsafe":"\u002d----BEGIN EC PRIVATE KEY-----"}`, problem: "private key material"},
		{name: "different provider", from: `"demo"`, to: `"other"`, problem: "provider must name this cloud"},
		{name: "bad identifier", from: `"123456"`, to: `"wrong"`, problem: ".account is missing or malformed"},
		{name: "absent identifier", from: `"account":"123456"`, problem: "exactly the provider"},
		{name: "reserved cluster", from: `"cluster":{}`, to: `"cluster":{"ownership":null}`, problem: "coordinator variable ownership"},
		{name: "reserved deployment", from: `"deployment":{`, to: `"deployment":{"artifacts":{},`, problem: "coordinator variable artifacts"},
		{name: "reserved platform", from: `"platform":{}`, to: `"platform":{"image":null}`, problem: "coordinator variable image"},
		{name: "old default ingress", from: `"platform":{}`, to: `"platform":{"ingress_cidrs":["0.0.0.0/0"]}`},
		{name: "old restricted ingress", from: `"platform":{}`, to: `"platform":{"ingress_cidrs":["192.0.2.0/24"]}`, problem: "restrictive ingress_cidrs"},
		{name: "missing platform", from: `"platform":{},`, problem: "platform must be an object"},
		{name: "bad cluster mode", from: `"create"`, to: `"adopt"`, problem: "create or existing"},
		{name: "borrowed cluster needs ID", from: `"create"`, to: `"existing"`, problem: "existing_id is required"},
		{name: "managed pool ownership", from: `"mode":"Managed"`, to: `"mode":"Managed","space":null`, problem: "Managed pool may not"},
		{name: "managed pool ID", from: `"mode":"Managed"`, to: `"mode":"Managed","pool_id":"other"`, problem: "Managed pool may not", withoutSetup: true},
		{name: "existing pool missing ID", from: `"mode":"Managed"`, to: `"mode":"Existing"`, problem: "requires pool_id", withoutSetup: true},
		{name: "public pool account", from: `"mode":"Managed"`, to: `"mode":"Public","pool_id":"other","account":"account"`, problem: "Public pool may not", withoutSetup: true},
		{name: "unknown pool mode", from: `"mode":"Managed"`, to: `"mode":"Unknown"`, problem: "pool mode must be", withoutSetup: true},
		{name: "missing pool resource name", from: `"resource_name":"lab",`, problem: "distinct Kubernetes resource names", withoutSetup: true},
		{name: "invalid pool Secret name", from: `"credentials_ref":"lab-key"`, to: `"credentials_ref":"broken/ref"`, problem: "valid Secret name", withoutSetup: true},
		{name: "over capacity", from: `"capacity":2`, to: `"capacity":5`, problem: "capacity exceeds"},
		{name: "capacity must be an integer", from: `"capacity":2`, to: `"capacity":1.5`, problem: "explicit capacity"},
		{name: "setup needs namespace", from: `"setup_owned":true`, to: `"setup_owned":null`, problem: "setup_owned"},
		{
			name: "existing setup needs namespace", from: `"name":"lab-workers","setup_owned":true`, to: `"name":"kube-system","setup_owned":false`,
			problem: "inputs.deployment.namespace", withoutSetup: true,
		},
		{name: "setup needs controller", from: `"management_credentials_ref":{"name":"controller","id_key":"key-id","secret_key":"key-secret"},`, problem: "controller Secret is required"},
		{
			name: "existing setup needs controller", from: `"management_credentials_ref":{"name":"controller","id_key":"key-id","secret_key":"key-secret"},`,
			problem: "controller Secret is required", withoutSetup: true,
		},
		{name: "bad controller fields", from: `"secret_key":"key-secret"`, to: `"secret_key":"key-id"`, problem: "invalid worker controller Secret"},
		{name: "Secret name collision", from: `"credentials_ref":"lab-key"`, to: `"credentials_ref":"controller"`, problem: "distinct and valid Secret names"},
		{
			name: "borrowed pool needs credentials", from: `"credentials_ref":"lab-key"}]`,
			to:      `"credentials_ref":"lab-key"},{"mode":"Public","pool_id":"borrowed","capacity":1,"resource_name":"borrowed","credentials_ref":"borrowed-key"}]`,
			problem: "Existing and Public",
		},
		{
			name: "duplicate pool name", from: `"credentials_ref":"lab-key"}]`,
			to:      `"credentials_ref":"lab-key"},{"mode":"Managed","capacity":1,"resource_name":"lab","credentials_ref":"second-key"}]`,
			problem: "distinct Kubernetes resource names", withoutSetup: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := validInput
			if tc.withoutSetup {
				raw = strings.Replace(raw, ",\n  \"setup\":{}", "", 1)
			}
			if tc.from != "" {
				raw = strings.Replace(raw, tc.from, tc.to, 1)
			}
			mode := tc.mode
			if mode == 0 {
				mode = 0o600
			}
			path := filepath.Join(t.TempDir(), "inputs.json")
			if err := os.WriteFile(path, []byte(raw), mode); err != nil {
				t.Fatal(err)
			}
			in, err := readInputs("demo", path, identifiers, true, 4)
			if tc.problem != "" {
				if !errors.Is(err, ErrInputs) || !strings.Contains(err.Error(), tc.problem) || strings.Contains(err.Error(), path) {
					t.Fatalf("expected a private %q error, got %v", tc.problem, err)
				}
				return
			}
			if err != nil || in.Identifiers["account"] != "123456" || in.Platform == nil || in.ClusterRequest.Name != "lab-workers" || in.Setup == tc.withoutSetup {
				t.Fatalf("valid worker inputs: %+v, %v", in, err)
			}
			in, err = readInputs("demo", path, identifiers, false, 4)
			if err != nil || in.Platform != nil {
				t.Fatalf("non-host inputs must omit platform variables: %+v, %v", in, err)
			}
		})
	}
}

func TestUnitWorkerSetupChecksDelegatedCredentialsBeforeProvisioning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the managed cloud runner requires POSIX private file modes")
	}
	t.Parallel()
	const token = "fixture-pool-token"
	const validCredentials = `{"token":"` + token + `","privateKey":"fixture-pool-key"}`
	identifiers := map[string]*regexp.Regexp{"account": regexp.MustCompile(`^[0-9]{6}$`)}
	for _, tc := range []struct {
		name, contents, problem string
		mode                    os.FileMode
	}{
		{name: "private credentials", contents: validCredentials, mode: 0o600},
		{name: "missing credentials", problem: "unreadable"},
		{name: "shared credentials", contents: validCredentials, mode: 0o644, problem: "private (0600)"},
		{name: "missing key", contents: `{"token":"` + token + `"}`, mode: 0o600, problem: "exactly token and privateKey"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			credentials := filepath.Join(dir, "delegated.json")
			if tc.mode != 0 {
				if err := os.WriteFile(credentials, []byte(tc.contents), tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			document := strings.Replace(validInput, `"credentials_ref":"lab-key"}]`,
				`"credentials_ref":"lab-key"},{"mode":"Existing","pool_id":"existing-pool","capacity":1,"resource_name":"delegated","credentials_ref":"delegated-key"}]`, 1)
			document = strings.Replace(document, `"setup":{}`, fmt.Sprintf(`"setup":{"pool_credentials":{"delegated":%q}}`, credentials), 1)
			path := filepath.Join(dir, "inputs.json")
			if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
				t.Fatal(err)
			}
			in, err := readInputs("demo", path, identifiers, true, 4)
			if tc.problem != "" {
				if !errors.Is(err, ErrInputs) || !strings.Contains(err.Error(), tc.problem) ||
					strings.Contains(err.Error(), credentials) || strings.Contains(err.Error(), token) {
					t.Fatalf("expected a redacted input error naming %q, got %v", tc.problem, err)
				}
				return
			}
			if err != nil || !in.Setup || in.PoolCredentials["delegated"] != credentials || strings.Contains(fmt.Sprint(in), token) {
				t.Fatalf("valid setup did not retain just the credential path: %v", err)
			}
			controller := filepath.Join(dir, "controller.json")
			if err := os.WriteFile(controller, []byte(`{"id":"controller-id","secret":"fixture-controller-secret"}`), 0o600); err != nil {
				t.Fatal(err)
			}
			_, secrets, err := workerSecrets(in, controller)
			if err != nil || len(secrets) != 3 || secrets[2].Name != "delegated-key" || string(secrets[2].Data["token"]) != token {
				t.Fatalf("setup did not bind the delegated credentials: %v", err)
			}
		})
	}
}

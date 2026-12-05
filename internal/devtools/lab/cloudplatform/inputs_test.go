package cloudplatform

import (
	"encoding/json"
	"errors"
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
	}{
		{name: "valid"},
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
		{name: "over capacity", from: `"capacity":2`, to: `"capacity":5`, problem: "capacity exceeds"},
		{name: "capacity must be an integer", from: `"capacity":2`, to: `"capacity":1.5`, problem: "explicit capacity"},
		{name: "setup needs namespace", from: `"setup_owned":true`, to: `"setup_owned":null`, problem: "setup_owned"},
		{name: "borrowed pool needs credentials", from: `"Managed"`, to: `"Public"`, problem: "Existing and Public"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := validInput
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
			if err != nil || in.Identifiers["account"] != "123456" || in.Platform == nil || in.ClusterRequest.Name != "lab-workers" {
				t.Fatalf("valid worker inputs: %+v, %v", in, err)
			}
			in, err = readInputs("demo", path, identifiers, false, 4)
			if err != nil || in.Platform != nil {
				t.Fatalf("non-host inputs must omit platform variables: %+v, %v", in, err)
			}
		})
	}
}

func TestUnitFixtureInputsRequireIndependentPrivateIdentityReferences(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the managed cloud runner requires POSIX private file modes")
	}
	t.Parallel()
	dir := t.TempDir()
	adc := filepath.Join(dir, "adc.json")
	shared := filepath.Join(dir, "shared.json")
	for path, mode := range map[string]os.FileMode{adc: 0o600, shared: 0o644} {
		if err := os.WriteFile(path, []byte("{}"), mode); err != nil {
			t.Fatal(err)
		}
	}
	cli := filepath.Join(dir, "cli")
	if err := os.Mkdir(cli, 0o700); err != nil {
		t.Fatal(err)
	}
	required := map[string]*regexp.Regexp{"region": regexp.MustCompile(`^test-region$`)}
	for _, tc := range []struct {
		name, cloud, region, writer, deleter, problem string
		vars                                          Variables
	}{
		{name: "aws", cloud: "aws", region: "test-region", writer: "writer", deleter: "deleter"},
		{name: "adc", cloud: "google", region: "test-region", writer: adc},
		{name: "cli", cloud: "azure", region: "test-region", writer: cli},
		{name: "shared credentials", cloud: "google", region: "test-region", writer: shared, problem: "distinct google"},
		{name: "directory as adc", cloud: "google", region: "test-region", writer: cli, problem: "distinct google"},
		{name: "file as cli dir", cloud: "azure", region: "test-region", writer: adc, problem: "distinct azure"},
		{name: "relative path", cloud: "azure", region: "test-region", writer: "cli", problem: "distinct azure"},
		{name: "profile command args", cloud: "aws", region: "test-region", writer: "--profile writer", problem: "distinct aws"},
		{name: "same role", cloud: "aws", region: "test-region", writer: "writer", deleter: "writer", problem: "for deleter"},
		{name: "identifier mismatch", cloud: "aws", region: "wrong", writer: "writer", problem: "identifier region"},
		{
			name: "ownership override", cloud: "aws", region: "test-region", writer: "writer",
			problem: "coordinator variable ownership", vars: Variables{"ownership": json.RawMessage("{}")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			identities := []string{"writer"}
			doc := FixtureInputs{
				Identifiers: map[string]string{"region": tc.region},
				Identities:  map[string]string{"writer": tc.writer},
				Variables:   Variables{},
			}
			if tc.deleter != "" {
				identities = append(identities, "deleter")
				doc.Identities["deleter"] = tc.deleter
			}
			if tc.vars != nil {
				doc.Variables = tc.vars
			}
			raw, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			input := filepath.Join(t.TempDir(), "fixture.json")
			if err := os.WriteFile(input, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadFixtureInputs(input, tc.cloud, required, identities)
			if tc.problem != "" {
				if !errors.Is(err, ErrInputs) || !strings.Contains(err.Error(), tc.problem) || strings.Contains(err.Error(), dir) {
					t.Fatalf("expected %q without the private credential path, got %v", tc.problem, err)
				}
				return
			}
			if err != nil || got.Identities["writer"] != tc.writer || got.Identities["deleter"] != tc.deleter {
				t.Fatalf("test identity references were rejected or changed: %v", err)
			}
		})
	}
}

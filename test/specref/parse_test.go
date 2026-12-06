package specref

import (
	"bytes"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestUnitParseIntrospection(t *testing.T) {
	good, err := MarshalIntrospection(FixtureSchema())
	if err != nil {
		t.Fatal(err)
	}
	s, err := ParseIntrospection(good)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Queries()) == 0 || len(s.Mutations()) == 0 || s.Type("Stack") == nil {
		t.Fatal("index not built")
	}
	again, err := MarshalIntrospection(s)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(good, again) {
		t.Error("marshal is not stable across a round trip")
	}
	tests := map[string]struct {
		in   string
		want error
	}{
		"not json":  {"{", nil},
		"errors":    {`{"errors":[{"message":"no"}]}`, ErrIntrospection},
		"no schema": {`{"data":{}}`, ErrNoSchema},
		"missing query": {
			`{"data":{"__schema":{"queryType":{"name":"Query"},"types":[]}}}`,
			ErrUnknownRootType,
		},
	}
	for name, tt := range tests {
		_, err := ParseIntrospection([]byte(tt.in))
		if err == nil || tt.want != nil && !errors.Is(err, tt.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tt.want)
		}
	}
	empty := &Schema{}
	if empty.Queries() != nil || empty.Mutations() != nil {
		t.Error("schema without roots should have no root fields")
	}
}

func TestUnitTypeRef(t *testing.T) {
	ty := nn(list(nn(obj("Stack"))))
	if !ty.NonNull() || !ty.IsList() || ty.Named().Name != "Stack" ||
		ty.Elem().Kind != KindNonNull {
		t.Errorf("helpers wrong for %s", ty)
	}
	if got := ty.String(); got != "[Stack!]!" {
		t.Errorf("String = %s", got)
	}
	if plain := obj("Run"); plain.IsList() || plain.Elem().Name != "Run" {
		t.Error("non-list Elem should return itself")
	}
}

func TestUnitNames(t *testing.T) {
	Words := map[string][]string{
		"githubEnterpriseIntegration": {"github", "Enterprise", "Integration"},
		"VCSIntegration":              {"VCS", "Integration"},
		"repoID":                      {"repo", "ID"},
		"stack":                       {"stack"},
		"run2Fast":                    {"run2", "Fast"},
		"outgoingIPv6CIDRs":           {"outgoing", "IPv6", "CIDRs"},
		"stackIDs":                    {"stack", "IDs"},
		"APIsList":                    {"APIs", "List"},
		"HTTPServer":                  {"HTTP", "Server"},
		"IPsec":                       {"I", "Psec"},
		"VCSvalue":                    {"VC", "Svalue"},
	}
	for in, want := range Words {
		if diff := cmp.Diff(want, wordsOf(in)); diff != "" {
			t.Errorf("Words(%s) (-want +got):\n%s", in, diff)
		}
	}
	for in, want := range map[string]string{"VCSAgentPool": "vcs-agent-pool", "stackScheduledRun": "stack-scheduled-run", "oidc": "oidc"} {
		if got := kebab(in); got != want {
			t.Errorf("kebab(%s) = %s", in, got)
		}
	}
	irregular := map[string]string{"oidc": "oidc"}
	for in, want := range map[string]string{"stack": "stacks", "policy": "policies", "key": "keys", "class": "classes", "box": "boxes", "branch": "branches", "oidc": "oidc", "workerPool": "workerPools"} {
		if got := plural(in, irregular); got != want {
			t.Errorf("plural(%s) = %s, want %s", in, got, want)
		}
	}
	if !hasWordPrefix("stackScheduledRun", "stack") || hasWordPrefix("stacks", "stack") ||
		hasWordPrefix("stack", "stack") ||
		hasWordPrefix("run", "stack") {
		t.Error("hasWordPrefix")
	}
	for in, want := range map[string][2]string{"contextCreateV2": {"contextCreate", "V2"}, "policyCreatev2": {"policyCreate", "v2"}, "stack": {"stack", ""}, "V2": {"V2", ""}} {
		base, v := stripVersion(in)
		if base != want[0] || v != want[1] {
			t.Errorf("stripVersion(%s) = %s %s", in, base, v)
		}
	}
	if snakeToCamel("worker_pool_id") != "workerPoolId" || camel(nil) != "" ||
		lowerFirst("") != "" ||
		UpperFirst("") != "" ||
		lowerFirst("VCS") != "vcs" {
		t.Error("case helpers")
	}
	if versionRank("thingV12") != 12 || versionRank("thing") != 1 {
		t.Error("versionRank")
	}
}

// wordsOf keeps the test table readable next to the Words function.
func wordsOf(s string) []string { return Words(s) }

func TestUnitParseMapping(t *testing.T) {
	m, err := ParseMapping(nil)
	if err != nil || m.RPCBudget != 0 {
		t.Fatalf("empty mapping: %v %+v", err, m)
	}
	for name, in := range map[string]string{
		"unknown key":      "rpcBudgte: 3",
		"no method":        "operations: {x: {path: /x}}",
		"no path":          "operations: {x: {method: GET}}",
		"exclusion reason": "exclude: {x: ''}",
		"wrong type":       "rpcBudget: lots",
	} {
		if _, err := ParseMapping([]byte(in)); !errors.Is(err, ErrMappingInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

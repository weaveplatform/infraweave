package gcp_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// iamListing is the permission each IAM listing gcloud issues needs.
var iamListing = map[string]string{
	"workload-identity-pools": "iam.workloadIdentityPools.list",
	"service-accounts":        "iam.serviceAccounts.list",
	"roles":                   "iam.roles.list",
}

// A cleanup readback runs Owned as the managed cloud worker runs' CI
// identity, so every IAM listing Owned issues in the lab project must be
// one that identity's readback role grants there, and the role grants
// nothing else.
func TestUnitTheOwnedReadbackIAMListingsAreGrantedToTheWorkerRuns(t *testing.T) {
	t.Parallel()
	p, rec := adapter(t, rules(say("search-all-resources", []any{}), empty()...)...)
	if _, err := p.Owned(t.Context(), ids, ownerA); err != nil {
		t.Fatal(err)
	}
	listing := regexp.MustCompile(`^gcloud iam ([a-z-]+) list .*--project ` + project + `\b`)
	var issued []string
	for _, c := range rec.Commands() {
		if m := listing.FindStringSubmatch(c); m != nil {
			perm, ok := iamListing[m[1]]
			if !ok {
				t.Fatalf("Owned issues %q, whose permission this test does not name", c)
			}
			issued = append(issued, perm)
		}
	}
	slices.Sort(issued)
	issued = slices.Compact(issued)
	declared := slices.Sorted(slices.Values(gcp.ReadbackIAMPermissions()))
	if len(issued) == 0 || !slices.Equal(issued, declared) {
		t.Errorf("Owned's IAM listings in the lab project need %v, and the readback declares %v", issued, declared)
	}

	raw, err := repofiles.Read(t, workersIdentity)
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	role := regexp.MustCompile(`(?s)resource "google_project_iam_custom_role" "readback" \{\n(.*?)\n\}\n`).FindStringSubmatch(src)
	if role == nil {
		t.Fatalf("%s declares no readback custom role", workersIdentity)
	}
	granted := map[string]bool{}
	for _, m := range regexp.MustCompile(`"([a-z]+\.[A-Za-z.]+)"`).FindAllStringSubmatch(role[1], -1) {
		granted[m[1]] = true
	}
	for _, perm := range declared {
		if !granted[perm] {
			t.Errorf("the readback role does not grant %s", perm)
		}
	}
	for perm := range granted {
		if !slices.Contains(declared, perm) {
			t.Errorf("the readback role grants %s, which no readback listing needs", perm)
		}
	}
	binding := regexp.MustCompile(`(?s)resource "google_project_iam_member" "readback" \{\n(.*?)\n\}\n`).FindStringSubmatch(src)
	if binding == nil {
		t.Fatalf("%s binds no readback role", workersIdentity)
	}
	for _, want := range []*regexp.Regexp{
		regexp.MustCompile(`(?m)^\s*project\s*=\s*var\.project_id$`),
		regexp.MustCompile(`(?m)^\s*role\s*=\s*google_project_iam_custom_role\.readback\.id$`),
		regexp.MustCompile(`(?m)^\s*member\s*=\s*google_service_account\.ci\.member$`),
	} {
		if !want.MatchString(binding[1]) {
			t.Errorf("the readback binding does not match %s", want)
		}
	}
}

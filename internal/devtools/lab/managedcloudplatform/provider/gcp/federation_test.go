package gcp_test

import (
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	fedProject = "iw-lab-test-federation"
	fedNumber  = "210987654321"
)

// federated are the identifiers of a main project and its federation
// project.
var federated = func() provider.Identifiers {
	ids := maps.Clone(zoned)
	ids[gcp.FederationProjectIDKey], ids[gcp.FederationProjectNumberKey] = fedProject, fedNumber
	return ids
}()

// inFed answers a command run in the federation project; it goes before
// the main project's rule of the same command, which would answer it too.
func inFed(match string, body any) providertest.Rule {
	r := say(match, body)
	r.Match = append(r.Match, "projects/"+fedProject)
	return r
}

func inFedProject(match string, body any) providertest.Rule {
	r := say(match, body)
	r.Match = append(r.Match, "--project "+fedProject)
	return r
}

func fedEmail(owner, key string) string {
	return "iwfed-" + short(owner) + "-" + key + "@" + fedProject + ".iam.gserviceaccount.com"
}

func fedPool(id string) string {
	return "projects/" + fedProject + "/locations/global/workloadIdentityPools/" + id
}

// twoProjects answers the listings of a main project that holds owner A's
// cluster and a federation project that holds owner A's relying parties,
// beside a pool and an account of owner B, whom no label names, and a
// pool of no owner.
func twoProjects() []providertest.Rule {
	pool := func(id string) map[string]string {
		return map[string]string{"name": "projects/" + fedNumber + "/locations/global/workloadIdentityPools/" + id, "state": "ACTIVE"}
	}
	return slices.Concat([]providertest.Rule{
		inFed("search-all-resources", []any{
			assetOf("storage.googleapis.com", "Bucket", ownerA+"-fed-token-impersonated", ownerA),
		}),
		say("search-all-resources", []any{clusterAsset(ownerA)}),
		inFedProject("workload-identity-pools list", []map[string]string{
			pool("iwfed-" + short(ownerA)), pool("iwfed-" + short(ownerB)), pool("iwfed-0123456789"),
		}),
		inFedProject("service-accounts list", []map[string]string{
			{"email": fedEmail(ownerA, "token"), "displayName": "infraweave federation token " + ownerA},
			{"email": fedEmail(ownerB, "token"), "displayName": "infraweave federation token " + ownerB},
		}),
	}, empty())
}

func TestUnitLabResourcesSearchesTheFederationProjectToo(t *testing.T) {
	t.Parallel()
	p, rec := adapter(t, twoProjects()...)
	listed, err := p.LabResources(t.Context(), federated)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range listed {
		got[r.Kind+" "+r.ID] = r.Owner
	}
	want := map[string]string{
		"container:cluster //container.googleapis.com/projects/" + project + "/locations/" + where + "/clusters/" + ownerA: ownerA,
		"bucket //storage.googleapis.com/" + ownerA + "-fed-token-impersonated":                                            ownerA,
		"workload-identity-pool " + fedPool("iwfed-"+short(ownerA)):                                                        ownerA,
		"workload-identity-pool " + fedPool("iwfed-"+short(ownerB)):                                                        "",
		"workload-identity-pool " + fedPool("iwfed-0123456789"):                                                            "",
		"service-account projects/" + fedProject + "/serviceAccounts/" + fedEmail(ownerA, "token"):                         ownerA,
	}
	if !maps.Equal(got, want) {
		t.Errorf("LabResources = %v\nwant %v", got, want)
	}
	// The federation project is searched by labels and listed for its pools
	// and accounts alone.
	var inFederation []string
	for _, c := range rec.Commands() {
		if strings.Contains(c, fedProject) {
			inFederation = append(inFederation, strings.Fields(c)[1]+" "+strings.Fields(c)[2])
		}
	}
	if !slices.Equal(inFederation, []string{"asset search-all-resources", "iam workload-identity-pools", "iam service-accounts"}) {
		t.Errorf("the federation project's commands are %q", inFederation)
	}
	// Without a federation project the main project alone is read.
	p, rec = adapter(t, twoProjects()...)
	if _, err := p.LabResources(t.Context(), zoned); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(rec.Commands(), func(c string) bool { return strings.Contains(c, fedProject) }) {
		t.Errorf("identifiers without a federation project read it: %q", rec.Commands())
	}
}

func TestUnitOwnedReadsBackTheFederationProject(t *testing.T) {
	t.Parallel()
	p, rec := adapter(t, twoProjects()...)
	got, err := p.Owned(t.Context(), federated, ownerA)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, r := range got {
		kinds[r.Kind]++
		if r.Owner != ownerA {
			t.Errorf("Owned lists %+v", r)
		}
	}
	if want := map[string]int{"container:cluster": 1, "bucket": 1, "workload-identity-pool": 1, "service-account": 1}; !maps.Equal(kinds, want) {
		t.Errorf("Owned = %+v", got)
	}
	if !slices.Contains(rec.Commands(), "gcloud asset search-all-resources --scope=projects/"+fedProject+
		" --query=labels.io_infraweave_lab_owner="+ownerA+" --format=json") {
		t.Errorf("Owned did not search the federation project: %q", rec.Commands())
	}
}

func TestUnitDeleteRemovesOnlyTheOwnersFederationKindsInTheFederationProject(t *testing.T) {
	t.Parallel()
	tail := " --project " + fedProject + " --quiet"
	t.Run("the owner's pool and account are deleted there", func(t *testing.T) {
		t.Parallel()
		p, rec := adapter(t,
			inFedProject("service-accounts list", []map[string]string{
				{"email": fedEmail(ownerA, "token"), "displayName": "infraweave federation token " + ownerA},
			}),
			providertest.Rule{CLI: "gcloud", Match: []string{" delete "}},
		)
		for _, r := range []provider.Resource{
			{Kind: "workload-identity-pool", ID: fedPool("iwfed-" + short(ownerA)), Owner: ownerA},
			{Kind: "service-account", ID: "projects/" + fedProject + "/serviceAccounts/" + fedEmail(ownerA, "token"), Owner: ownerA},
		} {
			if err := p.Delete(t.Context(), federated, r); err != nil {
				t.Errorf("Delete(%s) = %v", r.ID, err)
			}
		}
		want := []string{
			"gcloud iam workload-identity-pools delete iwfed-" + short(ownerA) + " --location global" + tail,
			"gcloud iam service-accounts list --project " + fedProject + " --format=json",
			"gcloud iam service-accounts delete " + fedEmail(ownerA, "token") + tail,
		}
		if !slices.Equal(rec.Commands(), want) {
			t.Errorf("the commands:\n%s\nwant:\n%s", strings.Join(rec.Commands(), "\n"), strings.Join(want, "\n"))
		}
	})
	t.Run("anything else there is refused before any command", func(t *testing.T) {
		t.Parallel()
		for name, c := range map[string]struct {
			ids provider.Identifiers
			r   provider.Resource
		}{
			"another owner's pool": {federated, provider.Resource{Kind: "workload-identity-pool", ID: fedPool("iwfed-" + short(ownerB)), Owner: ownerA}},
			"a pool of no owner":   {federated, provider.Resource{Kind: "workload-identity-pool", ID: fedPool("iwfed-" + short(ownerA))}},
			"a pool when the identifiers name no federation project": {
				zoned, provider.Resource{Kind: "workload-identity-pool", ID: fedPool("iwfed-" + short(ownerA)), Owner: ownerA},
			},
			"an account of another project's e-mail": {
				federated, provider.Resource{Kind: "service-account", ID: "projects/" + fedProject + "/serviceAccounts/" + "iwfed-x-token@" + project + ".iam.gserviceaccount.com", Owner: ownerA},
			},
			"a network there": {
				federated, provider.Resource{Kind: "compute:network", ID: "projects/" + fedProject + "/global/networks/iw-workers-" + short(ownerA), Owner: ownerA},
			},
			"a custom role there": {
				federated, provider.Resource{Kind: "custom-role", ID: "projects/" + fedProject + "/roles/infraweavePlatform_" + short(ownerA)[:8], Owner: ownerA},
			},
		} {
			p, rec := adapter(t)
			if err := p.Delete(t.Context(), c.ids, c.r); !errors.Is(err, gcp.ErrRefused) || len(rec.Commands()) != 0 {
				t.Errorf("%s: Delete = %v after %q, want ErrRefused and no command", name, err, rec.Commands())
			}
		}
	})
	t.Run("an account there without the owner's mark is refused", func(t *testing.T) {
		t.Parallel()
		p, rec := adapter(t, inFedProject("service-accounts list", []map[string]string{
			{"email": fedEmail(ownerA, "token"), "displayName": "infraweave federation token " + ownerB},
		}))
		r := provider.Resource{Kind: "service-account", ID: "projects/" + fedProject + "/serviceAccounts/" + fedEmail(ownerA, "token"), Owner: ownerA}
		if err := p.Delete(t.Context(), federated, r); !errors.Is(err, gcp.ErrRefused) || len(rec.Commands()) != 1 {
			t.Errorf("Delete = %v after %q, want ErrRefused after the listing alone", err, rec.Commands())
		}
	})
}

func TestUnitPresentReadsTheFederationKindsInTheFederationProject(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		r    provider.Resource
		want string
	}{
		{
			provider.Resource{Kind: "workload-identity-pool", ID: fedPool("iwfed-0123456789")},
			"gcloud iam workload-identity-pools describe iwfed-0123456789 --location global --project " + fedProject + " --format=json",
		},
		{
			provider.Resource{Kind: "service-account", ID: "projects/" + fedProject + "/serviceAccounts/" + fedEmail(ownerA, "worker")},
			"gcloud iam service-accounts list --project " + fedProject + " --format=json",
		},
	} {
		p, rec := adapter(t,
			say("describe", map[string]string{"state": "ACTIVE"}),
			say("service-accounts list", []map[string]string{{"email": fedEmail(ownerA, "worker")}}),
		)
		if here, err := p.Present(t.Context(), federated, c.r); err != nil || !here {
			t.Errorf("Present(%s) = %t, %v", c.r.ID, here, err)
		}
		if !slices.Equal(rec.Commands(), []string{c.want}) {
			t.Errorf("Present ran %q, want %q", rec.Commands(), c.want)
		}
		p, _ = adapter(t)
		if _, err := p.Present(t.Context(), zoned, c.r); !errors.Is(err, gcp.ErrMalformed) {
			t.Errorf("Present(%s) without a federation project = %v, want ErrMalformed", c.r.ID, err)
		}
	}
}

func TestUnitTheFederationProjectIsNamedWithItsNumberAndApartFromTheLabProject(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(provider.Identifiers){
		"an ID without its number": func(ids provider.Identifiers) { delete(ids, gcp.FederationProjectNumberKey) },
		"a number without its ID":  func(ids provider.Identifiers) { delete(ids, gcp.FederationProjectIDKey) },
		"the main project":         func(ids provider.Identifiers) { ids[gcp.FederationProjectIDKey] = project },
		"a malformed ID":           func(ids provider.Identifiers) { ids[gcp.FederationProjectIDKey] = "--evil" },
	} {
		ids := maps.Clone(federated)
		edit(ids)
		p, rec := adapter(t)
		if _, err := p.LabResources(t.Context(), ids); !errors.Is(err, provider.ErrIdentifiers) || len(rec.Commands()) != 0 {
			t.Errorf("%s: LabResources = %v after %q, want ErrIdentifiers and no command", name, err, rec.Commands())
		}
	}
}

// fedRole are the permissions the reaper's custom role in the federation
// project grants, and the project its binding names.
func fedRole(t *testing.T) (granted map[string]bool, bindings []string) {
	t.Helper()
	raw, err := repofiles.Read(t, reaperRole)
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	block := regexp.MustCompile(`(?s)resource "google_project_iam_custom_role" "federation" \{\n(.*?)\n\}\n`).FindStringSubmatch(src)
	if block == nil {
		t.Fatal("the reaper root declares no custom role in the federation project")
	}
	granted = map[string]bool{}
	for _, m := range regexp.MustCompile(`"([a-z]+\.[A-Za-z.]+)"`).FindAllStringSubmatch(block[1], -1) {
		granted[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`(?s)resource "google_project_iam_member" "(federation[a-z_]*)" \{\n(.*?)\n\}\n`).FindAllStringSubmatch(src, -1) {
		project := regexp.MustCompile(`(?m)^\s*project\s*=\s*(\S+)$`).FindStringSubmatch(m[2])
		role := regexp.MustCompile(`(?m)^\s*role\s*=\s*(\S+)$`).FindStringSubmatch(m[2])
		if project == nil || role == nil {
			t.Fatalf("google_project_iam_member.%s names no project or role", m[1])
		}
		bindings = append(bindings, role[1]+" on "+project[1])
	}
	return granted, bindings
}

func TestUnitTheReaperRoleCoversTheFederationProject(t *testing.T) {
	t.Parallel()
	granted, bindings := fedRole(t)
	perms := gcp.RemoverPermissions()
	for _, kind := range gcp.FederationKinds() {
		for _, perm := range perms[kind] {
			if !granted[perm] {
				t.Errorf("%s needs %s in the federation project, which the reaper's role there does not grant", kind, perm)
			}
		}
	}
	for _, perm := range []string{"iam.workloadIdentityPools.list", "iam.serviceAccounts.list"} {
		if !granted[perm] {
			t.Errorf("LabResources needs %s in the federation project", perm)
		}
	}
	for perm := range granted {
		if !strings.HasPrefix(perm, "iam.workloadIdentityPool") && !strings.HasPrefix(perm, "iam.serviceAccounts.") && !strings.HasPrefix(perm, "storage.") ||
			strings.Contains(perm, "setIamPolicy") || strings.Contains(perm, "create") || strings.Contains(perm, "update") {
			t.Errorf("the reaper's role in the federation project grants %s, of no federation kind's delete or listing", perm)
		}
	}
	want := []string{
		`"roles/cloudasset.viewer" on var.federation_project_id`,
		"google_project_iam_custom_role.federation.id on var.federation_project_id",
	}
	if slices.Sort(bindings); !slices.Equal(bindings, want) {
		t.Errorf("the reaper's bindings in the federation project are %q, want %q", bindings, want)
	}
}

func TestUnitLabResourcesReportsWhatItCannotReadInTheFederationProject(t *testing.T) {
	t.Parallel()
	for _, fail := range []string{"search-all-resources", "workload-identity-pools list", "service-accounts list"} {
		failing := deny(fail, "PERMISSION_DENIED")
		failing.Match = append(failing.Match, fedProject)
		p, _ := adapter(t, slices.Concat([]providertest.Rule{failing}, twoProjects())...)
		if _, err := p.LabResources(t.Context(), federated); !errors.Is(err, provider.ErrUnavailable) {
			t.Errorf("LabResources with the federation project's %s refused = %v, want ErrUnavailable", fail, err)
		}
	}
}

// goneOrUnreadable is IAM's answer to a describe of a service account
// that was deleted, which is also its answer for one the caller may not
// read.
const goneOrUnreadable = "ERROR: (gcloud.iam.service-accounts.describe) PERMISSION_DENIED: Permission 'iam.serviceAccounts.get' " +
	"denied on resource (or it may not exist)."

// A describe of a deleted service account is answered as a refusal, so a
// readback that described it could never read the account absent. The
// project's listing names every account there is.
func TestUnitADeletedServiceAccountReadsAbsentFromTheProjectsListing(t *testing.T) {
	t.Parallel()
	gone := provider.Resource{Kind: "service-account", ID: "projects/" + fedProject + "/serviceAccounts/" + fedEmail(ownerA, "token"), Owner: ownerA}
	listing := "gcloud iam service-accounts list --project " + fedProject + " --format=json"
	others := []map[string]string{{"email": fedEmail(ownerB, "token"), "displayName": "infraweave federation token " + ownerB}}

	p, rec := adapter(t, inFedProject("service-accounts list", others), deny("service-accounts describe", goneOrUnreadable))
	if here, err := p.Present(t.Context(), federated, gone); err != nil || here {
		t.Errorf("Present on a deleted account = %t, %v; want absent", here, err)
	}
	if err := p.Delete(t.Context(), federated, gone); err != nil {
		t.Errorf("Delete of a deleted account = %v; want it done", err)
	}
	if want := []string{listing, listing}; !slices.Equal(rec.Commands(), want) {
		t.Errorf("the commands:\n%s\nwant:\n%s", strings.Join(rec.Commands(), "\n"), strings.Join(want, "\n"))
	}

	held := append([]map[string]string{{"email": fedEmail(ownerA, "token"), "displayName": "infraweave federation token " + ownerA}}, others...)
	p, _ = adapter(t, inFedProject("service-accounts list", held))
	if here, err := p.Present(t.Context(), federated, gone); err != nil || !here {
		t.Errorf("Present on a listed account = %t, %v; want present", here, err)
	}

	p, _ = adapter(t, deny("service-accounts list", "PERMISSION_DENIED: Permission 'iam.serviceAccounts.list' denied"))
	if _, err := p.Present(t.Context(), federated, gone); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Present when the listing is refused = %v; want ErrUnavailable, never absent", err)
	}
	if err := p.Delete(t.Context(), federated, gone); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Delete when the listing is refused = %v; want ErrUnavailable", err)
	}
}

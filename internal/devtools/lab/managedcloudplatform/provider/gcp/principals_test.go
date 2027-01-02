package gcp_test

import (
	"context"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/oklog/ulid/v2"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// sweepCutoff is the cutoff of a sweep at noon with a twelve-hour age
// bound.
var sweepCutoff = time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)

// integrationEmail is the e-mail of the integration account of a stack
// created at created, as the product names it.
func integrationEmail(created time.Time) string {
	id := ulid.MustNew(ulid.Timestamp(created), strings.NewReader(strings.Repeat("\x5a", 16)))
	return "iw-" + strings.ToLower(id.String()) + "@" + project + ".iam.gserviceaccount.com"
}

func accountID(email string) string { return "projects/" + project + "/serviceAccounts/" + email }

func TestUnitTheReaperDeletesLeftIntegrationServiceAccounts(t *testing.T) {
	t.Parallel()
	left := integrationEmail(sweepCutoff.Add(-time.Hour))
	recent := integrationEmail(sweepCutoff.Add(time.Minute))
	workers := "iw-workers-0123456789@" + project + ".iam.gserviceaccount.com"
	platform := "iw-platform-01234567@" + project + ".iam.gserviceaccount.com"
	reaper := "infraweave-lab-reaper@" + project + ".iam.gserviceaccount.com"
	deleted, readbacks := false, 0
	rec := providertest.NewRecorded(t)
	p := gcp.New(provider.CLI{Commands: &scripted{rec: rec, next: func(args string) []providertest.Rule {
		// IAM lists a deleted account for a while after the delete.
		switch {
		case !strings.Contains(args, "service-accounts list"):
			deleted = true
			return []providertest.Rule{{CLI: "gcloud", Match: []string{"service-accounts delete"}}}
		case deleted:
			if readbacks++; readbacks >= 3 {
				return []providertest.Rule{say("service-accounts list", []map[string]string{
					{"email": recent}, {"email": workers}, {"email": platform}, {"email": reaper},
				})}
			}
		}
		return []providertest.Rule{say("service-accounts list", []map[string]string{
			{"email": left}, {"email": recent}, {"email": workers}, {"email": platform}, {"email": reaper},
		})}
	}}})
	p.PollInterval = time.Millisecond
	listed, err := p.Principals(t.Context(), zoned, sweepCutoff)
	if err != nil {
		t.Fatal(err)
	}
	keep := map[string]string{}
	for _, pr := range listed {
		if pr.Kind != gcp.IntegrationAccountKind {
			t.Errorf("%s is listed as %s", pr.ID, pr.Kind)
		}
		keep[pr.ID] = pr.Keep
	}
	want := map[string]string{
		accountID(left): "", accountID(recent): provider.KeepRecent,
		accountID(workers): provider.KeepName, accountID(platform): provider.KeepName, accountID(reaper): provider.KeepName,
	}
	if !maps.Equal(keep, want) {
		t.Fatalf("the filter decides %v, want %v", keep, want)
	}
	listing := len(rec.Commands())
	for _, pr := range listed {
		if pr.Keep != "" {
			continue
		}
		if !pr.CreatedAt.Equal(sweepCutoff.Add(-time.Hour)) || pr.Name != strings.TrimSuffix(left, "@"+project+".iam.gserviceaccount.com") {
			t.Errorf("the admitted account is %+v", pr)
		}
		if err := p.DeletePrincipal(t.Context(), zoned, pr, sweepCutoff); err != nil {
			t.Fatalf("DeletePrincipal = %v", err)
		}
	}
	readback := "gcloud iam service-accounts list --project " + project + " --format=json"
	wantCommands := []string{
		"gcloud iam service-accounts delete " + left + " --project " + project + " --quiet",
		readback, readback, readback,
	}
	if got := rec.Commands()[listing:]; !slices.Equal(got, wantCommands) {
		t.Errorf("the sweep's commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(wantCommands, "\n"))
	}
}

func TestUnitTheReaperKeepsEveryOtherServiceAccount(t *testing.T) {
	t.Parallel()
	old := sweepCutoff.Add(-time.Hour)
	for _, pr := range []provider.Principal{
		{Kind: gcp.IntegrationAccountKind, ID: accountID(integrationEmail(sweepCutoff.Add(time.Second)))},
		{Kind: gcp.IntegrationAccountKind, ID: accountID("iw-workers-0123456789@" + project + ".iam.gserviceaccount.com")},
		{Kind: gcp.IntegrationAccountKind, ID: accountID(strings.ToUpper(strings.TrimSuffix(integrationEmail(old), "@"+project+".iam.gserviceaccount.com")) + "@" + project + ".iam.gserviceaccount.com")},
		{Kind: gcp.IntegrationAccountKind, ID: accountID("iw-zzzzzzzzzzzzzzzzzzzzzzzzzz@" + project + ".iam.gserviceaccount.com")},
		{Kind: gcp.IntegrationAccountKind, ID: accountID("iw-8zzzzzzzzzzzzzzzzzzzzzzzzz@" + project + ".iam.gserviceaccount.com")},
		{Kind: gcp.IntegrationAccountKind, ID: "projects/another-project/serviceAccounts/" + strings.ReplaceAll(integrationEmail(old), project, "another-project")},
		{Kind: gcp.IntegrationAccountKind, ID: accountID(strings.ReplaceAll(integrationEmail(old), project, "another-project"))},
		{Kind: gcp.IntegrationAccountKind, ID: accountID("not-an-email")},
		{Kind: "service-account", ID: accountID(integrationEmail(old))},
	} {
		p, rec := adapter(t)
		if err := p.DeletePrincipal(t.Context(), zoned, pr, sweepCutoff); !errors.Is(err, gcp.ErrRefused) || len(rec.Commands()) != 0 {
			t.Errorf("DeletePrincipal(%+v) = %v after %q, want ErrRefused and no command", pr, err, rec.Commands())
		}
	}
	p, _ := adapter(t)
	if _, err := p.Principals(t.Context(), provider.Identifiers{}, sweepCutoff); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("Principals without identifiers = %v, want ErrIdentifiers", err)
	}
	if err := p.DeletePrincipal(t.Context(), provider.Identifiers{}, provider.Principal{}, sweepCutoff); !errors.Is(err, provider.ErrIdentifiers) {
		t.Errorf("DeletePrincipal without identifiers = %v, want ErrIdentifiers", err)
	}
}

func TestUnitTheIntegrationAccountSweepReportsWhatItCannotRead(t *testing.T) {
	t.Parallel()
	p, _ := adapter(t, deny("service-accounts list", "PERMISSION_DENIED"))
	if got, err := p.Principals(t.Context(), zoned, sweepCutoff); !errors.Is(err, provider.ErrUnavailable) || got != nil {
		t.Errorf("Principals = %+v, %v; want nil and ErrUnavailable", got, err)
	}
	pr := provider.Principal{Kind: gcp.IntegrationAccountKind, ID: accountID(integrationEmail(sweepCutoff.Add(-time.Hour)))}
	p, _ = adapter(t, deny("service-accounts delete", "PERMISSION_DENIED"))
	if err := p.DeletePrincipal(t.Context(), zoned, pr, sweepCutoff); err == nil {
		t.Error("DeletePrincipal with a refused delete passed")
	}
	p, _ = adapter(t,
		providertest.Rule{CLI: "gcloud", Match: []string{"service-accounts delete"}},
		say("service-accounts list", []map[string]string{{"email": strings.TrimPrefix(pr.ID, accountID(""))}}),
	)
	p.PollInterval = time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if err := p.DeletePrincipal(ctx, zoned, pr, sweepCutoff); !errors.Is(err, gcp.ErrNotDeleted) {
		t.Errorf("DeletePrincipal of an account that stays = %v, want ErrNotDeleted", err)
	}
	p, _ = adapter(t, deny("service-accounts delete", "NOT_FOUND"), say("service-accounts list", []any{}))
	if err := p.DeletePrincipal(t.Context(), zoned, pr, sweepCutoff); err != nil {
		t.Errorf("DeletePrincipal of an account already gone = %v", err)
	}
}

// The account ID is the product's own: integration.GCPAccountID names every
// stack's integration account iw- and its ULID in lower case.
func TestUnitTheIntegrationAccountIDIsTheProducts(t *testing.T) {
	t.Parallel()
	raw, err := repofiles.Read(t, "internal/cloud/core/integration/gcp.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`GCPAccountPrefix  = "iw-"`, `return GCPAccountPrefix + strings.ToLower(stack.String())`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("integration no longer holds %s", want)
		}
	}
}

func TestUnitTheReaperRoleCoversTheIntegrationAccountSweep(t *testing.T) {
	t.Parallel()
	raw, err := repofiles.Read(t, reaperRole)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.ReplaceAll(string(raw), "\r\n", "\n")
	start := strings.Index(body, `resource "google_project_iam_custom_role" "reaper"`)
	end := strings.Index(body[max(start, 0):], "\n}\n")
	if start < 0 || end < 0 {
		t.Fatal("the reaper's custom role was not found")
	}
	role := body[start : start+end]
	for _, perm := range gcp.IntegrationPermissions() {
		if !strings.Contains(role, `"`+perm+`"`) {
			t.Errorf("the integration account sweep needs %s, which the reaper's test project role does not grant", perm)
		}
	}
	if !strings.Contains(body[start:], "project = var.project_id\n  role    = google_project_iam_custom_role.reaper.id") {
		t.Error("the reaper's custom role is not granted on the test project")
	}
}

// intProject is the lab's integration project, where the runs' servers
// create stacks' integration accounts.
const intProject = "iw-lab-test-integrations"

// integrated are the identifiers of a main project and its integration
// project.
var integrated = func() provider.Identifiers {
	ids := maps.Clone(zoned)
	ids[gcp.IntegrationProjectIDKey] = intProject
	return ids
}()

// inIntProject answers a command run in the integration project; it goes
// before the main project's rule of the same command, which would answer
// it too.
func inIntProject(match string, body any) providertest.Rule {
	r := say(match, body)
	r.Match = append(r.Match, "--project "+intProject)
	return r
}

func intEmail(created time.Time) string {
	return strings.Replace(integrationEmail(created), "@"+project+".", "@"+intProject+".", 1)
}

func intAccountID(email string) string { return "projects/" + intProject + "/serviceAccounts/" + email }

func TestUnitTheReaperDeletesADeadRunsIntegrationAccountInTheIntegrationProject(t *testing.T) {
	t.Parallel()
	dead := intEmail(sweepCutoff.Add(-time.Hour))
	live := intEmail(sweepCutoff.Add(time.Minute))
	other := "infraweave-lab-other@" + intProject + ".iam.gserviceaccount.com"
	deleted := false
	rec := providertest.NewRecorded(t)
	p := gcp.New(provider.CLI{Commands: &scripted{rec: rec, next: func(args string) []providertest.Rule {
		held := []map[string]string{{"email": dead}, {"email": live}, {"email": other}}
		if deleted = deleted || strings.Contains(args, "service-accounts delete"); deleted {
			held = held[1:]
		}
		return []providertest.Rule{
			inIntProject("service-accounts list", held), say("service-accounts list", []any{}),
			{CLI: "gcloud", Match: []string{"service-accounts delete"}},
		}
	}}})
	listed, err := p.Principals(t.Context(), integrated, sweepCutoff)
	if err != nil {
		t.Fatal(err)
	}
	keep := map[string]string{}
	for _, pr := range listed {
		keep[pr.ID] = pr.Keep
	}
	want := map[string]string{intAccountID(dead): "", intAccountID(live): provider.KeepRecent, intAccountID(other): provider.KeepName}
	if !maps.Equal(keep, want) {
		t.Fatalf("the filter decides %v, want %v", keep, want)
	}
	lists := []string{
		"gcloud iam service-accounts list --project " + project + " --format=json",
		"gcloud iam service-accounts list --project " + intProject + " --format=json",
	}
	if got := rec.Commands(); !slices.Equal(got, lists) {
		t.Fatalf("the listing's commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(lists, "\n"))
	}
	for _, pr := range listed {
		err := p.DeletePrincipal(t.Context(), integrated, pr, sweepCutoff)
		switch {
		case pr.Keep == "" && err != nil:
			t.Errorf("DeletePrincipal(%s) = %v", pr.ID, err)
		case pr.Keep != "" && !errors.Is(err, gcp.ErrRefused):
			t.Errorf("DeletePrincipal(%s), kept as %s, = %v, want ErrRefused", pr.ID, pr.Keep, err)
		}
	}
	deletes := []string{
		"gcloud iam service-accounts delete " + dead + " --project " + intProject + " --quiet",
		"gcloud iam service-accounts list --project " + intProject + " --format=json",
	}
	if got := rec.Commands()[len(lists):]; !slices.Equal(got, deletes) {
		t.Errorf("the sweep's commands:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(deletes, "\n"))
	}
}

func TestUnitTheReaperDeletesIntegrationAccountsOnlyInTheProjectsItsIdentifiersName(t *testing.T) {
	t.Parallel()
	dead := provider.Principal{Kind: gcp.IntegrationAccountKind, ID: intAccountID(intEmail(sweepCutoff.Add(-time.Hour)))}
	p, rec := adapter(t)
	if err := p.DeletePrincipal(t.Context(), zoned, dead, sweepCutoff); !errors.Is(err, gcp.ErrRefused) || len(rec.Commands()) != 0 {
		t.Errorf("DeletePrincipal of an integration project account without the project's identifier = %v after %q, want ErrRefused and no command", err, rec.Commands())
	}
	elsewhere := provider.Principal{Kind: gcp.IntegrationAccountKind, ID: accountID(intEmail(sweepCutoff.Add(-time.Hour)))}
	if err := p.DeletePrincipal(t.Context(), integrated, elsewhere, sweepCutoff); !errors.Is(err, gcp.ErrRefused) || len(rec.Commands()) != 0 {
		t.Errorf("DeletePrincipal of an account whose e-mail names another project = %v after %q, want ErrRefused and no command", err, rec.Commands())
	}
	for _, other := range []string{project, fedProject} {
		ids := maps.Clone(federated)
		ids[gcp.IntegrationProjectIDKey] = other
		if _, err := p.Principals(t.Context(), ids, sweepCutoff); !errors.Is(err, provider.ErrIdentifiers) {
			t.Errorf("Principals with the integration project %s = %v, want ErrIdentifiers", other, err)
		}
	}
}

// The reaper holds the integration account sweep's permissions in the
// integration project through a role of its own there, since a project's
// custom role binds in that project alone, and nothing else of the root
// reaches the project.
func TestUnitTheReaperRoleCoversTheIntegrationProjectAndNoMore(t *testing.T) {
	t.Parallel()
	const root = "test/terraform/cloud/reaper-identity/gcp/"
	main := hclOf(t, root+"main.tf")
	reaching := map[string]*hclsyntax.Body{}
	for _, b := range main.body.Blocks {
		if a, ok := b.Body.Attributes["project"]; ok && strings.Contains(main.textOf(a.Expr), "integration") {
			reaching[strings.Join(b.Labels, ".")] = b.Body
		}
	}
	role, member := reaching["google_project_iam_custom_role.integration"], reaching["google_project_iam_member.integration"]
	if len(reaching) != 2 || role == nil || member == nil {
		t.Fatalf("the blocks reaching the integration project are %v, want the integration role and its member", slices.Sorted(maps.Keys(reaching)))
	}
	for name, b := range reaching {
		if got := main.textOf(b.Attributes["project"].Expr); got != "var.integration_project_id" {
			t.Errorf("%s's project is %s, want var.integration_project_id", name, got)
		}
	}
	perms, diags := role.Attributes["permissions"].Expr.Value(nil)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	var got []string
	for _, v := range perms.AsValueSlice() {
		got = append(got, v.AsString())
	}
	if want := slices.Sorted(slices.Values(gcp.IntegrationPermissions())); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		t.Errorf("the integration project role grants %v, want exactly %v", got, want)
	}
	for attr, want := range map[string]string{"role": "google_project_iam_custom_role.integration.id", "member": "google_service_account.reaper.member"} {
		if got := main.textOf(member.Attributes[attr].Expr); got != want {
			t.Errorf("the integration project grant's %s is %s, want %s", attr, got, want)
		}
	}
	vars := hclOf(t, root+"variables.tf")
	for _, b := range vars.body.Blocks {
		if !slices.Equal(b.Labels, []string{"integration_project_id"}) {
			continue
		}
		if _, ok := b.Body.Attributes["default"]; ok {
			t.Error("integration_project_id has a default, so the reaper could miss the integration project")
		}
		if d := vars.textOf(b.Body.Attributes["description"].Expr); !strings.Contains(d, "landing-zone/gcp's integration_project_id output") {
			t.Errorf("integration_project_id is %s, not landing-zone/gcp's output", d)
		}
	}
	outputs, err := repofiles.Read(t, root+"outputs.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^\s*` + gcp.IntegrationProjectIDKey + `\s*=\s*var\.integration_project_id\s*$`).Match(outputs) {
		t.Errorf("the reaper's identifiers do not carry %s", gcp.IntegrationProjectIDKey)
	}
}

type hclText struct {
	src  []byte
	body *hclsyntax.Body
}

func hclOf(t *testing.T, path string) hclText {
	t.Helper()
	raw, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	f, diags := hclsyntax.ParseConfig(raw, path, hcl.InitialPos)
	if diags.HasErrors() {
		t.Fatal(diags)
	}
	return hclText{src: raw, body: f.Body.(*hclsyntax.Body)} //nolint:forcetypeassert // hclsyntax always parses to its own body
}

// textOf is an expression as the file writes it.
func (f hclText) textOf(e hclsyntax.Expression) string {
	r := e.Range()
	return string(f.src[r.Start.Byte:r.End.Byte])
}

// scripted answers each command with the rules its function returns, so a
// readback can see the account go between two commands.
type scripted struct {
	rec  *providertest.Recorded
	next func(args string) []providertest.Rule
}

func (s *scripted) Start(spec command.Spec) (command.Process, error) {
	s.rec.Set(s.next(strings.Join(spec.Args, " "))...)
	return s.rec.Start(spec) //nolint:wrapcheck // the recorded runner's answer
}

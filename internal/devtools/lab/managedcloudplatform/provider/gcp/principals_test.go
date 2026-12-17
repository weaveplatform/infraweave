package gcp_test

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/gcp"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/test/repofiles"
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
	readbacks := 0
	rec := providertest.NewRecorded(t)
	p := gcp.New(provider.CLI{Commands: &scripted{rec: rec, next: func(args string) []providertest.Rule {
		switch {
		case strings.Contains(args, "service-accounts list"):
			return []providertest.Rule{say("service-accounts list", []map[string]string{
				{"email": left}, {"email": recent}, {"email": workers}, {"email": platform}, {"email": reaper},
			})}
		case strings.Contains(args, "service-accounts describe"):
			readbacks++
			if readbacks < 3 {
				return []providertest.Rule{say("service-accounts describe", map[string]string{"email": left})}
			}
			return []providertest.Rule{deny("service-accounts describe", "NOT_FOUND")}
		}
		return []providertest.Rule{{CLI: "gcloud", Match: []string{"service-accounts delete"}}}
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
	describe := "gcloud iam service-accounts describe " + left + " --project " + project + " --format=json"
	wantCommands := []string{
		"gcloud iam service-accounts delete " + left + " --project " + project + " --quiet",
		describe, describe, describe,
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
	p, _ = adapter(t, providertest.Rule{CLI: "gcloud", Match: []string{"service-accounts delete"}}, say("service-accounts describe", map[string]string{}))
	p.PollInterval = time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if err := p.DeletePrincipal(ctx, zoned, pr, sweepCutoff); !errors.Is(err, gcp.ErrNotDeleted) {
		t.Errorf("DeletePrincipal of an account that stays = %v, want ErrNotDeleted", err)
	}
	p, _ = adapter(t, deny("service-accounts delete", "NOT_FOUND"), deny("service-accounts describe", "NOT_FOUND"))
	if err := p.DeletePrincipal(t.Context(), zoned, pr, sweepCutoff); err != nil {
		t.Errorf("DeletePrincipal of an account already gone = %v", err)
	}
}

// The account ID is the product's own: core.GCPAccountID names every
// stack's integration account iw- and its ULID in lower case.
func TestUnitTheIntegrationAccountIDIsTheProducts(t *testing.T) {
	t.Parallel()
	raw, err := repofiles.Read(t, "internal/cloud/internal/core/gcp.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`GCPAccountPrefix  = "iw-"`, `return GCPAccountPrefix + strings.ToLower(stack.String())`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("core no longer holds %s", want)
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

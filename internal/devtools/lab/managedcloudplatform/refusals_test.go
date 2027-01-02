package managedcloudplatform

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

const (
	someTenant = "11111111-2222-3333-4444-555555555555"
	someIssuer = "https://login.example/" + someTenant + "/v2.0"
)

func preparationLine(rest string) string {
	return `{"level":"ERROR","msg":"preparation failed","run":"r"` + rest + "}\n"
}

func TestUnitAWorkersRefusalSaysWhetherItsTokenMatchesTheConfiguration(t *testing.T) {
	workers := deployment.WorkerHosting{Provider: "azure", Identity: &deployment.WorkerIdentity{Issuer: someIssuer}}
	for _, c := range []struct {
		name, line       string
		found            bool
		issuer, audience string
		party, version   string
	}{
		{
			"a v2.0 token of another client than its audience",
			preparationLine(`,"error":"e","token_issuer":"` + someIssuer + `","token_audience":"a","asked_audience":"a","token_authorized_party":"b","token_version":"2.0"`),
			true, comparisonMatches, comparisonMatches, comparisonDiffers, "2.0",
		},
		{"a token of another issuer", preparationLine(`,"error":"e","token_issuer":"https://sts.example/","token_audience":"a","asked_audience":"a"`), true, comparisonDiffers, comparisonMatches, comparisonUnknown, ""},
		{"a v2.0 Entra ID token of a pool that declares its cluster", preparationLine(`,"error":"e","token_issuer":"https://login.microsoftonline.com/` + someTenant + `/v2.0","token_audience":"a","asked_audience":"a"`), true, comparisonEntraV2, comparisonMatches, comparisonUnknown, ""},
		{"a v1.0 Entra ID token", preparationLine(`,"error":"e","token_issuer":"https://sts.windows.net/` + someTenant + `/","token_audience":"a","asked_audience":"a"`), true, comparisonEntraV1, comparisonMatches, comparisonUnknown, ""},
		{"a token for another audience", preparationLine(`,"error":"e","token_issuer":"` + someIssuer + `","token_audience":"b","asked_audience":"a"`), true, comparisonMatches, comparisonDiffers, comparisonUnknown, ""},
		{"a run's own token", preparationLine(`,"error":"e","token_issuer":"https://platform.example","token_audience":"b","asked_audience":""`), true, comparisonUnknown, comparisonUnknown, comparisonUnknown, ""},
		{"a refusal without a token", preparationLine(`,"error":"e"`), true, "", "", "", ""},
		{"another line", `{"msg":"started run"}`, false, "", "", "", ""},
		{"no JSON", "panic: x", false, "", "", "", ""},
	} {
		got, ok := workerRefusal([]byte(c.line), workers)
		if ok != c.found || got.Issuer != c.issuer || got.Audience != c.audience || got.AuthorizedParty != c.party || got.TokenVersion != c.version {
			t.Errorf("%s: %+v, %v", c.name, got, ok)
		}
	}
}

func TestUnitRefusalsAreCountedOnceEachAndHoldNoIdentifier(t *testing.T) {
	r := &evidence.Redactor{}
	publicForms(r)
	l := &refusalLog{redactor: r}
	for range 2 {
		l.add(Refusal{Message: "role arn:aws:iam::123456789012:role/r: tenant " + someTenant + " account 210987654321 of someone@example.com"})
	}
	l.unread("test output", errors.New("subscription "+someTenant))
	want := Refusal{Message: "role arn:aws:iam::[account_id]:role/r: tenant [id] account [number] of [email]", Count: 2}
	if !slices.Equal(l.out.Refusals, []Refusal{want}) || !slices.Equal(l.out.Unread, []string{"test output: subscription [id]"}) {
		t.Errorf("refusals %+v", l.out)
	}
}

func TestUnitRefusalsAreFoundInEachLogOfACapabilityProfile(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"evidence": `step failed: 503 {"detail":"Microsoft Graph failed: 403 Authorization_RequestDenied: Insufficient privileges; retry later."}` + "\n" +
			`the note "AWS integration fed could not assume role r: AccessDenied: x."` + "\n",
		"github/evidence": "vcs lab: native provider verification failed: status403 (accepted permissions: checks=read), step error\n",
	} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, acceptancerun.LogFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l := &refusalLog{redactor: &evidence.Redactor{}}
	if err := testLogRefusals(l, dir); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(l.out.Refusals))
	for _, r := range l.out.Refusals {
		got = append(got, r.Message)
	}
	if want := []string{
		"Microsoft Graph failed: 403 Authorization_RequestDenied: Insufficient privileges; retry later.",
		"AWS integration fed could not assume role r: AccessDenied: x.",
		"native provider verification failed: status403 (accepted permissions: checks=read)",
	}; !slices.Equal(got, want) {
		t.Errorf("found %q", got)
	}
	if err := testLogRefusals(l, filepath.Join(dir, "missing")); err == nil {
		t.Error("a directory that is missing reads as one without a refusal")
	}
}

// failingLogs answers kubectl logs with a failure and the rest as next.
type failingLogs struct{ next command.Runner }

func (f failingLogs) Start(s command.Spec) (command.Process, error) {
	if slices.Contains(s.Args, "logs") {
		return nil, errors.New("no logs")
	}
	return f.next.Start(s)
}

func TestUnitOnlyAFailedCapabilityProfileKeepsItsRefusals(t *testing.T) {
	for _, c := range []struct {
		name   string
		logs   bool
		unread bool
	}{{"the controllers' logs are read", true, false}, {"the controllers' logs cannot be read", false, true}} {
		t.Run(c.name, func(t *testing.T) {
			h := newWholeRun(t, map[string]string{first: pass, "second": fail, "third": pass})
			line := preparationLine(`,"error":"The issuer does not match","token_issuer":"https://other.example","token_audience":"a","asked_audience":"a"`)
			if c.logs {
				h.inv.platform.Kube = &controllerLogs{next: h.inv.platform.Kube, log: line}
			} else {
				h.inv.platform.Kube = failingLogs{h.inv.platform.Kube}
			}
			if err := h.env.fakes.Clouds["aws"].PutObject(
				h.inv.run.Owner,
				fake.ServerLogKey,
				[]byte(
					`{"msg":"request","route":"/api/v1/runs/{id}","duration_ms":30001}`+"\n"+`{"msg":"assume","tenant":"`+someTenant+`","role":"arn:aws:iam::123456789012:role/r"}`+"\n",
				),
			); err != nil {
				t.Fatal(err)
			}
			if !c.logs {
				h.env.fakes.Providers["aws"].Unavailable("ServerLog")
			}
			if _, err := h.run(t); err == nil {
				t.Fatal("a run with a failed capability profile passed")
			}
			profiles := filepath.Join(h.inv.run.Directory, ProfilesDirectory)
			var got Refusals
			if err := journal.ReadJSON(filepath.Join(profiles, "second", RefusalsFile), &got); err != nil {
				t.Fatal(err)
			}
			kept, err := repofiles.Read(t, filepath.Join(h.inv.run.Directory, evidence.Directory, "second", ServerLogFile))
			if c.logs &&
				(err != nil || !strings.Contains(string(kept), `"duration_ms":30001`) || strings.Contains(string(kept), someTenant) || strings.Contains(string(kept), "123456789012")) {
				t.Errorf("the server's log %q, %v", kept, err)
			}
			if !c.logs && (!errors.Is(err, os.ErrNotExist) || !slices.ContainsFunc(got.Unread, func(s string) bool { return strings.HasPrefix(s, "aws server log: ") })) {
				t.Errorf("a server log that cannot be read = %v, unread %v", err, got.Unread)
			}
			if (len(got.Unread) > 0) != c.unread || (len(got.Refusals) > 0) != c.logs {
				t.Fatalf("refusals %+v", got)
			}
			if c.logs && (got.Refusals[0].Message != "The issuer does not match" || got.Refusals[0].Audience != comparisonMatches) {
				t.Errorf("refusal %+v", got.Refusals[0])
			}
			if _, err := os.Stat(filepath.Join(profiles, first, RefusalsFile)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a passed capability profile has refusals: %v", err)
			}
		})
	}
}

func TestUnitRefusalsNeedTheRunsJournal(t *testing.T) {
	w := &wholeRun{p: &Platform{}}
	w.r.Directory = t.TempDir()
	if err := w.refusals(context.Background(), t.TempDir(), time.Now()); err == nil || !strings.HasPrefix(err.Error(), "refusals: ") {
		t.Errorf("refusals = %v", err)
	}
}

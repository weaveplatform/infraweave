package managedcloudplatform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Up applies each run deploys into cloud's credential federation stage
// once every worker pool cloud attached, with the deployment's issuer,
// the account's audience and the run space, keeps its state under
// runs/<owner>/<cloud>/credential-federation/ and journals its relying
// parties, which Attach writes into the manifest; Down destroys these
// stages before any other, the last applied first, and reads each one's
// record back absent.
func TestUnitRelyingPartiesAreAppliedAfterAttachAndDestroyedFirst(t *testing.T) {
	u := newUpRun(t)
	j, err := u.up(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	clouds := u.env.env.ManagedCloudPlatform.WorkerPoolClouds
	ran := u.runner.router.events.list
	applied := make([]string, 0, len(clouds))
	for _, cloud := range clouds {
		at := slices.Index(ran, cloud+"/credential-federation apply")
		for _, pool := range clouds {
			if p := slices.Index(ran, pool+"/pool-deployment apply"); p < 0 || at < p {
				t.Errorf("%s's relying parties applied at %d, before %s's pool deployment at %d: %v", cloud, at, pool, p, ran)
			}
		}
		if status := j.Clouds[cloud].Stages[string(capabilityprofile.RootCredentialFederation)]; status != stages.StatusApplied {
			t.Errorf("%s's credential-federation is %q", cloud, status)
		}
		key := runstate.StageKey(u.inv.run.Owner, cloud, string(capabilityprofile.RootCredentialFederation)) + "/variables.tfvars.json"
		raw, found, err := u.env.store.Get(t.Context(), key)
		if err != nil || !found {
			t.Fatalf("the store holds no %s: %v", key, err)
		}
		var vars map[string]any
		if err := json.Unmarshal(raw, &vars); err != nil {
			t.Fatal(err)
		}
		if vars["issuer"] == "" || !strings.HasSuffix(vars["audience"].(string), "/lab") || vars["space_id"] == "" || //nolint:forcetypeassert // a string the run writes
			vars[fake.RelyingPartyVariable] != cloud {
			t.Errorf("%s's relying-party variables are %v", cloud, vars)
		}
		if _, ok := vars["account_slug"]; ok != (cloud == provider.CloudAWS) {
			t.Errorf("%s's relying-party variables are %v; only aws takes the account slug", cloud, vars)
		}
		applied = append(applied, cloud+"/credential-federation")
	}
	m, err := u.inv.platform.Attach(t.Context(), u.inv.run, j)
	if err != nil {
		t.Fatal(err)
	}
	for _, cloud := range clouds {
		n := 0
		for _, rp := range m.RelyingParties {
			if rp.Cloud == cloud && rp.Value.SHA256 == fake.ValueSHA256(u.inv.run.Owner, cloud, rp.Name) {
				n++
			}
		}
		if want := len(fake.RelyingParties(u.inv.run.Owner, cloud)); n != want {
			t.Errorf("the manifest names %d of %s's %d relying parties: %+v", n, cloud, want, m.RelyingParties)
		}
	}
	if m.Federation != nil {
		t.Errorf("the fake clouds' manifest has the federation section %+v", m.Federation)
	}

	u.runner.router.events.list = nil
	c, err := u.inv.platform.Down(t.Context(), u.inv.run)
	if err != nil {
		t.Fatal(err)
	}
	var destroyed []string
	for _, event := range u.runner.router.events.list {
		if stage, ok := strings.CutSuffix(event, " destroy"); ok {
			destroyed = append(destroyed, stage)
		}
	}
	slices.Reverse(applied)
	if len(destroyed) < len(applied) || !slices.Equal(destroyed[:len(applied)], applied) {
		t.Errorf("destroyed %v; want %v first", destroyed, applied)
	}
	for _, cloud := range clouds {
		if _, present, err := u.env.fakes.Clouds[cloud].Get(fake.KindRelyingParties, "relying-parties/"+u.inv.run.Owner); err != nil || present {
			t.Errorf("%s still holds its relying parties: %v", cloud, err)
		}
		var cleanup CloudCleanup
		if err := json.Unmarshal(c.Clouds[cloud], &cleanup); err != nil {
			t.Fatal(err)
		}
		if st := cleanup.Stages[string(capabilityprofile.RootCredentialFederation)]; st.State != stages.Destroyed {
			t.Errorf("%s's credential-federation teardown: %+v", cloud, st)
		}
	}
}

// evidenceRun is a whole run of the aws cloud-credential-federation
// capability profile's evidence on the fake clouds, each of whose
// relying parties is granted, refused and read the way the fixture root
// prints them.
type evidenceRun struct {
	w         *wholeRun
	d         capabilityprofile.Definition
	directory string
	fakes     map[string]*fake.Provider
}

func newEvidenceRun(t *testing.T) *evidenceRun {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	d, err := c.Definition("aws", FederationProfile)
	if err != nil {
		t.Fatal(err)
	}
	registry := &provider.Registry{}
	fakes := map[string]*fake.Provider{}
	var parties []deployment.RelyingParty
	for _, cloud := range capabilityprofile.WorkerPoolClouds {
		fakes[cloud] = fake.New(cloud, &fake.Cloud{Directory: t.TempDir()})
		registry.Register(fakes[cloud])
		raw, err := json.Marshal(fake.RelyingParties(evidenceOwner, cloud))
		if err != nil {
			t.Fatal(err)
		}
		rp, err := checkRelyingParties(raw, cloud)
		if err != nil {
			t.Fatal(err)
		}
		parties = append(parties, rp...)
	}
	p := &Platform{Providers: registry, AuditBound: 30 * time.Millisecond, AuditInterval: time.Millisecond}
	return &evidenceRun{
		w:         &wholeRun{p: p, o: acceptancerun.Options{}, manifest: deployment.Manifest{RelyingParties: parties}},
		d:         d,
		directory: t.TempDir(),
		fakes:     fakes,
	}
}

const evidenceOwner = "iw-lab-01jfakeevidence"

// admit is the granted and the refused admission that prove combination
// c, the granted one reading the value of the relying party of c's cloud
// and path the manifest says grants.
func (e *evidenceRun) admit(t *testing.T, c CombinationRecord, run string) []Admission {
	t.Helper()
	i := slices.IndexFunc(e.w.manifest.RelyingParties, func(rp deployment.RelyingParty) bool {
		return rp.Cloud == c.RunDeploysIntoCloud && rp.CredentialIssuingPath == c.CredentialIssuingPath &&
			(rp.WorkerPoolCloud == "" || rp.WorkerPoolCloud == c.WorkerPoolCloud) && rp.Expect == deployment.ExpectGranted
	})
	if i < 0 {
		t.Fatalf("no relying party grants %s", c)
	}
	rp := e.w.manifest.RelyingParties[i]
	base := Admission{
		CredentialIssuingPath: c.CredentialIssuingPath, WorkerPoolCloud: c.WorkerPoolCloud, RunDeploysIntoCloud: c.RunDeploysIntoCloud,
	}
	granted, refused := base, base
	granted.RelyingParty, granted.Expect, granted.Run, granted.ValueSHA256 = rp.Name, deployment.ExpectGranted, run, rp.Value.SHA256
	refused.RelyingParty, refused.Expect, refused.Run = rp.Name+"-refused", deployment.ExpectRefused, run+"-refused"
	return []Admission{granted, refused}
}

// grid is every combination of the evidence run's capability profile.
func (e *evidenceRun) grid() []CombinationRecord {
	combos := e.d.Combinations(nil)
	out := make([]CombinationRecord, 0, len(combos))
	for _, c := range combos {
		out = append(out, record(c))
	}
	return out
}

func (e *evidenceRun) write(t *testing.T, admissions []Admission) {
	t.Helper()
	if err := journal.WriteJSON(filepath.Join(e.directory, AdmissionsFile), admissions); err != nil {
		t.Fatal(err)
	}
}

func runOf(c CombinationRecord) string {
	return "run-" + c.CredentialIssuingPath + "-" + c.WorkerPoolCloud + "-" + c.RunDeploysIntoCloud
}

// A combination without a granted admission of the manifest's value and a
// refused one is missing in combinations.json, and the capability
// profile fails naming it; an admission whose hash is not its relying
// party's proves nothing; a malformed admissions.json fails it, and a
// missing one leaves every combination missing.
func TestUnitAMissingCombinationFailsTheResultByName(t *testing.T) {
	e := newEvidenceRun(t)
	grid := e.grid()
	if len(grid) != 27 {
		t.Fatalf("the grid has %d combinations, not 27", len(grid))
	}
	var admissions []Admission
	for i, c := range grid {
		a := e.admit(t, c, runOf(c))
		switch i {
		case 4:
			a = a[:1]
		case 11:
			a[0].ValueSHA256 = strings.Repeat("0", 64)
		}
		admissions = append(admissions, a...)
	}
	e.write(t, admissions)
	_, err := e.w.federationEvidence(t.Context(), journal.Deployment{}, e.d, e.directory, time.Now())
	if err == nil || !strings.Contains(err.Error(), ErrCombinationsMissing.Error()) || !strings.Contains(err.Error(), "2 of 27 are missing") ||
		!strings.Contains(err.Error(), grid[4].String()) || !strings.Contains(err.Error(), grid[11].String()) {
		t.Fatalf("federationEvidence = %v; want it naming %s and %s", err, grid[4], grid[11])
	}
	var records []CombinationRecord
	if err := journal.ReadJSON(filepath.Join(e.directory, CombinationsFile), &records); err != nil {
		t.Fatal(err)
	}
	for i, r := range records {
		want := OutcomeProven
		if i == 4 || i == 11 {
			want = OutcomeMissing
		}
		g := grid[i]
		g.Outcome = r.Outcome
		if r.Outcome != want || r != g {
			t.Errorf("record %d = %+v; want %s %s", i, r, grid[i], want)
		}
	}

	if err := os.WriteFile(filepath.Join(e.directory, AdmissionsFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.federationEvidence(t.Context(), journal.Deployment{}, e.d, e.directory, time.Now()); err == nil ||
		!strings.Contains(err.Error(), AdmissionsFile+" is not a list of admissions") {
		t.Errorf("a malformed %s: %v", AdmissionsFile, err)
	}

	if err := os.Remove(filepath.Join(e.directory, AdmissionsFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.federationEvidence(t.Context(), journal.Deployment{}, e.d, e.directory, time.Now()); err == nil ||
		!strings.Contains(err.Error(), "27 of 27 are missing") {
		t.Errorf("no %s: %v", AdmissionsFile, err)
	}
	if err := os.Mkdir(filepath.Join(e.directory, AdmissionsFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := e.w.federationEvidence(t.Context(), journal.Deployment{}, e.d, e.directory, time.Now()); !errors.Is(err, ErrRun) {
		t.Errorf("an unreadable %s: %v", AdmissionsFile, err)
	}
	if p := (&Platform{}); p.auditBound() != AuditBound || p.auditInterval() != AuditInterval {
		t.Errorf("the audit wait defaults to %s every %s", p.auditBound(), p.auditInterval())
	}
}

// A proven combination whose cloud's audit log has delivered no record of
// its runs once the bound ends is audit pending, a note of the result and
// never its failure; a token
// exchange is matched by the stack of the relying party that admitted it; azure keeps no
// audit log a run reads, so audit.json holds none of its combinations.
func TestUnitAnAuditRecordStillPendingDoesNotFailTheResult(t *testing.T) {
	e := newEvidenceRun(t)
	grid := e.grid()
	var admissions []Admission
	since := time.Now()
	var recordedAWS, recordedGCP, pending CombinationRecord
	for _, c := range grid {
		a := e.admit(t, c, runOf(c))
		admissions = append(admissions, a...)
		switch {
		case c.RunDeploysIntoCloud == provider.CloudAWS && recordedAWS.Outcome == "":
			recordedAWS, recordedAWS.Outcome = c, AuditRecorded
			e.fakes[provider.CloudAWS].Audit(provider.AuditRecord{Run: e.stackOf(t, a[0]), Event: "AssumeRoleWithWebIdentity", Time: since.Add(time.Second)})
		case c.RunDeploysIntoCloud == provider.CloudGCP && c.CredentialIssuingPath == capabilityprofile.CredentialIssuingPathOIDCToken &&
			recordedGCP.Outcome == "":
			recordedGCP, recordedGCP.Outcome = c, AuditRecorded
			i := slices.IndexFunc(e.w.manifest.RelyingParties, func(rp deployment.RelyingParty) bool { return rp.Name == a[0].RelyingParty && rp.Cloud == "gcp" })
			e.fakes[provider.CloudGCP].Audit(provider.AuditRecord{Run: e.w.manifest.RelyingParties[i].Stack, Event: "ExchangeToken", Time: since.Add(time.Second)})
		case c.RunDeploysIntoCloud == provider.CloudGCP && c.CredentialIssuingPath != capabilityprofile.CredentialIssuingPathOIDCToken && pending.Outcome == "":
			pending, pending.Outcome = c, AuditPending
		}
	}
	e.write(t, admissions)
	notes, err := e.w.federationEvidence(t.Context(), journal.Deployment{}, e.d, e.directory, since)
	if err != nil {
		t.Fatalf("federationEvidence = %v; a pending audit record fails nothing", err)
	}
	if !slices.Contains(notes, AuditPending+": "+pending.String()) {
		t.Errorf("notes %v name no pending %s", notes, pending)
	}
	var audits []AuditOutcome
	if err := journal.ReadJSON(filepath.Join(e.directory, AuditFile), &audits); err != nil {
		t.Fatal(err)
	}
	if len(audits) != 18 {
		t.Errorf("audit.json holds %d combinations, not the 18 into aws and gcp", len(audits))
	}
	outcomes := map[CombinationRecord]string{}
	for _, a := range audits {
		if a.RunDeploysIntoCloud == provider.CloudAzure {
			t.Errorf("audit.json holds the azure combination %s", a)
		}
		c := a.CombinationRecord
		c.Outcome = OutcomeProven
		outcomes[c] = a.Outcome
	}
	for _, want := range []CombinationRecord{recordedAWS, recordedGCP, pending} {
		c := want
		c.Outcome = OutcomeProven
		if outcomes[c] != want.Outcome {
			t.Errorf("%s is %q in audit.json, not %q", c, outcomes[c], want.Outcome)
		}
	}

	e.fakes[provider.CloudAWS].NoAuditSource()
	notes, err = e.w.federationEvidence(t.Context(), journal.Deployment{}, e.d, e.directory, since)
	if err != nil || len(notes) == 0 {
		t.Fatalf("an audit log that cannot be read: %v, %v", notes, err)
	}
	if err := journal.ReadJSON(filepath.Join(e.directory, AuditFile), &audits); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(audits, func(a AuditOutcome) bool { return a.Outcome == AuditPending && a.Error != "" }) {
		t.Errorf("audit.json records no unreadable audit log: %+v", audits)
	}
}

// audit.json leaves the runner of a public repository, so it names no
// account, while the combination it is about stays readable although a
// project's ID is part of an issuing path's name.
func TestUnitTheAuditRecordsNameNoAccount(t *testing.T) {
	e := newEvidenceRun(t)
	const account, number, project = "123456789012", "987654321098", "lab-project-1"
	j := journal.Deployment{Clouds: map[string]*journal.Cloud{
		provider.CloudAWS: {Identifiers: map[string]string{"account_id": account}},
		provider.CloudGCP: {Identifiers: map[string]string{"project_id": "infraweave", "federation_project_id": project, "federation_project_number": number}},
	}}
	since := time.Now()
	for i, rp := range e.w.manifest.RelyingParties {
		switch rp.Cloud {
		case provider.CloudAWS:
			e.fakes[rp.Cloud].Audit(provider.AuditRecord{
				Run: rp.Stack, Event: "AssumeRoleWithWebIdentity", Principal: "arn:aws:iam::" + account + ":role/lab-role", Time: since.Add(time.Second),
			})
		case provider.CloudGCP:
			e.w.manifest.RelyingParties[i].Value.Locator = "https://storage.googleapis.com/b/" + project + "/o/" + rp.Name
			e.fakes[rp.Cloud].Audit(provider.AuditRecord{
				Run: rp.Stack, Event: "ExchangeToken", Principal: "principal://iam.googleapis.com/projects/" + number + "/subject/lab-subject", Time: since.Add(time.Second),
			})
		}
	}
	e.write(t, e.provenInto(t))
	if _, err := e.w.federationEvidence(t.Context(), j, e.d, e.directory, since); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(e.directory, AuditFile)) //nolint:forbidigo // the record the run just wrote
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{account, number, project} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("audit.json names %s", secret)
		}
	}
	for _, want := range []string{
		`"arn:aws:iam::[account_id]:role/lab-role"`, "/subject/lab-subject", `"` + capabilityprofile.CredentialIssuingPathOIDCToken + `"`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("audit.json lacks %s:\n%s", want, raw)
		}
	}
}

// A run that selects another capability profile applies no relying
// parties; --run-deploys-into-cloud narrows the clouds; and a selected
// cloud whose hosting environment has no credential-federation root
// fails rather than being skipped.
func TestUnitTheRelyingPartiesFollowTheRunsSelection(t *testing.T) {
	m := &capabilityprofile.ManagedCloudPlatform{
		CapabilityProfiles: []string{"cross-cloud-workers", FederationProfile},
		Roots: []capabilityprofile.Root{
			{Role: capabilityprofile.RootCredentialFederation, RunDeploysIntoCloud: "aws", Path: "aws-root"},
			{Role: capabilityprofile.RootCredentialFederation, RunDeploysIntoCloud: "gcp", Path: "gcp-root"},
		},
	}
	p := &Platform{Settings: Settings{CapabilityProfiles: []string{"cross-cloud-workers"}}}
	if got, err := p.federationTargets("aws", m); err != nil || got != nil {
		t.Errorf("another capability profile: %v, %v", got, err)
	}
	p.Settings = Settings{RunDeploysIntoClouds: []string{"gcp"}}
	if got, err := p.federationTargets("aws", m); err != nil || !slices.Equal(got, []string{"gcp"}) {
		t.Errorf("narrowed to gcp: %v, %v", got, err)
	}
	if st := federationStage(m, "gcp"); st.Cloud != "gcp" || st.Root != "gcp-root" || st.Role != capabilityprofile.RootCredentialFederation {
		t.Errorf("gcp's stage is %+v", st)
	}
	p.Settings = Settings{}
	p.Definition = func(string, string) (capabilityprofile.Definition, error) {
		return capabilityprofile.Definition{Dimensions: map[string][]string{capabilityprofile.DimensionRunDeploysIntoCloud: {"aws", "azure", "gcp"}}}, nil
	}
	if _, err := p.federationTargets("aws", m); err == nil || !strings.Contains(err.Error(), "no credential-federation root for azure") {
		t.Errorf("a cloud without a root: %v", err)
	}
	p.Definition = func(string, string) (capabilityprofile.Definition, error) {
		return capabilityprofile.Definition{}, os.ErrNotExist
	}
	if _, err := p.federationTargets("aws", m); !errors.Is(err, ErrFederation) {
		t.Errorf("an unreadable capability profile: %v", err)
	}
}

// A relying_parties output that is not a list of the run deploys into
// cloud's named, hashed relying parties is refused; a relying party of
// every pool has no worker pool cloud in the manifest.
func TestUnitTheRelyingPartiesOutputIsHeldToItsCloud(t *testing.T) {
	good := `[{"cloud":"aws","credential_issuing_path":"infraweave-issued-oidc-token","worker_pool_cloud":null,"name":"token",` +
		`"expect":"granted","grant":"direct","stack":"fed-aws-token","principal":{"role_arn":"arn"},` +
		`"value":{"locator":"ssm:/x","sha256":"` + strings.Repeat("a", 64) + `"}}]`
	parties, err := checkRelyingParties(json.RawMessage(good), "aws")
	if err != nil || len(parties) != 1 || parties[0].WorkerPoolCloud != "" || parties[0].Principal["role_arn"] != "arn" {
		t.Fatalf("checkRelyingParties = %+v, %v", parties, err)
	}
	for name, raw := range map[string]string{
		"not a list":    `{}`,
		"empty":         `[]`,
		"unknown key":   `[{"cloud":"aws","extra":1}]`,
		"another cloud": strings.Replace(good, `"cloud":"aws"`, `"cloud":"gcp"`, 1),
		"no name":       strings.Replace(good, `"name":"token"`, `"name":""`, 1),
		"no hash":       strings.Replace(good, strings.Repeat("a", 64), "a", 1),
	} {
		if _, err := checkRelyingParties(json.RawMessage(raw), "aws"); !errors.Is(err, ErrFederation) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The federation section names azure's tenant, the subscription its root
// takes, the operator's and the grant principal's client IDs, and gcp's
// federation project; a fake cloud's root adds nothing, and azure
// without its tenant or its grant principal fails.
// Attach reads it back from the hosting cloud's journal entry beside the
// relying parties, and never without them.
func TestUnitTheFederationSectionNamesWhatAGrantStepNeeds(t *testing.T) {
	clouds := map[string]inputs.Cloud{provider.CloudAzure: {}}
	f := federation{hosting: provider.CloudAWS}
	var s deployment.Federation
	if err := federationSection(&s, f, "fake", map[string]any{}, clouds); err != nil || s.Azure != nil || s.GCP != nil {
		t.Errorf("a fake cloud: %+v, %v", s, err)
	}
	if err := federationSection(&s, f, provider.CloudAzure, map[string]any{"subscription_id": "sub"}, clouds); !errors.Is(err, ErrFederation) {
		t.Errorf("azure without an operator: %v", err)
	}
	az := clouds[provider.CloudAzure]
	az.ServerTrust.OperatorApplicationClientID = "operator"
	clouds[provider.CloudAzure] = az
	if err := federationSection(&s, f, provider.CloudAzure, map[string]any{"subscription_id": "sub"}, clouds); !errors.Is(err, ErrFederation) ||
		!strings.Contains(err.Error(), "grantPrincipal.clientId") {
		t.Errorf("azure without a grant principal: %v", err)
	}
	az.GrantPrincipal.ClientID = "grant"
	clouds[provider.CloudAzure] = az
	if err := federationSection(&s, f, provider.CloudAzure, map[string]any{"subscription_id": "sub"}, clouds); !errors.Is(err, ErrFederation) {
		t.Errorf("azure without a tenant: %v", err)
	}
	az.ServerTrust.TenantID = "tenant"
	clouds[provider.CloudAzure] = az
	if err := federationSection(&s, f, provider.CloudAzure, map[string]any{"subscription_id": "sub"}, clouds); err != nil ||
		*s.Azure != (deployment.FederationAzure{TenantID: "tenant", SubscriptionID: "sub", OperatorClientID: "operator", GrantClientID: "grant"}) {
		t.Errorf("azure: %+v, %v", s.Azure, err)
	}
	if err := federationSection(&s, f, provider.CloudGCP, map[string]any{"project_id": "federation"}, clouds); err != nil ||
		s.GCP == nil || s.GCP.Project != "federation" {
		t.Errorf("gcp: %+v, %v", s.GCP, err)
	}

	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	j := journal.Deployment{HostingEnvironment: "aws", Clouds: map[string]*journal.Cloud{
		"aws": {Federation: raw, RelyingParties: json.RawMessage(`[{"cloud":"aws","name":"token"}]`)},
	}}
	parties, got, err := journalledFederation(j, []string{"aws", "azure"})
	if err != nil || len(parties) != 1 || got == nil || *got.Azure != *s.Azure {
		t.Errorf("journalledFederation = %+v, %+v, %v", parties, got, err)
	}
	j.Clouds["aws"].RelyingParties = nil
	if parties, got, err := journalledFederation(j, []string{"aws"}); err != nil || parties != nil || got != nil {
		t.Errorf("no relying parties: %+v, %+v, %v", parties, got, err)
	}
	j.Clouds["aws"].RelyingParties = json.RawMessage(`{`)
	if _, _, err := journalledFederation(j, []string{"aws"}); !errors.Is(err, ErrManifest) {
		t.Errorf("malformed relying parties: %v", err)
	}
	j.Clouds["aws"].RelyingParties, j.Clouds["aws"].Federation = json.RawMessage(`[{"cloud":"aws"}]`), json.RawMessage(`[]`)
	if _, _, err := journalledFederation(j, []string{"aws"}); !errors.Is(err, ErrManifest) {
		t.Errorf("a malformed federation section: %v", err)
	}
}

// The aws root takes the CI role's scope from the cluster inputs'
// stage_scope and the landing zone role from the hosting inputs when they
// name them, the server's principal from the inputs, and null for each
// pool cloud that never attached.
func TestUnitTheAWSRelyingPartiesTakeTheInputsScope(t *testing.T) {
	registry := &provider.Registry{}
	registry.Register(fake.New("aws", &fake.Cloud{Directory: t.TempDir()}))
	p := &Platform{Providers: registry}
	clouds := map[string]inputs.Cloud{"aws": {
		ServerIdentity: inputs.ServerIdentity{RoleARN: "arn:server"},
		Cluster:        map[string]json.RawMessage{"stage_scope": json.RawMessage(`{"name_prefix":"x","iam_path":"/ci/","permissions_boundary":"arn:boundary"}`)},
		Hosting:        map[string]json.RawMessage{"landing_zone_role_arn": json.RawMessage(`"arn:landing"`)},
	}}
	f := federation{hosting: "aws", account: "lab"}
	vars, err := p.awsFederationVariables(t.Context(), map[string]any{}, f, clouds,
		map[string]provider.TrustedPrincipal{"gcp": {ARN: "arn:gcp-launcher"}})
	if err != nil {
		t.Fatal(err)
	}
	arns := vars["worker_principal_arns"].(map[string]*string) //nolint:forcetypeassert // the function's shape
	if vars["server_principal_arn"] != "arn:server" || vars["account_slug"] != "lab" || arns["aws"] != nil || *arns["gcp"] != "arn:gcp-launcher" ||
		vars["role_scope"] != (awsRoleScope{IAMPath: "/ci/", PermissionsBoundary: "arn:boundary"}) ||
		string(vars["landing_zone_role_arn"].(json.RawMessage)) != `"arn:landing"` { //nolint:forcetypeassert // the inputs' raw value
		t.Errorf("aws variables = %v", vars)
	}
	clouds["aws"] = inputs.Cloud{
		ServerIdentity: inputs.ServerIdentity{RoleARN: "arn:server"},
		Cluster:        map[string]json.RawMessage{"stage_scope": json.RawMessage(`[]`)},
	}
	if _, err := p.awsFederationVariables(t.Context(), map[string]any{}, f, clouds, nil); !errors.Is(err, ErrFederation) {
		t.Errorf("a malformed stage_scope: %v", err)
	}
	if _, err := p.awsFederationVariables(t.Context(), map[string]any{}, f, map[string]inputs.Cloud{}, nil); !errors.Is(err, ErrFederation) {
		t.Errorf("no server identity: %v", err)
	}
}

// A cloud that cannot name its relying-party variables, its server or its
// launchers' principals fails Up by the relying parties before any
// credential federation stage of that cloud applies, and the teardown
// still leaves nothing.
func TestUnitARelyingPartyPrincipalThatCannotBeNamedFailsUp(t *testing.T) {
	for _, tc := range []struct{ cloud, method string }{
		{"azure", "RelyingPartyVariables"},
		{"aws", "ServerPrincipal"},
		{"gcp", "WorkerPrincipal"},
	} {
		t.Run(tc.method, func(t *testing.T) {
			u := newUpRun(t)
			u.env.fakes.Providers[tc.cloud].Unavailable(tc.method)
			j, err := u.up(t.Context())
			if !errors.Is(err, ErrUp) || !errors.Is(err, ErrFederation) {
				t.Fatalf("up = %v; want it failed by the relying parties", err)
			}
			if status := j.Clouds[tc.cloud].Stages[string(capabilityprofile.RootCredentialFederation)]; tc.method == "RelyingPartyVariables" &&
				status != stages.StatusPending {
				t.Errorf("%s's credential-federation is %q", tc.cloud, status)
			}
			if _, err := u.inv.platform.Down(t.Context(), u.inv.run); err != nil {
				t.Errorf("down: %v", err)
			}
		})
	}
}

// provenInto are the admissions that prove every combination of the
// evidence run's capability profile, none with an audit record.
func (e *evidenceRun) provenInto(t *testing.T) []Admission {
	t.Helper()
	grid := e.grid()
	admissions := make([]Admission, 0, len(grid))
	for _, c := range grid {
		admissions = append(admissions, e.admit(t, c, runOf(c))...)
	}
	return admissions
}

// The audit wait is minutes of silence on a job log unless it says what it
// still waits for, so each round prints how many combinations are pending.
func TestUnitTheAuditWaitPrintsWhatItStillWaitsFor(t *testing.T) {
	e := newEvidenceRun(t)
	var log bytes.Buffer
	e.w.l.Progress = evidence.NewProgress(&log, nil)
	e.write(t, e.provenInto(t))
	if _, err := e.w.federationEvidence(t.Context(), journal.Deployment{}, e.d, e.directory, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := log.String(); !strings.Contains(got, "audit records: 18 of 18 proven combinations pending") {
		t.Errorf("the audit wait printed %q; want each round's pending count", got)
	}
}

// A cloud that keeps no audit log, or whose identifiers name none, answers
// the same on every read, so the wait ends once no readable cloud has a
// pending combination.
func TestUnitTheAuditWaitEndsWhenNoPendingRecordCanStillArrive(t *testing.T) {
	e := newEvidenceRun(t)
	e.w.p.AuditBound, e.w.p.AuditInterval = time.Minute, time.Millisecond
	var log bytes.Buffer
	e.w.l.Progress = evidence.NewProgress(&log, nil)
	e.fakes[provider.CloudAWS].NoAuditSource()
	e.fakes[provider.CloudGCP].NoAuditSource()
	e.write(t, e.provenInto(t))
	done := make(chan error, 1)
	var notes []string
	go func() {
		var err error
		notes, err = e.w.federationEvidence(t.Context(), journal.Deployment{}, e.d, e.directory, time.Now())
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the audit wait went on reading audit logs that cannot be read")
	}
	if len(notes) != 18 {
		t.Errorf("%d combinations are noted pending, want the 18 into aws and gcp", len(notes))
	}
	var audits []AuditOutcome
	if err := journal.ReadJSON(filepath.Join(e.directory, AuditFile), &audits); err != nil {
		t.Fatal(err)
	}
	for _, a := range audits {
		if a.Outcome != AuditPending || !strings.Contains(a.Error, provider.ErrNoAuditSource.Error()) {
			t.Errorf("%s is %q with the error %q; want pending with the cloud's refusal", a, a.Outcome, a.Error)
		}
	}
	for _, cloud := range []string{provider.CloudAWS, provider.CloudGCP} {
		if want := "audit records: the " + cloud + " audit log cannot be read"; strings.Count(log.String(), want) != 1 {
			t.Errorf("the log %q does not say once that %s", log.String(), want)
		}
	}
}

func TestUnitOnlyAReadThatAnswersTheSameAgainEndsTheAuditWait(t *testing.T) {
	for err, want := range map[error]bool{
		provider.ErrNoAuditSource: true, provider.ErrIdentifiers: true, provider.ErrUnregistered: true,
		provider.ErrUnavailable: false, context.DeadlineExceeded: false,
	} {
		if got := permanentAuditError(fmt.Errorf("aws: %w", err)); got != want {
			t.Errorf("permanentAuditError(%v) = %t, want %t", err, got, want)
		}
	}
}

// stackOf is the stack of the relying party that admitted a.
func (e *evidenceRun) stackOf(t *testing.T, a Admission) string {
	t.Helper()
	i := slices.IndexFunc(e.w.manifest.RelyingParties, func(rp deployment.RelyingParty) bool {
		return rp.Name == a.RelyingParty && rp.Cloud == a.RunDeploysIntoCloud
	})
	if i < 0 {
		t.Fatalf("no relying party %s on %s", a.RelyingParty, a.RunDeploysIntoCloud)
	}
	return e.w.manifest.RelyingParties[i].Stack
}

// A read the cloud refuses may succeed later, so the wait goes on; the
// log says why once, since audit.json never leaves the runner.
func TestUnitTheAuditWaitPrintsWhyALogWasNotReadOnce(t *testing.T) {
	e := newEvidenceRun(t)
	e.w.p.AuditBound, e.w.p.AuditInterval = 30*time.Millisecond, time.Millisecond
	var log bytes.Buffer
	e.w.l.Progress = evidence.NewProgress(&log, nil)
	for range 3 {
		e.fakes[provider.CloudAWS].Unavailable("AuditRecords")
	}
	e.write(t, e.provenInto(t))
	if _, err := e.w.federationEvidence(t.Context(), journal.Deployment{}, e.d, e.directory, time.Now()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(log.String(), "the fake cloud refused AuditRecords"); got != 1 {
		t.Errorf("the log gives the refusal %d times, want once:\n%s", got, log.String())
	}
}

// A cloud whose records name what was read, and not the run or the stack,
// is matched by the relying party's value.
func TestUnitAnAuditRecordIsMatchedByTheValueItsRelyingPartyHolds(t *testing.T) {
	e := newEvidenceRun(t)
	since := time.Now()
	e.write(t, e.provenInto(t))
	for _, rp := range e.w.manifest.RelyingParties {
		if rp.Cloud == provider.CloudGCP && rp.Expect == deployment.ExpectGranted {
			e.fakes[provider.CloudGCP].Audit(provider.AuditRecord{Run: rp.Value.Locator, Event: "storage.objects.get", Time: since.Add(time.Second)})
		}
	}
	notes, err := e.w.federationEvidence(t.Context(), journal.Deployment{}, e.d, e.directory, since)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range notes {
		if strings.HasSuffix(n, "into "+provider.CloudGCP) {
			t.Errorf("%s, though its value's read is recorded", n)
		}
	}
	if len(notes) != 9 {
		t.Errorf("%d combinations are pending, want the 9 into aws: %q", len(notes), notes)
	}
}

package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The credential federation evidence, in the FederationProfile's own
// directory below profiles/: the admissions its gherkin steps record,
// one record per combination of its dimensions, and the audit records
// the clouds keep of the proven ones.
const (
	AdmissionsFile   = "admissions.json"
	CombinationsFile = "combinations.json"
	AuditFile        = "audit.json"
	// EnvFederationEvidence names, in the test process's environment, the
	// directory the gherkin steps append their admissions to.
	EnvFederationEvidence = "INFRAWEAVE_TEST_FEDERATION_EVIDENCE"
)

// The outcomes of combinations.json and audit.json.
const (
	// OutcomeProven is a combination whose relying party admitted a run
	// that read the manifest's value, and whose refusing relying party
	// refused one.
	OutcomeProven = "proven"
	// OutcomeMissing is a combination without both.
	OutcomeMissing = "missing"
	// AuditRecorded is a proven combination the target cloud's audit log
	// holds a record of.
	AuditRecorded = "recorded"
	// AuditPending is a proven combination whose record the audit log had
	// not delivered when the wait ended. It fails nothing.
	AuditPending = "audit pending"
)

// AuditBound bounds the wait for the audit records of the proven
// combinations: CloudTrail delivers a management event within about 15
// minutes, so the records are collected after the tests and never block
// them. AuditInterval is the pause between two reads.
const (
	AuditBound    = 15 * time.Minute
	AuditInterval = 30 * time.Second
)

// ErrCombinationsMissing fails the FederationProfile's result when a
// combination of its dimensions is not proven.
var ErrCombinationsMissing = errors.New("credential federation combinations are not proven")

// Admission is one entry of admissions.json: what a gherkin step saw a
// relying party do with a run, for the combination it proves.
type Admission struct {
	CredentialIssuingPath string `json:"credentialIssuingPath"`
	WorkerPoolCloud       string `json:"workerPoolCloud"`
	RunDeploysIntoCloud   string `json:"runDeploysIntoCloud"`
	RelyingParty          string `json:"relyingParty"`
	// Expect is granted for a run the relying party admitted and refused
	// for one it refused.
	Expect      string `json:"expect"`
	Run         string `json:"run"`
	ValueSHA256 string `json:"valueSHA256"` //nolint:tagliatelle // the steps' key
}

// CombinationRecord is one entry of combinations.json.
type CombinationRecord struct {
	CredentialIssuingPath string `json:"credentialIssuingPath"`
	WorkerPoolCloud       string `json:"workerPoolCloud"`
	RunDeploysIntoCloud   string `json:"runDeploysIntoCloud"`
	Outcome               string `json:"outcome"`
}

// String is the combination as an error and the summary name it.
func (c CombinationRecord) String() string {
	return c.CredentialIssuingPath + " on " + c.WorkerPoolCloud + " into " + c.RunDeploysIntoCloud
}

// AuditOutcome is one entry of audit.json: a proven combination into a
// cloud that keeps audit records, what its records are matched by, and
// what the wait found.
type AuditOutcome struct {
	CombinationRecord
	// Matches are the strings a record names when it is this
	// combination's: the granted runs' IDs, the locator of the value they
	// read and, where a run's own token names its stack, that stack.
	Matches []string               `json:"matches"`
	Records []provider.AuditRecord `json:"records"`
	Error   string                 `json:"error,omitempty"`
}

// readAdmissions reads admissions.json in directory: none when the steps
// wrote none, an error when it is not a list of admissions.
func readAdmissions(directory string) ([]Admission, error) {
	raw, err := os.ReadFile(filepath.Join(directory, AdmissionsFile)) //nolint:gosec // the capability profile's own directory
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrRun, AdmissionsFile, err)
	}
	var out []Admission
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%w: %s is not a list of admissions: %w", ErrRun, AdmissionsFile, err)
	}
	return out, nil
}

// record is the combination c as combinations.json names it.
func record(c capabilityprofile.Combination) CombinationRecord {
	return CombinationRecord{
		CredentialIssuingPath: c[capabilityprofile.DimensionCredentialIssuingPath],
		WorkerPoolCloud:       c[capabilityprofile.DimensionWorkerPoolCloud],
		RunDeploysIntoCloud:   c[capabilityprofile.DimensionRunDeploysIntoCloud],
	}
}

// matches reports whether a is c's.
func (c CombinationRecord) matches(a Admission) bool {
	return a.CredentialIssuingPath == c.CredentialIssuingPath && a.WorkerPoolCloud == c.WorkerPoolCloud &&
		a.RunDeploysIntoCloud == c.RunDeploysIntoCloud
}

// granting is the relying party of parties that a granted admission a of
// c names and whose value a's hash is: one of c's cloud and path, of c's
// worker pool cloud or of every one, that expects to grant.
func (c CombinationRecord) granting(a Admission, parties []deployment.RelyingParty) (deployment.RelyingParty, bool) {
	i := slices.IndexFunc(parties, func(rp deployment.RelyingParty) bool {
		return rp.Name == a.RelyingParty && rp.Cloud == c.RunDeploysIntoCloud && rp.CredentialIssuingPath == c.CredentialIssuingPath &&
			(rp.WorkerPoolCloud == "" || rp.WorkerPoolCloud == c.WorkerPoolCloud) && rp.Expect == deployment.ExpectGranted &&
			rp.Value.SHA256 == a.ValueSHA256
	})
	if i < 0 {
		return deployment.RelyingParty{}, false
	}
	return parties[i], true
}

// combinations is one record per combination of combos: proven when
// admissions hold a granted admission whose value hash is its granting
// relying party's and a refused one, and otherwise missing; and, for
// each proven one, the granted admissions and the relying parties they
// read.
func combinations(combos []capabilityprofile.Combination, admissions []Admission, parties []deployment.RelyingParty) []CombinationRecord {
	out := make([]CombinationRecord, 0, len(combos))
	for _, combo := range combos {
		c := record(combo)
		granted := slices.ContainsFunc(admissions, func(a Admission) bool {
			_, ok := c.granting(a, parties)
			return c.matches(a) && a.Expect == deployment.ExpectGranted && ok
		})
		refused := slices.ContainsFunc(admissions, func(a Admission) bool { return c.matches(a) && a.Expect == deployment.ExpectRefused })
		c.Outcome = OutcomeMissing
		if granted && refused {
			c.Outcome = OutcomeProven
		}
		out = append(out, c)
	}
	return out
}

// federationEvidence writes combinations.json and audit.json in
// directory once the FederationProfile d's tests ended, and returns the
// notes of the combinations whose audit record is still pending. It
// fails naming every combination that is not proven.
func (w *wholeRun) federationEvidence(ctx context.Context, j journal.Deployment, d capabilityprofile.Definition, directory string, since time.Time) ([]string, error) {
	admissions, err := readAdmissions(directory)
	if err != nil {
		return nil, err
	}
	records := combinations(d.Combinations(w.o.Dimensions), admissions, w.manifest.RelyingParties)
	if err := journal.WriteJSON(filepath.Join(directory, CombinationsFile), records); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRun, err)
	}
	audits := w.audit(ctx, j, records, admissions, since)
	if err := journal.WriteJSON(filepath.Join(directory, AuditFile), publicAudits(audits, w.p.publicRedactor(w.r.Directory, &j))); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRun, err)
	}
	var notes, missing []string
	for _, a := range audits {
		if a.Outcome == AuditPending {
			notes = append(notes, AuditPending+": "+a.String())
		}
	}
	for _, r := range records {
		if r.Outcome == OutcomeMissing {
			missing = append(missing, r.String())
		}
	}
	if len(missing) > 0 {
		return notes, fmt.Errorf("%w: %d of %d are missing: %s; %s lists them", ErrCombinationsMissing, len(missing), len(records),
			strings.Join(missing, ", "), CombinationsFile)
	}
	return notes, nil
}

// publicAudits are audits without the identifiers of the clouds' accounts,
// since audit.json leaves the runner of a public repository. Only what a
// cloud or its root wrote is redacted: a project's ID may be a word of a
// credential issuing path.
func publicAudits(audits []AuditOutcome, r *evidence.Redactor) []AuditOutcome {
	out := slices.Clone(audits)
	for i := range out {
		a := &out[i]
		a.Error = r.Scrub(a.Error)
		a.Matches, a.Records = slices.Clone(a.Matches), slices.Clone(a.Records)
		for k := range a.Matches {
			a.Matches[k] = r.Scrub(a.Matches[k])
		}
		for k := range a.Records {
			rec := &a.Records[k]
			rec.Run, rec.Event, rec.Principal = r.Scrub(rec.Run), r.Scrub(rec.Event), r.Scrub(rec.Principal)
		}
	}
	return out
}

// auditClouds are the run-deploys-into clouds whose audit logs record a
// relying party's use; azure keeps none a run can read, so its
// combinations rest on the value-hash proof alone.
var auditClouds = []string{provider.CloudAWS, provider.CloudGCP}

// audit waits up to the platform's audit bound for one audit record of
// each proven combination into an auditClouds cloud, reading each cloud
// once a round with every pending combination's matches, since the
// profile's tests started, and printing after each round how many are
// still pending. A combination still without a record when the wait ends
// is AuditPending; a read that fails keeps its combinations pending with
// the error, and a cloud whose read fails the same way however often it
// is asked is not read again, so the wait ends once no cloud that can
// still be read has a pending combination.
func (w *wholeRun) audit(ctx context.Context, j journal.Deployment, records []CombinationRecord, admissions []Admission, since time.Time) []AuditOutcome {
	out := []AuditOutcome{}
	for _, r := range records {
		if r.Outcome != OutcomeProven || !slices.Contains(auditClouds, r.RunDeploysIntoCloud) {
			continue
		}
		a := AuditOutcome{CombinationRecord: r, Records: []provider.AuditRecord{}}
		a.Outcome = AuditPending
		for _, ad := range admissions {
			rp, ok := r.granting(ad, w.manifest.RelyingParties)
			if !r.matches(ad) || ad.Expect != deployment.ExpectGranted || !ok {
				continue
			}
			a.Matches = append(a.Matches, ad.Run, rp.Value.Locator)
			// A run's own token names the stack in its subject and not the
			// run, so its records are the run's by the relying party's stack.
			if r.CredentialIssuingPath == capabilityprofile.CredentialIssuingPathOIDCToken {
				a.Matches = append(a.Matches, rp.Stack)
			}
		}
		slices.Sort(a.Matches)
		a.Matches = slices.Compact(a.Matches)
		out = append(out, a)
	}
	deadline := w.p.now().Add(w.p.auditBound())
	unreadable, told := map[string]bool{}, map[string]bool{}
	for {
		awaited := w.readAudit(ctx, j, out, since, unreadable, told)
		left := deadline.Sub(w.p.now())
		if awaited == 0 || left <= 0 {
			return out
		}
		w.line(fmt.Sprintf("audit records: %d of %d proven combinations pending, reading again for up to %s",
			awaited, len(out), left.Round(time.Second)))
		if err := sleepUntil(ctx, min(w.p.auditInterval(), deadline.Sub(w.p.now()))); err != nil {
			return out
		}
	}
}

// readAudit reads the audit records of each cloud not in unreadable once
// for its pending outcomes, recording each record against the outcomes
// it matches, and answers how many outcomes are still pending in a cloud
// that can be read again. A cloud whose read fails with a
// permanentAuditError joins unreadable; of one a later read may answer,
// the first error is printed and the cloud joins told.
func (w *wholeRun) readAudit(ctx context.Context, j journal.Deployment, out []AuditOutcome, since time.Time, unreadable, told map[string]bool) int {
	awaited := 0
	for _, cloud := range auditClouds {
		if unreadable[cloud] {
			continue
		}
		var matches []string
		for _, a := range out {
			if a.RunDeploysIntoCloud == cloud && a.Outcome == AuditPending {
				matches = append(matches, a.Matches...)
			}
		}
		if len(matches) == 0 {
			continue
		}
		var got []provider.AuditRecord
		pr, err := w.p.providers().Lookup(cloud)
		if err == nil {
			var ids provider.Identifiers
			if c := j.Clouds[cloud]; c != nil {
				ids = provider.Identifiers(c.Identifiers)
			}
			got, err = pr.AuditRecords(ctx, ids, since, slices.Compact(slices.Sorted(slices.Values(matches))))
		}
		if permanentAuditError(err) {
			unreadable[cloud] = true
			w.line("audit records: the " + cloud + " audit log cannot be read, so its combinations stay pending; " + AuditFile + " holds the error")
		} else if err != nil && !told[cloud] {
			told[cloud] = true
			w.line("audit records: the " + cloud + " audit log was not read: " + err.Error())
		}
		for i := range out {
			a := &out[i]
			if a.RunDeploysIntoCloud != cloud || a.Outcome != AuditPending {
				continue
			}
			a.Error = ""
			if err != nil {
				a.Error = err.Error()
			}
			for _, r := range got {
				if slices.Contains(a.Matches, r.Run) {
					a.Records = append(a.Records, r)
				}
			}
			if len(a.Records) > 0 {
				a.Outcome = AuditRecorded
				continue
			}
			if !unreadable[cloud] {
				awaited++
			}
		}
	}
	return awaited
}

// permanentAuditError reports whether a read of a cloud's audit records
// failed in a way no later read changes: the cloud has no provider or
// keeps no audit record, or the run's identifiers do not name where its
// records are.
func permanentAuditError(err error) bool {
	return errors.Is(err, provider.ErrUnregistered) || errors.Is(err, provider.ErrNoAuditSource) || errors.Is(err, provider.ErrIdentifiers)
}

func (p *Platform) auditBound() time.Duration {
	if p.AuditBound > 0 {
		return p.AuditBound
	}
	return AuditBound
}

func (p *Platform) auditInterval() time.Duration {
	if p.AuditInterval > 0 {
		return p.AuditInterval
	}
	return AuditInterval
}

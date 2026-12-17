package managedcloudplatform

import (
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// labZone is the test DNS zone the hosting inputs name.
const labZone = "zone.example.test"

// serverImage is a server image pinned by digest.
var serverImage = "ghcr.io/weaveplatform/infraweave@sha256:" + strings.Repeat("0", 64)

// readyCall is one WaitReady the recording onboarder answered.
type readyCall struct {
	config   onboard.Config
	deadline time.Time
	called   time.Time
}

// onboardCall is one Onboard the recording onboarder answered.
type onboardCall struct {
	config           onboard.Config
	owner, directory string
}

// recordingOnboarder records what the run asked of onboarding. Onboard
// journals each of partial, then fails with fail or returns the last one
// onboarded; Offboard fails with offboardErr, and records an event in
// events when it is set.
type recordingOnboarder struct {
	mu          sync.Mutex
	ready       []readyCall
	onboarded   []onboardCall
	offboarded  []offboardCall
	readyErr    error
	partial     []onboard.Record
	fail        error
	offboardErr error
	events      *events
	// leftovers and leftoversErr are what Leftovers answers; looked records
	// each key file and run space it was asked about.
	leftovers    []string
	leftoversErr error
	looked       []string
	// leaked, when set, is what Offboard records as left by gherkin
	// feature scenarios before it deletes them, failing with
	// onboard.ErrLeftovers once it has.
	leaked []string
}

func (o *recordingOnboarder) WaitReady(_ context.Context, c onboard.Config, deadline time.Time) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ready = append(o.ready, readyCall{config: c, deadline: deadline, called: time.Now()})
	return o.readyErr
}

func (o *recordingOnboarder) Onboard(_ context.Context, c onboard.Config, owner, directory string, j func(onboard.Record) error) (onboard.Record, error) {
	o.mu.Lock()
	o.onboarded = append(o.onboarded, onboardCall{config: c, owner: owner, directory: directory})
	partial, fail := o.partial, o.fail
	o.mu.Unlock()
	var last onboard.Record
	for _, r := range partial {
		last = r
		if err := j(r); err != nil {
			return last, err
		}
	}
	if fail != nil {
		return last, fail
	}
	last.Status = onboard.StatusOnboarded
	return last, j(last)
}

// offboardCall is one Offboard the recording onboarder answered.
type offboardCall struct {
	config onboard.Config
	record onboard.Record
}

func (o *recordingOnboarder) Offboard(_ context.Context, c onboard.Config, record onboard.Record) (onboard.Offboarded, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.offboarded = append(o.offboarded, offboardCall{config: c, record: record})
	if o.events != nil {
		o.events.add("offboard")
	}
	if o.offboardErr != nil {
		return onboard.Offboarded{}, o.offboardErr
	}
	done := onboard.Offboarded{Leftovers: o.leaked}
	if o.leaked != nil {
		if err := c.RecordLeftovers(slices.Clone(o.leaked)); err != nil {
			return done, err
		}
	}
	for _, org := range record.Organizations {
		done.Absent = append(done.Absent, "organization "+org.Slug)
	}
	if len(o.leaked) > 0 {
		return done, fmt.Errorf("%w: %s", onboard.ErrLeftovers, strings.Join(o.leaked, ", "))
	}
	return done, nil
}

func (o *recordingOnboarder) Leftovers(_ context.Context, _ onboard.Config, keyFile, runSpace string) ([]string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.looked = append(o.looked, keyFile+" "+runSpace)
	return slices.Clone(o.leftovers), o.leftoversErr
}

// offboards are the Offboards the recording onboarder answered.
func (o *recordingOnboarder) offboards() []offboardCall {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]offboardCall(nil), o.offboarded...)
}

// hosting is a run of the aws hosting environment's managed cloud
// platform on the fake Terraform and the fixture roots, with the stand-in
// tunnel and services root and the recording onboarder.
type hosting struct {
	platform *Platform
	run      testinfrastructure.Run
	engine   *stages.Engine
	inputs   inputs.Cloud
	// others are the other worker pool clouds' inputs.
	others    inputs.Clouds
	release   inputs.Release
	tunnel    *standIn
	services  *host
	onboarder *recordingOnboarder
	store     runstate.Directory
	progress  *bytes.Buffer
}

func newHosting(t *testing.T) *hosting {
	t.Helper()
	tun := newStandIn(t, nil)
	services := newHost(t, nil)
	o := &recordingOnboarder{partial: []onboard.Record{
		{Status: onboard.StatusCreating, Organizations: []onboard.Organization{{Slug: "iwlab-org"}}},
		{Status: onboard.StatusCreated, Organizations: []onboard.Organization{{Slug: "iwlab-org", ID: "01JORGANIZATION00000000000"}}},
	}}
	p := platform(services, tun)
	p.Onboarder = o
	p.Environment = func(name string) (capabilityprofile.Environment, error) {
		c, err := capabilityprofile.Load()
		if err != nil {
			return capabilityprofile.Environment{}, err //nolint:wrapcheck // the test reports the catalogue's error
		}
		env, err := c.Environment(name)
		return fake.Environment(env), err //nolint:wrapcheck // the test reports the catalogue's error
	}
	r := cloudRun(t)
	store := runstate.Directory(t.TempDir())
	j, err := stages.Create(t.Context(), r.Directory, &journal.Deployment{
		Owner: r.Owner, HostingEnvironment: r.Suite.HostingEnvironment, Terraform: "terraform", WorkflowRun: "local",
		ExpiresAt: time.Now().Add(time.Hour).UTC().Truncate(time.Second),
	}, []stages.Stage{
		{Role: capabilityprofile.RootRunnerServices, Root: localdockerservices.DefaultRoot},
		{Role: capabilityprofile.RootHostingDeployment, Root: fake.Root(fake.RootHosting)},
	}, store)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	redactor := &evidence.Redactor{}
	e := &stages.Engine{
		Terraform: "terraform", Root: "repository", Directory: r.Directory,
		Processes: command.NewProcesses(&fake.Terraform{Cloud: &fake.Cloud{Directory: t.TempDir()}}),
		Journal:   j, Store: store, Redactor: redactor, Progress: evidence.NewProgress(&out, redactor),
		Bounds: capabilityprofile.Bounds{ProvisionSeconds: 60, ReadinessSeconds: 1200},
	}
	raw, err := json.Marshal(map[string]any{
		"cloud":   map[string]string{fake.AccountKey: "run-account"},
		"cluster": map[string]any{"cluster": map[string]string{"mode": "create"}},
		"deployment": map[string]any{
			"cluster": map[string]string{"mode": "create"},
			"pools":   []any{map[string]any{"resource_name": "stable", "mode": "Managed", "capacity": 1}},
		},
		"hosting": map[string]any{"zone_name": labZone, "provider_name": "aws"},
	})
	if err != nil {
		t.Fatal(err)
	}
	in, err := inputs.Parse(raw, r.Suite.HostingEnvironment, true, fake.New(r.Suite.HostingEnvironment, nil).IdentifierKeys())
	if err != nil {
		t.Fatal(err)
	}
	return &hosting{
		platform: p, run: r, engine: e, inputs: in, release: inputs.Release{ServerImage: serverImage},
		tunnel: tun, services: services, onboarder: o, store: store, progress: &out,
	}
}

// host brings the deployment up, stopping its identity provider when the
// test ends.
func (h *hosting) host(t *testing.T) (hosted, error) {
	t.Helper()
	clouds := inputs.Clouds{h.run.Suite.HostingEnvironment: h.inputs}
	maps.Copy(clouds, h.others)
	got, err := h.platform.host(t.Context(), h.run, h.engine, clouds, h.release)
	if got.IdentityProvider != nil {
		t.Cleanup(func() { _ = got.IdentityProvider.Stop(context.Background()) })
	}
	return got, err
}

func (h *hosting) domain() string { return inputs.DomainName(h.run.Owner, labZone) }

func (h *hosting) secrets(t *testing.T) Secrets {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(h.run.Directory, SecretsFile))
	if err != nil {
		t.Fatal(err)
	}
	var s Secrets
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (h *hosting) variables(t *testing.T) (map[string]json.RawMessage, []byte) {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(h.run.Directory, "hosting", terraform.VariablesFile))
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]json.RawMessage
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v, raw
}

func (h *hosting) journal(t *testing.T) (*journal.Deployment, []byte) {
	t.Helper()
	d, err := journal.Read(h.run.Directory)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(h.run.Directory, journal.File))
	if err != nil {
		t.Fatal(err)
	}
	return d, raw
}

func TestUnitHostAppliesTheDerivedDomainAndTheHashedOperatorKey(t *testing.T) {
	h := newHosting(t)
	got, err := h.host(t)
	if err != nil {
		t.Fatal(err)
	}
	creds := h.secrets(t)
	v, _ := h.variables(t)
	var domain, image string
	var keys []map[string]string
	var ownership journal.Ownership
	for name, out := range map[string]any{"domain_name": &domain, "image": &image, "operator_keys": &keys, "ownership": &ownership} {
		if err := json.Unmarshal(v[name], out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	sum := sha256.Sum256([]byte(creds.Operator.Secret))
	if domain != h.domain() || !strings.HasSuffix(domain, "."+labZone) {
		t.Errorf("domain_name %q; want %q", domain, h.domain())
	}
	if len(keys) != 1 || keys[0]["id"] != creds.Operator.ID || keys[0]["secret_sha256"] != hex.EncodeToString(sum[:]) || len(keys[0]) != 2 {
		t.Errorf("operator_keys %v", keys)
	}
	if image != serverImage || ownership.Owner != h.run.Owner || ownership.HostingEnvironment != "aws" {
		t.Errorf("image %q, ownership %+v", image, ownership)
	}
	if _, ok := v["zone_name"]; ok || string(v["provider_name"]) != `"aws"` {
		t.Errorf("the inputs' hosting object reached the root as %v", v)
	}
	for _, name := range []string{"idp", "idp_image"} {
		if _, ok := v[name]; ok {
			t.Errorf("the variables set %s", name)
		}
	}
	dex, _ := h.services.variables["dex"].(map[string]any)
	if dex["redirect_uri"] != "https://"+h.domain()+"/auth/oidc/callback" {
		t.Errorf("Dex's redirect URI %v", dex["redirect_uri"])
	}
	if got.Platform.PublicURL != "https://"+h.domain() {
		t.Errorf("the platform's public URL %q", got.Platform.PublicURL)
	}
	d, _ := h.journal(t)
	aws := d.Clouds["aws"]
	var platform PlatformOutput
	if err := json.Unmarshal(aws.Platform, &platform); err != nil || platform != got.Platform {
		t.Errorf("the journal's platform %s: %v", aws.Platform, err)
	}
	if len(aws.PlatformInventory) != 1 || !strings.Contains(string(aws.PlatformInventory[0]), "platform/"+h.run.Owner) {
		t.Errorf("the journal's platform inventory %s", aws.PlatformInventory)
	}
	if aws.Stages[string(capabilityprofile.RootHostingDeployment)] != stages.StatusApplied {
		t.Errorf("the hosting stage is %q", aws.Stages[string(capabilityprofile.RootHostingDeployment)])
	}
}

func TestUnitHostNeverWritesASecretIntoVariables(t *testing.T) {
	h := newHosting(t)
	if _, err := h.host(t); err != nil {
		t.Fatal(err)
	}
	creds := h.secrets(t)
	_, variables := h.variables(t)
	_, recorded := h.journal(t)
	stored, err := repofiles.Read(
		t,
		filepath.Join(string(h.store), filepath.FromSlash(runstate.StageKey(h.run.Owner, "", string(capabilityprofile.RootHostingDeployment))), terraform.VariablesFile),
	)
	if err != nil {
		t.Fatal(err)
	}
	mirrored, err := repofiles.Read(t, filepath.Join(string(h.store), filepath.FromSlash(runstate.JournalKey(h.run.Owner))))
	if err != nil {
		t.Fatal(err)
	}
	generated := map[string]string{
		"operator secret": creds.Operator.Secret, "break-glass password": creds.BreakGlass.Password,
		"break-glass hash": creds.BreakGlass.Hash, "client secret": creds.IDP.ClientSecret,
		"user password": creds.IDP.UserPassword, "user password bcrypt": creds.IDP.UserPasswordBcrypt,
	}
	for where, text := range map[string]string{
		"the variables file": string(variables), "the stored variables": string(stored), "the journal": string(recorded),
		"the mirrored journal": string(mirrored), "the progress": h.progress.String(),
	} {
		for name, value := range generated {
			if value == "" || strings.Contains(text, value) {
				t.Errorf("%s holds the %s", where, name)
			}
		}
	}
	for name, value := range generated {
		if name == "break-glass hash" || name == "user password bcrypt" {
			continue
		}
		if redacted := h.engine.Redactor.Redact("x" + value + "x"); strings.Contains(redacted, value) {
			t.Errorf("the run's redactor leaves the %s", name)
		}
	}
}

func TestUnitAFailedHashNamesNoPassword(t *testing.T) {
	// bcrypt refuses a password longer than 72 bytes.
	long := strings.Repeat("s3cret-password", 6)
	for _, c := range []struct{ scheme, secret string }{{password.Bcrypt, long}, {"unknown", "s3cret-password"}, {password.PBKDF2, ""}} {
		_, err := hash(c.scheme, c.secret)
		if !errors.Is(err, ErrSecrets) || !strings.Contains(err.Error(), c.scheme) {
			t.Errorf("hash(%s) = %v", c.scheme, err)
			continue
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("the %s failure names the password: %v", c.scheme, err)
		}
	}
	got, err := hash(password.Bcrypt, "s3cret-password")
	if err != nil || bcrypt.CompareHashAndPassword([]byte(got), []byte("s3cret-password")) != nil {
		t.Errorf("hash(bcrypt) = %q, %v", got, err)
	}
}

func TestUnitHostRefusesAPlatformOutputOfAnotherOwner(t *testing.T) {
	const owner, domain = "iw-lab-0123456789abcdef0123456789abcdef", "abc.zone.example.test"
	good := map[string]any{"schema": 1, "kind": "platform", "owner": owner, "hosting_environment": "aws", "public_url": "https://" + domain}
	for name, change := range map[string]func(map[string]any){
		"another owner":               func(o map[string]any) { o["owner"] = "iw-lab-ffffffffffffffffffffffffffffffff" },
		"another hosting environment": func(o map[string]any) { o["hosting_environment"] = "gcp" },
		"another schema":              func(o map[string]any) { o["schema"] = 2 },
		"another kind":                func(o map[string]any) { o["kind"] = "worker-cluster" },
		"no owner":                    func(o map[string]any) { delete(o, "owner") },
	} {
		o := map[string]any{}
		for k, v := range good {
			o[k] = v
		}
		change(o)
		raw, _ := json.Marshal(o)
		if _, err := checkPlatform(raw, owner, "aws", domain); !errors.Is(err, ErrHosting) {
			t.Errorf("%s: accepted %s", name, raw)
		}
	}
	if _, err := checkPlatform(json.RawMessage(`[]`), owner, "aws", domain); !errors.Is(err, ErrHosting) {
		t.Error("accepted a list")
	}
	raw, _ := json.Marshal(good)
	if _, err := checkPlatform(raw, owner, "aws", domain); err != nil {
		t.Errorf("refused the run's own platform output: %v", err)
	}
}

func TestUnitHostRefusesAPublicURLThatIsNotTheDerivedOrigin(t *testing.T) {
	const owner, domain = "iw-lab-0123456789abcdef0123456789abcdef", "abc.zone.example.test"
	for _, u := range []string{
		"http://" + domain, "https://" + domain + "/", "https://" + domain + "/api", "https://" + domain + "?a=b",
		"https://" + domain + "#top", "https://user:pass@" + domain, "https://" + domain + ":8443",
		"https://other.zone.example.test", "https://" + domain + ".", "HTTPS://" + domain, "",
	} {
		raw, _ := json.Marshal(map[string]any{"schema": 1, "kind": "platform", "owner": owner, "hosting_environment": "aws", "public_url": u})
		_, err := checkPlatform(raw, owner, "aws", domain)
		if !errors.Is(err, ErrHosting) {
			t.Errorf("accepted public_url %q", u)
			continue
		}
		if parsed, perr := url.Parse(u); perr == nil && parsed.User != nil && strings.Contains(err.Error(), "pass") {
			t.Errorf("the refusal quotes the URL's credentials: %v", err)
		}
	}
}

func TestUnitHostWaitsNoLongerThanTheReadinessBound(t *testing.T) {
	h := newHosting(t)
	before := time.Now()
	if _, err := h.host(t); err != nil {
		t.Fatal(err)
	}
	bound := time.Duration(h.engine.Bounds.ReadinessSeconds) * time.Second
	if len(h.onboarder.ready) != 1 {
		t.Fatalf("WaitReady ran %d times", len(h.onboarder.ready))
	}
	call := h.onboarder.ready[0]
	if call.deadline.Before(before.Add(bound)) || call.deadline.After(call.called.Add(bound)) {
		t.Errorf("the deadline %s is not the readiness bound %s from the wait's start %s", call.deadline, bound, call.called)
	}
	if !strings.Contains(h.progress.String(), "(bound "+evidence.Duration(bound)+")") {
		t.Errorf("the progress does not name the bound:\n%s", h.progress)
	}

	unready := newHosting(t)
	unready.onboarder.readyErr = &onboard.Refused{Step: "platform readiness"}
	got, err := unready.host(t)
	if !errors.Is(err, ErrHosting) || !strings.Contains(err.Error(), "platform readiness failed") {
		t.Fatalf("an unready deployment hosted: %v", err)
	}
	if len(unready.onboarder.onboarded) != 0 || got.IdentityProvider == nil {
		t.Errorf("onboarded %d times; identity provider %v", len(unready.onboarder.onboarded), got.IdentityProvider)
	}
	if _, err := os.Stat(filepath.Join(unready.run.Directory, OnboardingDirectory)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an unready deployment has an onboarding directory: %v", err)
	}
}

func TestUnitHostJournalsThePartialOnboardingRecord(t *testing.T) {
	h := newHosting(t)
	h.onboarder.fail = &onboard.Refused{Step: "break-glass sign-in", Status: 401}
	got, err := h.host(t)
	if !errors.Is(err, ErrHosting) || !strings.Contains(err.Error(), "break-glass sign-in answered 401") {
		t.Fatalf("a failed onboarding hosted: %v", err)
	}
	partial := h.onboarder.partial[len(h.onboarder.partial)-1]
	d, _ := h.journal(t)
	var recorded onboard.Record
	if err := json.Unmarshal(d.Clouds["aws"].Onboarding, &recorded); err != nil {
		t.Fatal(err)
	}
	if recorded.Status != onboard.StatusCreated || len(recorded.Organizations) != 1 || recorded.Organizations[0].ID != partial.Organizations[0].ID {
		t.Errorf("the journal's onboarding %+v; want %+v", recorded, partial)
	}
	if got.Record.Status != onboard.StatusCreated || got.IdentityProvider == nil || got.Config.Platform.PublicURL == "" {
		t.Errorf("a failed onboarding returned %+v", got)
	}
	if err := got.IdentityProvider.Healthy(t.Context()); err != nil {
		t.Errorf("Dex stopped after a failed onboarding, which offboarding signs in through: %v", err)
	}
}

func TestUnitHostOnboardsThroughTheTunnelIssuer(t *testing.T) {
	h := newHosting(t)
	got, err := h.host(t)
	if err != nil {
		t.Fatal(err)
	}
	creds := h.secrets(t)
	if len(h.onboarder.onboarded) != 1 {
		t.Fatalf("onboarded %d times", len(h.onboarder.onboarded))
	}
	for name, c := range map[string]onboard.Config{"readiness": h.onboarder.ready[0].config, "onboarding": h.onboarder.onboarded[0].config} {
		if c.Platform.Issuer != h.tunnel.server.URL || c.Platform.Issuer != got.IdentityProvider.Issuer {
			t.Errorf("%s's issuer %q; the tunnel's is %q", name, c.Platform.Issuer, h.tunnel.server.URL)
		}
		if c.Platform.PublicURL != "https://"+h.domain() || c.RootCAs != nil || c.Dial != nil {
			t.Errorf("%s reaches %q with roots %v and a dialer %t", name, c.Platform.PublicURL, c.RootCAs, c.Dial != nil)
		}
		if c.Secrets != creds.onboarding() || c.Secrets.ClientID != "infraweave-lab" || c.Secrets.UserEmail != "lab-user@example.com" {
			t.Errorf("%s authenticates with other credentials than the run's", name)
		}
	}
	call := h.onboarder.onboarded[0]
	if call.owner != h.run.Owner || call.directory != filepath.Join(h.run.Directory, OnboardingDirectory) {
		t.Errorf("onboarded %q into %q", call.owner, call.directory)
	}
	if info, err := os.Stat(call.directory); err != nil || !info.IsDir() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		t.Errorf("the onboarding directory %v, %v", info, err)
	}
	if got.Record.Status != onboard.StatusOnboarded {
		t.Errorf("the record %+v", got.Record)
	}
	d, _ := h.journal(t)
	var recorded onboard.Record
	if err := json.Unmarshal(d.Clouds["aws"].Onboarding, &recorded); err != nil || recorded.Status != onboard.StatusOnboarded {
		t.Errorf("the journal's onboarding %s: %v", d.Clouds["aws"].Onboarding, err)
	}
}

func TestUnitSecretsFileIsPrivateAndWrittenOnce(t *testing.T) {
	dir := t.TempDir()
	s, err := generateSecrets(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, SecretsFile)
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("%s: %v, %v", SecretsFile, info, err)
	}
	written, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	var read Secrets
	if err := json.Unmarshal(written, &read); err != nil || read != s {
		t.Errorf("the file holds %+v, %v; generated %+v", read, err, s)
	}
	if !regexp.MustCompile(`^[0-7][0-9A-HJKMNP-TV-Z]{25}$`).MatchString(s.Operator.ID) {
		t.Errorf("the operator key's ID %q is no ULID", s.Operator.ID)
	}
	seen := map[string]bool{}
	for _, v := range []string{s.Operator.Secret, s.BreakGlass.Password, s.IDP.ClientSecret, s.IDP.UserPassword} {
		if !regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`).MatchString(v) || seen[v] {
			t.Errorf("a secret %q is not 32 fresh random bytes in base64url", v)
		}
		seen[v] = true
	}
	if s.BreakGlass.Login != onboard.BreakGlassLogin || !strings.HasPrefix(s.BreakGlass.Hash, "$pbkdf2-sha256$") {
		t.Errorf("the break-glass credential %q, hash %q", s.BreakGlass.Login, s.BreakGlass.Hash)
	}
	if bcrypt.CompareHashAndPassword([]byte(s.IDP.UserPasswordBcrypt), []byte(s.IDP.UserPassword)) != nil {
		t.Error("the test user's bcrypt hash does not match its password")
	}
	if cost, err := bcrypt.Cost([]byte(s.IDP.UserPasswordBcrypt)); err != nil || cost != password.BcryptCost {
		t.Errorf("bcrypt cost %d, %v", cost, err)
	}
	if _, err := generateSecrets(dir); !errors.Is(err, ErrSecrets) {
		t.Errorf("a second generation = %v", err)
	}
	if again, err := repofiles.Read(t, path); err != nil || !bytes.Equal(again, written) {
		t.Errorf("a second generation replaced %s: %v", SecretsFile, err)
	}
	if _, err := generateSecrets(filepath.Join(dir, "missing")); !errors.Is(err, ErrSecrets) {
		t.Errorf("generated into a missing directory: %v", err)
	}
}

// The real generation hashes each password with its scheme: the PBKDF2 hash
// recomputes from its break-glass password and bcrypt accepts the test user's
// password, neither accepting the other's. Every other test of a hosting
// reuses one generation.
func TestUnitGeneratedSecretsHashesVerifyAgainstTheirPasswords(t *testing.T) {
	s, err := generateSecrets(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if !pbkdf2Verifies(t, s.BreakGlass.Hash, s.BreakGlass.Password) || pbkdf2Verifies(t, s.BreakGlass.Hash, s.IDP.UserPassword) {
		t.Errorf("the PBKDF2 hash %q does not verify the break-glass password alone", s.BreakGlass.Hash)
	}
	if bcrypt.CompareHashAndPassword([]byte(s.IDP.UserPasswordBcrypt), []byte(s.IDP.UserPassword)) != nil ||
		bcrypt.CompareHashAndPassword([]byte(s.IDP.UserPasswordBcrypt), []byte(s.BreakGlass.Password)) == nil {
		t.Error("the bcrypt hash does not verify the test user's password alone")
	}
}

// pbkdf2Verifies recomputes the PBKDF2-HMAC-SHA256 key of secret from the
// iterations and salt of hash, in $pbkdf2-sha256$i=<n>$<salt>$<key> with
// unpadded standard base64, and compares it with the key.
func pbkdf2Verifies(t *testing.T, hash, secret string) bool {
	t.Helper()
	parts := strings.Split(strings.TrimPrefix(hash, "$pbkdf2-sha256$i="), "$")
	if len(parts) != 3 {
		t.Fatalf("hash %q is not $pbkdf2-sha256$i=<iterations>$<salt>$<key>", hash)
	}
	iterations, err := strconv.Atoi(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	key, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	got, err := pbkdf2.Key(sha256.New, secret, salt, iterations, len(key))
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(got, key)
}

func TestUnitHostRecordsTheIssuerAndTheServicesStage(t *testing.T) {
	h := newHosting(t)
	got, err := h.host(t)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := h.journal(t)
	if d.Issuer != h.tunnel.server.URL || d.Issuer != got.IdentityProvider.Issuer {
		t.Errorf("the journal's issuer %q; the tunnel's is %q", d.Issuer, h.tunnel.server.URL)
	}
	if status := d.Clouds["aws"].Stages[string(capabilityprofile.RootRunnerServices)]; status != stages.StatusApplied {
		t.Errorf("the services stage is %q", status)
	}

	// A services root without readiness.json may still own what it
	// applied.
	if err := os.Remove(filepath.Join(h.run.Directory, ServicesDirectory, localdockerservices.ReadinessFile)); err != nil {
		t.Fatal(err)
	}
	if err := h.platform.recordServices(h.run, h.engine.Journal); err != nil {
		t.Fatal(err)
	}
	d, _ = h.journal(t)
	if status := d.Clouds["aws"].Stages[string(capabilityprofile.RootRunnerServices)]; status != stages.StatusApplying {
		t.Errorf("the services stage without readiness is %q", status)
	}
	if err := os.WriteFile(filepath.Join(h.run.Directory, ServicesDirectory, journal.File), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.platform.recordServices(h.run, h.engine.Journal); !errors.Is(err, ErrHosting) {
		t.Errorf("recorded a malformed services journal: %v", err)
	}

	// A tunnel that never opens leaves no services journal: nothing is
	// recorded and nothing is applied.
	closed := newHosting(t)
	closed.tunnel.fail = errors.New("cloudflared exited")
	if _, err := closed.host(t); !errors.Is(err, ErrIdentityProvider) {
		t.Fatalf("hosted without a tunnel: %v", err)
	}
	d, _ = closed.journal(t)
	if d.Issuer != "" || d.Clouds["aws"].Stages[string(capabilityprofile.RootRunnerServices)] != stages.StatusPending ||
		d.Clouds["aws"].Stages[string(capabilityprofile.RootHostingDeployment)] != stages.StatusPending {
		t.Errorf("a run whose tunnel never opened journalled %+v", d)
	}
}

// host refuses to start over a run directory that already holds its
// secrets, and a hosting environment without a hosting-deployment root.
func TestUnitHostRefusesWhatItCannotBringUp(t *testing.T) {
	h := newHosting(t)
	if err := os.WriteFile(filepath.Join(h.run.Directory, SecretsFile), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.host(t); !errors.Is(err, ErrSecrets) || h.tunnel.opened != "" {
		t.Errorf("hosted over existing secrets: %v, tunnel %q", err, h.tunnel.opened)
	}
	none := newHosting(t)
	none.platform.Environment = func(string) (capabilityprofile.Environment, error) { return capabilityprofile.Environment{}, nil }
	if _, err := none.host(t); !errors.Is(err, ErrHosting) {
		t.Errorf("hosted without a hosting-deployment root: %v", err)
	}
	broken := newHosting(t)
	broken.platform.Environment = func(string) (capabilityprofile.Environment, error) {
		return capabilityprofile.Environment{}, errors.New("no such environment")
	}
	if _, err := broken.host(t); !errors.Is(err, ErrHosting) {
		t.Errorf("hosted without an environment: %v", err)
	}
	worker, err := inputs.Parse([]byte(`{"cloud":{"account":"run-account"},"cluster":{"cluster":{"mode":"create"}},`+
		`"deployment":{"cluster":{"mode":"create"},"pools":[{"resource_name":"stable","mode":"Managed","capacity":1}]}}`),
		"aws", false, fake.New("aws", nil).IdentifierKeys())
	if err != nil {
		t.Fatal(err)
	}
	zoneless := newHosting(t)
	zoneless.inputs = worker
	if _, err := zoneless.host(t); !errors.Is(err, ErrHosting) {
		t.Errorf("hosted from a worker pool cloud's inputs: %v", err)
	}
	failing := newHosting(t)
	ft := &fake.Terraform{Cloud: &fake.Cloud{Directory: t.TempDir()}}
	ft.FailApply(fake.RootHosting)
	failing.engine.Processes = command.NewProcesses(ft)
	if _, err := failing.host(t); !errors.Is(err, ErrHosting) || len(failing.onboarder.ready) != 0 {
		t.Errorf("a failed apply hosted: %v", err)
	}
}

// Without an Onboarder the platform onboards through the onboard package,
// which reaches the deployment's public URL.
func TestUnitHostOnboardsThroughTheOnboardPackageByDefault(t *testing.T) {
	r := chi.NewRouter()
	var asked []string
	var mu sync.Mutex
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		asked = append(asked, req.Method+" "+req.URL.Path)
		mu.Unlock()
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	})
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	o := (&Platform{}).onboarder()
	c := onboard.Config{Platform: onboard.Platform{PublicURL: server.URL, Issuer: server.URL}}
	if err := o.WaitReady(t.Context(), c, time.Now()); err == nil {
		t.Error("an unavailable deployment read as ready")
	}
	if _, err := o.Onboard(t.Context(), c, "iw-lab-0123456789abcdef0123456789abcdef", t.TempDir(), nil); err == nil {
		t.Error("onboarded an unavailable deployment")
	}
	if _, err := o.Offboard(t.Context(), c, onboard.Record{}); err == nil {
		t.Error("offboarded an unavailable deployment")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) < 3 || asked[0] != "GET /.well-known/openid-configuration" {
		t.Errorf("the deployment was asked %v", asked)
	}
	var nothing Secrets
	nothing.redact(nil)
}

// An onboarding directory already there is never reused: onboarding
// creates each key file new.
func TestUnitHostRefusesAnExistingOnboardingDirectory(t *testing.T) {
	h := newHosting(t)
	if err := os.Mkdir(filepath.Join(h.run.Directory, OnboardingDirectory), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := h.host(t); !errors.Is(err, ErrHosting) || len(h.onboarder.onboarded) != 0 {
		t.Errorf("onboarded into an existing directory: %v", err)
	}
}

func TestUnitHostRetainsTheServicesSectionForAttach(t *testing.T) {
	h := newHosting(t)
	if _, ok := h.platform.attachedServices(h.run.Owner); ok {
		t.Fatal("services are held before the identity provider started")
	}
	got, err := h.host(t)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := h.platform.attachedServices(h.run.Owner)
	if !ok || s.Dex == nil || s.Dex.Issuer != got.IdentityProvider.Issuer {
		t.Errorf("held services: %+v %t", s, ok)
	}
}

// The platform's own Onboarder looks for leftovers through the onboard
// package, which reads the key file before it calls the deployment.
func TestUnitThePackageOnboarderReadsTheLeftoverKeyFileFirst(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "accountAdmin.json")
	if _, err := (&Platform{}).onboarder().Leftovers(t.Context(), onboard.Config{}, missing, "space-1"); !errors.Is(err, onboard.ErrKeyFile) {
		t.Errorf("Leftovers = %v; want the missing key file refused", err)
	}
}

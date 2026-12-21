package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

const (
	manifestIssuer    = "https://dex-issuer.example.test"
	manifestPublicURL = "https://aws.zone.example.test"
)

// manifestFixture is a finished run of the aws hosting environment's
// managed cloud platform: its journal, its onboarding key files and the
// runner's services this process started.
type manifestFixture struct {
	platform *Platform
	run      testinfrastructure.Run
	journal  journal.Deployment
	clouds   map[string]*fake.Cloud
}

func newManifestFixture(t *testing.T) *manifestFixture {
	t.Helper()
	r := cloudRun(t)
	keys := filepath.Join(r.Directory, OnboardingDirectory)
	if err := os.Mkdir(keys, 0o700); err != nil {
		t.Fatal(err)
	}
	files := slices.Collect(maps.Values(onboard.KeyFiles(keys)))
	for _, cloud := range r.Suite.WorkerPoolClouds {
		if err := os.Mkdir(filepath.Join(r.Directory, cloud), 0o700); err != nil {
			t.Fatal(err)
		}
		files = append(files, filepath.Join(r.Directory, cloud, KubeconfigFile))
	}
	for _, file := range files {
		if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pki := filepath.Join(t.TempDir(), "pki")
	f := &manifestFixture{platform: &Platform{}, run: r, clouds: map[string]*fake.Cloud{}}
	f.platform.attach(r.Owner, deployment.Services{
		CapabilityProfile: r.Suite.ID(),
		Postgres:          deployment.Postgres{Container: strings.Repeat("a", 64), DSN: "postgres://infraweave:infraweave@127.0.0.1:5432/infraweave?sslmode=disable"},
		ObjectStore:       deployment.ObjectStore{Container: strings.Repeat("b", 64), Endpoint: "http://127.0.0.1:9000"},
		Gitea:             deployment.Gitea{Container: strings.Repeat("c", 64), URL: "https://127.0.0.1:3000", CAFile: filepath.Join(pki, "gitea-ca.pem")},
		Dex:               &deployment.Dex{Container: strings.Repeat("e", 64), Endpoint: "https://127.0.0.1:5556", Issuer: "https://stale.example.test"},
	})
	platform, err := json.Marshal(PlatformOutput{PublicURL: manifestPublicURL})
	if err != nil {
		t.Fatal(err)
	}
	record, err := json.Marshal(onboard.Record{
		Status: onboard.StatusOnboarded, RootSpaceID: "01JR00TSPACE00000000000000", RunSpaceID: "01JRUNSPACE0000000000000000",
		Organizations: []onboard.Organization{{
			Slug: "iwlab-org", ID: "01JORGANIZATION00000000000", Accounts: []onboard.Account{{Slug: "main-account", ID: "01JACCOUNT0000000000000000"}},
			Entitlement: &onboard.Entitlement{Limit: onboard.PrivateWorkersLimit, Granted: 3, Tier: onboard.EntitledTier, Billing: true},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	sources, err := json.Marshal(manifestSources(r.Owner))
	if err != nil {
		t.Fatal(err)
	}
	f.journal = journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudPlatform, Owner: r.Owner, HostingEnvironment: "aws",
		Terraform: "terraform", Issuer: manifestIssuer, ExpiresAt: time.Now().Add(time.Hour).UTC().Truncate(time.Second),
		Clouds: map[string]*journal.Cloud{},
	}
	for _, cloud := range r.Suite.WorkerPoolClouds {
		name := ClusterNamePrefix + journal.ShortID(r.Owner)
		ids := map[string]string{fake.AccountKey: "fake-" + cloud}
		f.clouds[cloud] = &fake.Cloud{Directory: t.TempDir()}
		cluster, _ := json.Marshal(clusterRecord{ID: fake.New(cloud, nil).ClusterID(ids, name), Name: name})
		hosting, _ := json.Marshal(
			HostingRecord{Namespace: "iw-workers", NamespaceUID: "uid-" + cloud, Pools: []string{"stable"}, Capacity: 1, Identity: &deployment.WorkerIdentity{
				Provider: launcherProviders[cloud], Issuer: "https://issuer.example", Subject: "launcher-" + cloud,
				AWSPrincipalARN: "arn:aws:iam::123456789012:role/" + cloud + "-launcher",
			}},
		)
		entry := &journal.Cloud{Identifiers: ids, Cluster: cluster, Hosting: hosting}
		if cloud == "aws" {
			entry.Platform, entry.Onboarding, entry.Sources = platform, record, sources
		}
		f.journal.Clouds[cloud] = entry
	}
	return f
}

// manifestSources is the sources repository the fixture's run journals.
func manifestSources(owner string) deployment.Sources {
	name := journal.SourcesRepository(owner)
	return deployment.Sources{Provider: "github", Organization: labOrganization, Name: name, URL: "https://github.com/" + labOrganization + "/" + name + ".git"}
}

func (f *manifestFixture) attach(t *testing.T) deployment.Manifest {
	t.Helper()
	m, err := f.platform.Attach(t.Context(), f.run, f.journal)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestUnitAttachBuildsTheManifestFromTheJournalAlone(t *testing.T) {
	f := newManifestFixture(t)
	m := f.attach(t)
	if m.Schema != deployment.Schema || m.Owner != f.run.Owner || m.CapabilityProfile != "aws/cross-cloud-workers" || m.DeployedOn != "" {
		t.Errorf("envelope: %+v", m)
	}
	if m.Services == nil || m.Services.Dex == nil || m.Services.Dex.Issuer != manifestIssuer {
		t.Errorf("Dex's issuer is not the journalled tunnel issuer: %+v", m.Services)
	}
	providers := make([]string, 0, len(m.Workers))
	for _, w := range m.Workers {
		providers = append(providers, w.Provider)
		cluster := clusterRecord{}
		_ = json.Unmarshal(f.journal.Clouds[w.Provider].Cluster, &cluster)
		if w.Owner != f.run.Owner || w.CapabilityProfile != m.CapabilityProfile || w.ClusterID != cluster.ID ||
			w.Namespace != "iw-workers" || w.NamespaceUID != "uid-"+w.Provider || !slices.Equal(w.Pools, []string{"stable"}) || w.Capacity != 1 {
			t.Errorf("%s worker: %+v", w.Provider, w)
		}
	}
	if !slices.Equal(providers, []string{"aws", "azure", "gcp"}) {
		t.Errorf("workers: %v", providers)
	}
	p := m.Platform
	if p == nil || p.Provider != "aws" || p.PublicURL != manifestPublicURL || p.Organization != "iwlab-org" || p.Account != "main-account" ||
		p.RunSpace != "01JRUNSPACE0000000000000000" || p.KeyFiles[onboard.AccountAdmin] != onboard.KeyFile(filepath.Join(f.run.Directory, OnboardingDirectory), onboard.AccountAdmin) {
		t.Errorf("platform: %+v", p)
	}
	if m.Sources == nil || *m.Sources != manifestSources(f.run.Owner) {
		t.Errorf("sources: %+v", m.Sources)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deployment.Decode(raw); err != nil {
		t.Errorf("the manifest does not decode: %v", err)
	}
}

// keyPaths lists every key path of a JSON value, the elements of an array
// sharing one path.
func keyPaths(prefix string, v any, into map[string]bool) {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			into[prefix+"."+k] = true
			if k != "keyFiles" { // tenant names are data, not keys
				keyPaths(prefix+"."+k, child, into)
			}
		}
	case []any:
		for _, child := range v {
			keyPaths(prefix+"[]", child, into)
		}
	}
}

func jsonPaths(t *testing.T, raw []byte) map[string]bool {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	paths := map[string]bool{}
	keyPaths("", v, paths)
	return paths
}

func TestUnitManifestMatchesTheCommittedCloudFixturesShape(t *testing.T) {
	committed, err := repofiles.Read(t, "test/lab/deployment/testdata/manifest-cloud.json")
	if err != nil {
		t.Fatal(err)
	}
	f := newManifestFixture(t)
	f.platform.attach(f.run.Owner, func() deployment.Services { s, _ := f.platform.attachedServices(f.run.Owner); s.Dex = nil; return s }())
	raw, err := json.Marshal(f.attach(t))
	if err != nil {
		t.Fatal(err)
	}
	want, got := jsonPaths(t, committed), jsonPaths(t, raw)
	for path := range want {
		if !got[path] {
			t.Errorf("the manifest lacks %s of the committed fixture", path)
		}
	}
	for path := range got {
		// The fixture names no run space; onboarding creates one.
		if !want[path] && path != ".platform.runSpace" {
			t.Errorf("the manifest has %s, which the committed fixture lacks", path)
		}
	}
}

func TestUnitManifestNamesGCPByItsID(t *testing.T) {
	f := newManifestFixture(t)
	raw, err := json.Marshal(f.attach(t))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "google") || !strings.Contains(string(raw), `"provider":"gcp"`) {
		t.Errorf("the manifest does not name gcp by its ID: %s", raw)
	}
	if _, err := deployment.Decode(raw); err != nil {
		t.Error(err)
	}
}

func TestUnitAManifestOfAnotherOwnerIsRefused(t *testing.T) {
	f := newManifestFixture(t)
	m := f.attach(t)
	m.Owner = journal.NewOwner()
	if err := verifyManifest(m, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("another owner: %v", err)
	}
	f.journal.Owner = journal.NewOwner()
	if _, err := f.platform.Attach(t.Context(), f.run, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("attaching a journal of an owner whose services this process never started: %v", err)
	}
}

func TestUnitAManifestWithAnotherClusterIsRefused(t *testing.T) {
	f := newManifestFixture(t)
	m := f.attach(t)
	m.Workers[1].ClusterID = "another-cluster"
	if err := verifyManifest(m, f.journal); !errors.Is(err, ErrManifest) || !strings.Contains(err.Error(), "azure") {
		t.Errorf("another cluster: %v", err)
	}
}

func TestUnitAManifestMissingAWorkerPoolCloudIsRefused(t *testing.T) {
	f := newManifestFixture(t)
	m := f.attach(t)
	missing := m
	missing.Workers = slices.Clone(m.Workers[:2])
	if err := verifyManifest(missing, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("a missing cloud: %v", err)
	}
	twice := m
	twice.Workers = append(slices.Clone(m.Workers[:2]), m.Workers[1])
	if err := verifyManifest(twice, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("a cloud twice: %v", err)
	}
	delete(f.journal.Clouds, "gcp")
	f.journal.Clouds["aws"].Hosting = nil
	if _, err := f.platform.Attach(t.Context(), f.run, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("a journal without hosting: %v", err)
	}
}

func TestUnitAManifestNamingAMissingKeyFileIsRefused(t *testing.T) {
	f := newManifestFixture(t)
	m := f.attach(t)
	file := m.Platform.KeyFiles[onboard.AccountAdmin]
	if runtime.GOOS != "windows" {
		if err := os.Chmod(file, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := verifyManifest(m, f.journal); !errors.Is(err, ErrManifest) {
			t.Errorf("a key file others read: %v", err)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := verifyManifest(m, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("a missing key file: %v", err)
	}
	if _, err := f.platform.Attach(t.Context(), f.run, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("Attach hands over a manifest naming a missing key file: %v", err)
	}
	m.Platform.KeyFiles[onboard.AccountAdmin] = filepath.Dir(file)
	if err := verifyManifest(m, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("a key file that is a directory: %v", err)
	}
}

func TestUnitAManifestOfAnotherPublicURLIsRefused(t *testing.T) {
	f := newManifestFixture(t)
	m := f.attach(t)
	m.Platform.PublicURL = "https://elsewhere.example.test"
	if err := verifyManifest(m, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("another public URL: %v", err)
	}
	m.Platform = nil
	if err := verifyManifest(m, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("no platform: %v", err)
	}
}

func TestUnitAManifestOfAnotherSourcesRepositoryIsRefused(t *testing.T) {
	f := newManifestFixture(t)
	m := f.attach(t)
	other := *m.Sources
	other.Organization = "elsewhere"
	other.URL = "https://github.com/elsewhere/" + other.Name + ".git"
	m.Sources = &other
	if err := verifyManifest(m, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("another organization's repository: %v", err)
	}
	m.Sources = nil
	if err := verifyManifest(m, f.journal); !errors.Is(err, ErrManifest) {
		t.Errorf("no sources: %v", err)
	}
}

func TestUnitAttachRefusesAJournalThatRecordsLessThanTheManifestNeeds(t *testing.T) {
	for name, edit := range map[string]func(*manifestFixture){
		"no hosting entry":   func(f *manifestFixture) { f.journal.HostingEnvironment = "elsewhere" },
		"no platform output": func(f *manifestFixture) { f.journal.Clouds["aws"].Platform = nil },
		"no onboarding":      func(f *manifestFixture) { f.journal.Clouds["aws"].Onboarding = nil },
		"no sources":         func(f *manifestFixture) { f.journal.Clouds["aws"].Sources = nil },
		"another's sources": func(f *manifestFixture) {
			f.journal.Clouds["aws"].Sources = []byte(`{"provider":"github","organization":"run-org","name":"infraweave-lab-iw-lab-other-sources","url":"https://github.com/run-org/infraweave-lab-iw-lab-other-sources.git"}`)
		},
		"no worker cloud":     func(f *manifestFixture) { delete(f.journal.Clouds, "azure") },
		"no cluster":          func(f *manifestFixture) { f.journal.Clouds["azure"].Cluster = nil },
		"unrelated to a host": func(f *manifestFixture) { f.platform = &Platform{} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newManifestFixture(t)
			edit(f)
			if _, err := f.platform.Attach(t.Context(), f.run, f.journal); !errors.Is(err, ErrManifest) {
				t.Errorf("%v", err)
			}
		})
	}
}

func TestUnitHostingRecordKeepsTheNamespacePoolNamesAndCapacity(t *testing.T) {
	raw, err := hostingRecord(
		json.RawMessage(`{"namespace":{"name":"iw-workers","uid":"u1"},"pools":[{"resource_name":"a","capacity":1},{"resource_name":"b","capacity":2}]}`),
		json.RawMessage("null"),
		"aws",
		false,
	)
	if err != nil {
		t.Fatal(err)
	}
	var got HostingRecord
	if err := json.Unmarshal(
		raw,
		&got,
	); err != nil || got.Namespace != "iw-workers" || got.NamespaceUID != "u1" || !slices.Equal(got.Pools, []string{"a", "b"}) ||
		got.Capacity != 3 {
		t.Errorf("%s %v", raw, err)
	}
	for _, bad := range []string{`[]`, `{"namespace":[]}`, `{"namespace":{},"pools":{}}`} {
		if _, err := hostingRecord(json.RawMessage(bad), json.RawMessage("null"), "aws", false); !errors.Is(err, ErrWorkers) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// verifiable writes what Verify reads in f's run directory: the journal
// and the manifest, and a ready cluster in each fake cloud.
func (f *manifestFixture) verifiable(t *testing.T) {
	t.Helper()
	if err := journal.Write(f.run.Directory, &f.journal); err != nil {
		t.Fatal(err)
	}
	m := f.attach(t)
	if err := deployment.Write(filepath.Join(f.run.Directory, acceptancerun.ManifestFile), &m); err != nil {
		t.Fatal(err)
	}
	registry := &provider.Registry{}
	for cloud, c := range f.clouds {
		pr := fake.New(cloud, c)
		registry.Register(pr)
		var cluster clusterRecord
		_ = json.Unmarshal(f.journal.Clouds[cloud].Cluster, &cluster)
		if err := c.Put(fake.Record{Kind: fake.KindCluster, ID: cluster.ID, State: fake.ClusterReadyState}); err != nil {
			t.Fatal(err)
		}
	}
	f.platform.Providers = registry
	f.platform.Onboarder = &recordingOnboarder{}
}

func TestUnitVerifyPassesForAFinishedRun(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the manifest file's owner-only mode is not reported on Windows")
	}
	f := newManifestFixture(t)
	f.verifiable(t)
	o := f.platform.Onboarder.(*recordingOnboarder)
	v, err := f.platform.Verify(t.Context(), f.run)
	if err != nil || !v.Passed || len(v.Controls) != 3 {
		t.Fatalf("%+v %v", v, err)
	}
	if len(o.ready) != 1 || o.ready[0].config.Platform.PublicURL != manifestPublicURL || o.ready[0].config.Platform.Issuer != manifestIssuer ||
		o.ready[0].deadline.Sub(o.ready[0].called) > ReadyBound {
		t.Errorf("readiness: %+v", o.ready)
	}
	if _, err := os.Stat(filepath.Join(f.run.Directory, localdockerservices.VerifyFile)); err != nil {
		t.Error(err)
	}
}

func TestUnitVerifyFailsWhenAClusterIsNotReady(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the manifest file's owner-only mode is not reported on Windows")
	}
	f := newManifestFixture(t)
	f.verifiable(t)
	var cluster clusterRecord
	_ = json.Unmarshal(f.journal.Clouds["azure"].Cluster, &cluster)
	if err := f.clouds["azure"].Put(fake.Record{Kind: fake.KindCluster, ID: cluster.ID, State: "creating"}); err != nil {
		t.Fatal(err)
	}
	v, err := f.platform.Verify(t.Context(), f.run)
	if !errors.Is(err, ErrControl) || v.Passed || v.Controls[len(v.Controls)-1].Name != ControlClusters {
		t.Fatalf("%+v %v", v, err)
	}
	if !strings.Contains(err.Error(), "azure") || strings.Contains(err.Error(), "gcp") {
		t.Errorf("the failure does not name the cloud whose cluster is not ready: %v", err)
	}
	if len(f.platform.Onboarder.(*recordingOnboarder).ready) != 0 {
		t.Error("readiness was awaited after a failed control")
	}
	if err := f.clouds["azure"].Remove(fake.KindCluster, cluster.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.platform.Verify(t.Context(), f.run); !errors.Is(err, ErrControl) || !strings.Contains(err.Error(), "absent") {
		t.Errorf("an absent cluster: %v", err)
	}
	f.platform.Providers = &provider.Registry{}
	if _, err := f.platform.Verify(t.Context(), f.run); !errors.Is(err, ErrControl) {
		t.Errorf("a cloud without a provider: %v", err)
	}
}

func TestUnitVerifyFailsWhenThePlatformDoesNotAnswer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the manifest file's owner-only mode is not reported on Windows")
	}
	f := newManifestFixture(t)
	f.verifiable(t)
	f.platform.Onboarder.(*recordingOnboarder).readyErr = context.DeadlineExceeded
	v, err := f.platform.Verify(t.Context(), f.run)
	if !errors.Is(err, ErrControl) || v.Controls[len(v.Controls)-1].Name != ControlPlatform {
		t.Errorf("%+v %v", v, err)
	}
}

func TestUnitVerifyRefusesWhatItCannotRead(t *testing.T) {
	f := newManifestFixture(t)
	if _, err := f.platform.Verify(t.Context(), f.run); err == nil {
		t.Error("a directory without a journal")
	}
	f.journal.Kind = ""
	if err := journal.Write(f.run.Directory, &f.journal); err != nil {
		t.Fatal(err)
	}
	if _, err := f.platform.Verify(t.Context(), f.run); !errors.Is(err, ErrControl) {
		t.Errorf("a journal of another kind: %v", err)
	}
	f.journal.Kind = journal.KindManagedCloudPlatform
	if err := journal.Write(f.run.Directory, &f.journal); err != nil {
		t.Fatal(err)
	}
	v, err := f.platform.Verify(t.Context(), f.run)
	if !errors.Is(err, ErrControl) || v.Controls[0].Name != ControlManifest || v.Passed {
		t.Errorf("a run without a manifest: %+v %v", v, err)
	}
}

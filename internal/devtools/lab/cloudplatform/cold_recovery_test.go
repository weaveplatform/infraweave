package cloudplatform

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

const coldRecoveryEnv = "INFRAWEAVE_TEST_COLD_WORKER_RECOVERY"

type coldRecoveryFixture struct {
	Storage    string `json:"storage"`
	Owner      string `json:"owner"`
	CA         string `json:"ca"`
	Revision   string `json:"revision"`
	CoverageOK bool   `json:"coverageOk"`
}

func TestUnitReplacementWorkerCapturesCoverageAndOffboardsBeforeDestroy(t *testing.T) {
	if raw := os.Getenv(coldRecoveryEnv); raw != "" {
		var fixture coldRecoveryFixture
		if err := json.Unmarshal([]byte(raw), &fixture); err != nil {
			t.Fatal(err)
		}
		verifyColdWorkerTeardown(t, fixture)
		return
	}
	t.Run("retains the server snapshot", func(t *testing.T) { runColdWorkerTeardown(t, true) })
	t.Run("verifies teardown when the server snapshot is corrupt", func(t *testing.T) { runColdWorkerTeardown(t, false) })
}

func runColdWorkerTeardown(t *testing.T, coverageOK bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	selected := coldRecoverySuite(t)
	cloud := selected.PlatformCloud()
	owner, revision := journal.NewOwner(), strings.Repeat("a", 40)
	secrets, err := onboard.NewFixtureSecrets()
	if err != nil {
		t.Fatal(err)
	}
	archive := "unreadable coverage archive"
	if coverageOK {
		const hash = "0123456789abcdef0123456789abcdef"
		archive = testCoverageArchive(t, "covmeta."+hash, "covcounters."+hash+".1.2")
	}
	public, ca, _, tenant := servePartialWorkerTenant(t, owner, secrets, archive)
	tenant.created.Store(true)
	bucket := &fixtureStateBucket{objects: make(map[string]fixtureStateObject)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=FIXTURE/") {
			http.Error(w, "state needs the configured profile", http.StatusForbidden)
			return
		}
		bucket.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	store, err := runstate.Open(ctx, coldRecoveryState(t, server.URL))
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	stages := WorkerStages{State: state, Revision: revision, Terraform: "terraform", RuntimeCoverage: true}
	if err := stages.Begin(ctx, owner, selected, map[string]Inputs{cloud: {ClusterRequest: ClusterRequest{Name: "fixture-workers", Mode: "create"}}}); err != nil {
		t.Fatal(err)
	}
	root, err := state.Root(cloud, string(Host))
	if err != nil {
		t.Fatal(err)
	}
	credential := runstate.HostCredential{ID: secrets.OperatorID, Secret: secrets.OperatorSecret}
	if err := root.PutHostCredential(ctx, credential); err != nil {
		t.Fatal(err)
	}
	if err := root.PutInputs(ctx, fmt.Appendf(nil, `{"ownership":{"owner":%q}}`, owner)); err != nil {
		t.Fatal(err)
	}
	bucket.saveState(runstate.Prefix + owner + "/" + cloud + "/" + string(Host) + "/" + terraform.StateFile)
	if err := state.UpdateCloud(ctx, cloud, func(entry *journal.Cloud) error {
		entry.Stages[string(Host)] = "applied"
		entry.Platform = json.RawMessage(fmt.Appendf(nil, `{"publicUrl":%q,"issuer":%q}`, public.URL, testQuickTunnelIssuer))
		entry.Onboarding = json.RawMessage(fmt.Appendf(nil, `{"organizations":[{"slug":%q,"id":%q}]}`, onboard.OrganizationSlug(owner), partialWorkerOrgID))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	fixture, err := json.Marshal(coldRecoveryFixture{Storage: server.URL, Owner: owner, CA: ca, Revision: revision, CoverageOK: coverageOK})
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// Isolate the temporary system trust roots from the rest of the test suite.
	args := []string{"-test.run", "^TestUnitReplacementWorkerCapturesCoverageAndOffboardsBeforeDestroy$"}
	if coverDir := flag.Lookup("test.gocoverdir"); coverDir != nil && coverDir.Value.String() != "" {
		// Include the replacement process's execution in the parent test profile.
		args = append(args, "-test.gocoverdir="+coverDir.Value.String())
	}
	var output bytes.Buffer
	if err := command.Run(ctx, command.Exec{}, command.Spec{
		Path: self, Args: args,
		Env:    append(os.Environ(), coldRecoveryEnv+"="+string(fixture), "GODEBUG="+os.Getenv("GODEBUG")+",x509usefallbackroots=1"),
		Stdout: &output, Stderr: &output, Bound: 15 * time.Second,
	}); err != nil {
		t.Fatalf("replacement worker runner failed: %v\n%s", err, output.String())
	}
	if !tenant.deleted.Load() || tenant.readsAfterDelete.Load() != 1 {
		t.Fatal("the replacement runner did not verify organization removal")
	}
	if tenant.coverageReads.Load() != 1 {
		t.Fatal("the replacement runner did not request server coverage before offboarding")
	}
	if _, _, err := state.LoadJournal(ctx); !errors.Is(err, runstate.ErrMissing) {
		t.Fatalf("verified teardown retained the private journal: %v", err)
	}
	if _, err := root.LoadHostCredential(ctx); !errors.Is(err, runstate.ErrMissing) {
		t.Fatalf("verified teardown retained the host recovery credential: %v", err)
	}
}

func verifyColdWorkerTeardown(t *testing.T, fixture coldRecoveryFixture) {
	t.Helper()
	pem, err := repofiles.Read(t, fixture.CA)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatal("invalid replacement-runner fixture CA")
	}
	x509.SetFallbackRoots(roots)
	ctx := t.Context()
	selected := coldRecoverySuite(t)
	cloud := selected.PlatformCloud()
	settings := coldRecoveryState(t, fixture.Storage)
	store, err := runstate.Open(ctx, settings)
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Run(fixture.Owner)
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	dir := filepath.Join(t.TempDir(), "recovered-run")
	snapshot := filepath.Join(dir, "coverage", "server")
	fake := &fixtureTerraform{
		t: t, owner: fixture.Owner, stateKey: runstate.Prefix + fixture.Owner + "/" + cloud + "/" + string(Host) + "/" + terraform.StateFile,
		beforeDestroy: func(string) error {
			current, _, err := state.LoadJournal(ctx)
			if err != nil {
				return fmt.Errorf("read the journal before host destroy: %w", err)
			}
			if !current.Clouds[cloud].Offboarded {
				return errors.New("host destroy started before the replacement runner checkpointed offboarding")
			}
			if fixture.CoverageOK != labcoverage.Present(snapshot) {
				return errors.New("host destroy started without the expected verified coverage snapshot state")
			}
			return nil
		},
	}
	replacement := New(Settings{
		Repository: repo, State: settings, Local: &dockerservices.Platform{Root: "runner-dex"},
		Providers: map[string]WorkerProvider{cloud: &recoveryWorkerProvider{}},
		Runner: workerTeardownRunner{
			"git": {t: t, revision: fixture.Revision}, rootPath(repo, cloud, Host): fake,
		},
	})
	if err := replacement.RecoverReceipt(ctx, fixture.Owner, dir); err != nil {
		t.Fatal(err)
	}
	result, err := replacement.Down(ctx, platform.Run{Suite: selected, Directory: dir, Owner: fixture.Owner})
	if !result.Passed || !result.PrivateInputsRemoved || fake.destroys != 1 || fixture.CoverageOK != labcoverage.Present(snapshot) {
		t.Fatalf("replacement runner did not offboard and destroy the host: %+v, %v", result, err)
	}
	if fixture.CoverageOK && err != nil || !fixture.CoverageOK && (err == nil || !strings.Contains(err.Error(), "collect server coverage data")) {
		t.Fatalf("unexpected coverage result from the replacement runner: %v", err)
	}
}

func coldRecoverySuite(t *testing.T) suite.Suite {
	t.Helper()
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-aws")
	if err != nil {
		t.Fatal(err)
	}
	return selected
}

func coldRecoveryState(t *testing.T, endpoint string) runstate.Settings {
	t.Helper()
	settings := testStateSettings(t, t.TempDir(), endpoint)
	t.Setenv("AWS_ACCESS_KEY_ID", "OTHERPROVIDER")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fixture-other-provider-key")
	return settings
}

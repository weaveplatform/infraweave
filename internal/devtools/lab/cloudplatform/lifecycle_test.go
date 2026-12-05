package cloudplatform

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

func TestUnitVerifiedWorkerCleanupRemovesPrivateInputsAndKeepsEvidence(t *testing.T) {
	t.Parallel()
	directory := t.TempDir()
	private := []string{
		"clouds/aws/platform/variables.tfvars.json",
		"clouds/aws/platform/deployment.tfplan",
		"clouds/google/setup/kubeconfig",
		"runner-services/dex.yaml",
		"keys/worker.json",
		"cloudflared",
	}
	retained := []string{"deployment.json", "evidence/cloud-readback.json", "coverage/server/covmeta.fixture"}
	for _, file := range append(append([]string(nil), private...), retained...) {
		path := filepath.Join(directory, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := clearLocalInputs(directory); err != nil {
		t.Fatal(err)
	}
	for _, file := range private {
		if _, err := os.Lstat(filepath.Join(directory, filepath.FromSlash(file))); !os.IsNotExist(err) {
			t.Errorf("private fixture still exists: %s (%v)", file, err)
		}
	}
	for _, file := range retained {
		if _, err := os.Stat(filepath.Join(directory, filepath.FromSlash(file))); err != nil {
			t.Errorf("missing retained record %s: %v", file, err)
		}
	}
	if err := clearLocalInputs(directory); err != nil {
		t.Fatalf("retrying a verified cleanup failed: %v", err)
	}
}

func TestUnitWorkerRecoveryRestoresOnlyTheLocalReceipt(t *testing.T) {
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-multicloud")
	if err != nil {
		t.Fatal(err)
	}
	owner := journal.NewOwner()
	remote := journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudWorkers, Owner: owner,
		Suite: selected.Name, Platform: selected.PlatformCloud(), DefinitionSHA256: selected.Digest,
		Revision: strings.Repeat("a", 40), Terraform: "terraform",
		Clouds: make(map[string]*journal.Cloud),
	}
	for _, cloud := range selected.Clouds {
		remote.Clouds[cloud] = &journal.Cloud{Identifiers: map[string]string{"account_id": "fixture-private"}}
	}
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "/state-fixture/" + runstate.Prefix + owner + "/" + journal.File
		if r.Method != http.MethodGet || r.URL.Path != want {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", `"fixture"`)
		w.Header().Set("X-Amz-Server-Side-Encryption", "AES256")
		_ = json.NewEncoder(w).Encode(remote)
	}))
	t.Cleanup(storage.Close)
	dir := t.TempDir()
	settings := testStateSettings(t, dir, storage.URL)
	p := New(Settings{State: settings})
	recovery := filepath.Join(dir, "run")
	if err := p.RecoverReceipt(t.Context(), owner, recovery); err != nil {
		t.Fatal(err)
	}
	got, err := journal.Read(recovery)
	if err != nil {
		t.Fatal(err)
	}
	if got.Owner != owner || got.Platform != string(selected.Platform) || got.Revision != remote.Revision ||
		got.State == nil || got.State.Bucket != settings.Bucket || len(got.Clouds) != 0 {
		t.Fatalf("unexpected local recovery receipt: %+v", got)
	}
	if err := p.RecoverReceipt(t.Context(), journal.NewOwner(), recovery); err == nil {
		t.Fatal("an unrelated owner replaced the recovery receipt")
	}
	run := platform.Run{Suite: selected, Owner: owner, Revision: remote.Revision, Directory: recovery}
	if _, host, err := p.resume(t.Context(), run, "terraform"); err != nil || host != nil {
		t.Fatalf("replacement runner could not resume the same suite: %v", err)
	}
	run.Revision = strings.Repeat("b", 40)
	if _, _, err := p.resume(t.Context(), run, "terraform"); !errors.Is(err, ErrStage) || !strings.Contains(err.Error(), "different revisions") {
		t.Fatalf("replacement runner accepted another revision: %v", err)
	}
	run.Revision = remote.Revision
	run.Suite, err = catalog.Suite("workers-aws")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.resume(t.Context(), run, "terraform"); !errors.Is(err, ErrStage) {
		t.Fatalf("replacement runner accepted a different suite on the same hosting cloud: %v", err)
	}
}

func TestUnitWorkerJournalRequiresTheExactMulticloudSelection(t *testing.T) {
	t.Parallel()
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-multicloud")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*journal.Deployment)
	}{
		{"fixture journal", func(j *journal.Deployment) { j.Kind = journal.KindCloudFixture }},
		{"different host", func(j *journal.Deployment) { j.Platform = "azure" }},
		{"different suite definition", func(j *journal.Deployment) { j.DefinitionSHA256 = "other" }},
		{"missing cloud", func(j *journal.Deployment) { delete(j.Clouds, "google") }},
		{"different cloud set", func(j *journal.Deployment) {
			delete(j.Clouds, "google")
			j.Clouds["unknown"] = &journal.Cloud{}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			j := &journal.Deployment{
				Kind: journal.KindManagedCloudWorkers, Suite: selected.Name,
				Platform: selected.PlatformCloud(), DefinitionSHA256: selected.Digest,
				Clouds: make(map[string]*journal.Cloud),
			}
			for _, cloud := range selected.Clouds {
				j.Clouds[cloud] = &journal.Cloud{}
			}
			tc.change(j)
			if err := checkWorkerJournal(j, selected); !errors.Is(err, ErrStage) {
				t.Fatalf("accepted an unrelated remote worker journal: %v", err)
			}
		})
	}
}

func testStateSettings(t *testing.T, dir, endpoint string) runstate.Settings {
	t.Helper()
	profile := filepath.Join(dir, "credentials")
	credentials := []byte("[worker-fixture]\naws_access_key_id = FIXTURE\naws_secret_access_key = fixture-key\n")
	if err := os.WriteFile(profile, credentials, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", profile)
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "no-config"))
	t.Setenv("AWS_ENDPOINT_URL_S3", endpoint)
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_SESSION_TOKEN", "")
	return runstate.Settings{Bucket: "state-fixture", Region: "eu-north-1", Profile: "worker-fixture"}
}

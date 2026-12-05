package cloudplatform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitInterruptedHostApplyPreservesTheCredentialAndVerifiesKeyDeletion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cloud worker runner uses a POSIX tunnel process")
	}
	const (
		cloud  = "aws"
		keyARN = "arn:aws:kms:eu-north-1:123456789012:key/00000000-0000-4000-8000-000000000001"
	)
	ctx := t.Context()
	owner := journal.NewOwner()
	bucket := &fixtureStateBucket{objects: make(map[string]fixtureStateObject)}
	server := httptest.NewServer(bucket)
	t.Cleanup(server.Close)
	settings := testStateSettings(t, t.TempDir(), server.URL)
	store, err := runstate.Open(ctx, settings)
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	root, err := state.Root(cloud, string(Host))
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-aws")
	if err != nil {
		t.Fatal(err)
	}
	image := "ghcr.io/weaveplatform/infraweave@sha256:" + strings.Repeat("b", 64)
	launch := platform.Run{Owner: owner, Suite: selected, Directory: t.TempDir()}
	stages := WorkerStages{
		State: state, Directory: launch.Directory, Repository: t.TempDir(),
		Revision: strings.Repeat("a", 40), Terraform: "terraform",
	}
	input := Inputs{
		Identifiers:    map[string]string{"account_id": "123456789012", "region": "eu-north-1"},
		ClusterRequest: ClusterRequest{Name: "test-cluster", Mode: "create"},
		Platform: Variables{
			"domain_name":     json.RawMessage(`"old.example.test"`),
			"route53_zone_id": json.RawMessage(`"test-zone"`),
		},
	}
	if err := stages.Begin(ctx, owner, selected, map[string]Inputs{cloud: input}); err != nil {
		t.Fatal(err)
	}
	if recorded, _, err := state.LoadJournal(ctx); err != nil || recorded.State == nil || *recorded.State != state.Location() {
		t.Fatalf("the worker journal does not record its state backend: %v", err)
	}
	stateKey := runstate.Prefix + owner + "/" + cloud + "/" + string(Host) + "/" + terraform.StateFile
	var credential runstate.HostCredential
	fake := &fixtureTerraform{t: t, stateKey: stateKey, keyARN: keyARN, owner: owner, apply: func() error {
		current, _, err := state.LoadJournal(ctx)
		if err != nil || current.Clouds[cloud].Stages[string(Host)] != "applying" {
			t.Fatalf("host apply began without its durable checkpoint: %v", err)
		}
		credential = assertHostApplyInputs(ctx, t, root, testQuickTunnelIssuer, image)
		bucket.saveState(stateKey)
		return &command.ExitError{Code: 1}
	}}
	stages.Runner = fake
	host, err := stages.StartHost(ctx, launch, nil, testQuickTunnelExecutable(t), Release{moduleRevision: stages.Revision, image: image}, input)
	if host != nil {
		t.Cleanup(func() {
			if err := host.Close(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	if !errors.Is(err, terraform.ErrFailed) || host == nil || strings.Contains(err.Error(), credential.Secret) ||
		host.config.Platform.PublicURL != "" || len(input.Platform) != 2 || host.config.Secrets.OperatorID != credential.ID ||
		host.config.Secrets.OperatorSecret != credential.Secret {
		t.Fatalf("failed host provisioning returned an unexpected result: %v", err)
	}
	if got, err := tunnel.ReadURL(host.tunnel); err != nil || got != testQuickTunnelIssuer {
		t.Fatalf("failed apply lost its runner before teardown: %v", err)
	}

	resumed, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	stages.State, stages.Directory = resumed, t.TempDir()
	fake.beforeDestroy = func(string) error {
		current, _, err := resumed.LoadJournal(ctx)
		if err != nil || len(current.Clouds[cloud].PlatformInventory) != 1 {
			t.Fatalf("destroy started without recording the partial apply's key: %v", err)
		}
		return nil
	}
	provider := &fakeReadback{found: []string{keyARN}, states: map[string]DeletionState{keyARN: Scheduled}}
	result, err := stages.Down(ctx, WorkerCleanup{Providers: map[string]ReadbackProvider{cloud: provider}})
	if err != nil || !result.Passed || fake.destroys != 1 || !slices.Equal(provider.checked, []string{keyARN}) {
		t.Fatalf("fresh runner did not verify deletion of the recovered host key: %+v, %v", result, err)
	}
	deleted := bucket.deletions()
	if len(deleted) != 4 || deleted[len(deleted)-1] != runstate.Prefix+owner+"/"+journal.File {
		t.Fatalf("incomplete retirement of recovery data: %v", deleted)
	}
	_, _, err = resumed.LoadJournal(ctx)
	if !errors.Is(err, runstate.ErrMissing) {
		t.Fatalf("verified cleanup retained the private journal: %v", err)
	}
	proof, err := repofiles.Read(t, filepath.Join(stages.Directory, evidence.Directory, "cloud-readback.json"))
	if err != nil || !bytes.Contains(proof, []byte("[account_id]")) ||
		bytes.Contains(proof, []byte("123456789012")) || bytes.Contains(proof, []byte(credential.Secret)) {
		t.Fatalf("missing or unsafe host deletion evidence: %v", err)
	}
}

func assertHostApplyInputs(ctx context.Context, t *testing.T, root runstate.Root, issuer, image string) runstate.HostCredential {
	t.Helper()
	credential, err := root.LoadHostCredential(ctx)
	if err != nil || credential.ID == "" || credential.Secret == "" {
		t.Fatalf("operator credential was not checkpointed before Host apply: %v", err)
	}
	raw, err := root.LoadInputs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var inputs Variables
	if err := json.Unmarshal(raw, &inputs); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(credential.Secret))
	if string(inputs["oidc_issuer"]) != `"`+issuer+`"` || string(inputs["image"]) != `"`+image+`"` ||
		!bytes.Contains(inputs["operator_keys"], []byte(hex.EncodeToString(hash[:]))) ||
		bytes.Contains(raw, []byte(credential.Secret)) || inputs["domain_name"] != nil || inputs["route53_zone_id"] != nil {
		t.Fatal("host inputs did not pin the issuer, image and operator hash without the legacy DNS or private credential")
	}
	return credential
}

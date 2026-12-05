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
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitInterruptedHostApplyPreservesTheCredentialAndVerifiesKeyDeletion(t *testing.T) {
	const (
		cloud  = "aws"
		keyARN = "arn:aws:kms:eu-north-1:123456789012:key/00000000-0000-4000-8000-000000000001"
		issuer = "https://runner-dex.example.test"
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
	secrets := onboard.Secrets{OperatorID: "test-operator", OperatorSecret: "operator-private-test-key"}
	launch := platform.Run{Owner: owner, Suite: selected, Directory: t.TempDir()}
	stages := WorkerStages{
		State: state, Directory: launch.Directory, Repository: t.TempDir(),
		Revision: strings.Repeat("a", 40), Terraform: "terraform",
	}
	if err := stages.Begin(ctx, owner, selected, map[string]Inputs{
		cloud: {
			Identifiers:    map[string]string{"account_id": "123456789012", "region": "eu-north-1"},
			ClusterRequest: ClusterRequest{Name: "test-cluster", Mode: "create"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	stateKey := runstate.Prefix + owner + "/" + cloud + "/" + string(Host) + "/" + terraform.StateFile
	fake := &fixtureTerraform{t: t, stateKey: stateKey, keyARN: keyARN, owner: owner, apply: func() error {
		current, _, err := state.LoadJournal(ctx)
		if err != nil || current.Clouds[cloud].Stages[string(Host)] != "applying" {
			t.Fatalf("host apply began without its durable checkpoint: %v", err)
		}
		assertHostApplyInputs(ctx, t, root, secrets, issuer, image)
		bucket.saveState(stateKey)
		return &command.ExitError{Code: 1}
	}}
	stages.Runner = fake
	host := &WorkerHost{
		RunnerDex: &RunnerDex{Issuer: issuer}, cloud: cloud, owner: owner,
		config: onboard.Config{Secrets: secrets},
	}
	legacy := Variables{
		"domain_name":     json.RawMessage(`"old.example.test"`),
		"route53_zone_id": json.RawMessage(`"test-zone"`),
	}
	if err := stages.provisionHost(ctx, launch, host, image, legacy); !errors.Is(err, terraform.ErrFailed) ||
		strings.Contains(err.Error(), secrets.OperatorSecret) || host.config.Platform.PublicURL != "" || len(legacy) != 2 {
		t.Fatalf("failed host provisioning returned an unexpected result: %v", err)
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
		bytes.Contains(proof, []byte("123456789012")) || bytes.Contains(proof, []byte(secrets.OperatorSecret)) {
		t.Fatalf("missing or unsafe host deletion evidence: %v", err)
	}
}

func assertHostApplyInputs(ctx context.Context, t *testing.T, root runstate.Root, secrets onboard.Secrets, issuer, image string) {
	t.Helper()
	credential, err := root.LoadHostCredential(ctx)
	if err != nil || credential.ID != secrets.OperatorID || credential.Secret != secrets.OperatorSecret {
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
	hash := sha256.Sum256([]byte(secrets.OperatorSecret))
	if string(inputs["oidc_issuer"]) != `"`+issuer+`"` || string(inputs["image"]) != `"`+image+`"` ||
		!bytes.Contains(inputs["operator_keys"], []byte(hex.EncodeToString(hash[:]))) ||
		bytes.Contains(raw, []byte(secrets.OperatorSecret)) || inputs["domain_name"] != nil || inputs["route53_zone_id"] != nil {
		t.Fatal("host inputs did not pin the issuer, image and operator hash without the legacy DNS or private credential")
	}
}

package runstate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitRunStateIsolatedByRunCloudAndRoot(t *testing.T) {
	t.Parallel()
	store, run, _ := fixture(t)
	other, err := store.Run(journal.NewOwner())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		run.prefix() + "aws/cluster/terraform.tfstate",
		run.prefix() + "google/cluster/terraform.tfstate",
		run.prefix() + "azure/cluster/terraform.tfstate",
		run.prefix() + "azure/deployment/terraform.tfstate",
		other.prefix() + "aws/cluster/terraform.tfstate",
	}
	for i, test := range []struct {
		run         Run
		cloud, root string
	}{
		{run, "aws", "cluster"},
		{run, "google", "cluster"},
		{run, "azure", "cluster"},
		{run, "azure", "deployment"},
		{other, "aws", "cluster"},
	} {
		root, err := test.run.Root(test.cloud, test.root)
		if err != nil {
			t.Fatal(err)
		}
		stage := &terraform.Stage{}
		root.Configure(stage)
		for _, value := range []string{"key=" + want[i], "profile=state-profile", "use_lockfile=true", "encrypt=true"} {
			if !stage.FixedWorkspace || !slices.Contains(stage.Backend, value) {
				t.Fatalf("backend needs %q, got %v", value, stage.Backend)
			}
		}
	}
	if _, err := run.Root("aws", "../deployment"); !errors.Is(err, ErrSettings) {
		t.Fatalf("unsafe backend key accepted: %v", err)
	}
	if err := run.CheckUnused(t.Context()); !errors.Is(err, ErrTeardown) {
		t.Fatalf("new run accepted a prefix holding a journal: %v", err)
	}
	if err := other.CheckUnused(t.Context()); err != nil {
		t.Fatalf("another run's journal blocked a clean prefix: %v", err)
	}
}

func TestUnitRunJournalRejectsOldSnapshotsAndForeignOwners(t *testing.T) {
	t.Parallel()
	_, run, client := fixture(t)
	value, tag, err := run.LoadJournal(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	value.Clouds["aws"].Stages["cluster"] = "applying"
	if _, err := run.PutJournal(t.Context(), value, tag); err != nil {
		t.Fatal(err)
	}
	if _, err := run.PutJournal(t.Context(), value, tag); !errors.Is(err, ErrChanged) {
		t.Fatalf("a stale journal was accepted: %v", err)
	}
	if _, err := run.PutJournal(t.Context(), value, ""); !errors.Is(err, ErrChanged) {
		t.Fatalf("the existing journal was overwritten: %v", err)
	}
	if _, err := run.PutJournal(t.Context(), value, "*"); !errors.Is(err, ErrRecovery) {
		t.Fatalf("a wildcard journal tag was accepted: %v", err)
	}
	value.Owner = journal.NewOwner()
	if _, err := run.PutJournal(t.Context(), value, tag); !errors.Is(err, ErrRecovery) {
		t.Fatalf("wrote another run's journal: %v", err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	key := run.prefix() + journal.File
	client.values[key] = object{raw: raw, tag: tag}
	if _, _, err := run.LoadJournal(t.Context()); !errors.Is(err, ErrRecovery) {
		t.Fatalf("loaded another run's journal: %v", err)
	}
}

func TestUnitCloudStageRestoresPrivateInputsAfterInterruptedApply(t *testing.T) {
	t.Parallel()
	store, run, client := fixture(t)
	cloud, err := run.Root("aws", "cluster")
	if err != nil {
		t.Fatal(err)
	}
	const secret = "fixture-secret"
	runner := &terraformRunner{t: t, applyErr: &command.ExitError{Code: 1}, onApply: func() {
		value, _, err := run.LoadJournal(t.Context())
		if err != nil || value.Clouds["aws"].Stages["cluster"] != "applying" {
			t.Fatalf("apply started before saving the journal: %v, %v", value, err)
		}
		raw, err := cloud.LoadInputs(t.Context())
		if err != nil || !bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("apply started before saving its inputs: %v", err)
		}
	}}
	stage := newStage(t, runner)
	up := terraform.Up{Variables: map[string]string{"owner": run.owner, "generated": secret}, Bound: time.Minute, Output: "cluster"}
	if _, err := cloud.Up(t.Context(), stage, up); !errors.Is(err, terraform.ErrFailed) {
		t.Fatalf("expected interrupted apply: %v", err)
	}
	if bytes.Contains(client.values[run.prefix()+journal.File].raw, []byte(secret)) {
		t.Fatal("the deployment journal contains private Terraform variables")
	}
	resumed, err := store.Run(run.owner)
	if err != nil {
		t.Fatal(err)
	}
	root, err := resumed.Root("aws", "cluster")
	if err != nil {
		t.Fatal(err)
	}
	client.values[cloud.stateKey()] = object{raw: []byte(`{}`), tag: `"state"`}
	freshRunner := &terraformRunner{t: t, stateOwner: run.owner}
	fresh := newStage(t, freshRunner)
	const ref = "aws/cluster=" + firstLockID
	putLock(client, root, firstLockID)
	if _, err := root.Destroy(t.Context(), fresh, time.Minute); !errors.Is(err, ErrTeardown) ||
		!strings.Contains(err.Error(), "--unlock="+ref) || freshRunner.destroyed {
		t.Fatalf("cleanup started while the interrupted apply held its lock: %v", err)
	}
	approval, err := ParseLockRef(ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := resumed.ReleaseLock(t.Context(), fixtureRevision, approval); err != nil {
		t.Fatal(err)
	}
	result, err := root.Destroy(t.Context(), fresh, time.Minute)
	if err != nil || !result.EmptyState || !freshRunner.destroyed {
		t.Fatalf("fresh runner could not destroy the attempted stage: %+v, %v", result, err)
	}
	raw, err := repofiles.Read(t, filepath.Join(fresh.Directory, terraform.VariablesFile))
	if err != nil || !bytes.Equal(raw, client.values[cloud.prefix+terraform.VariablesFile].raw) || !slices.Equal(fresh.Backend, stage.Backend) {
		t.Fatalf("fresh runner did not restore the original inputs and backend: %v", err)
	}
}

func TestUnitCloudStageRequiresDurableJournalBeforeApply(t *testing.T) {
	t.Parallel()
	_, run, client := fixture(t)
	cloud, err := run.Root("aws", "cluster")
	if err != nil {
		t.Fatal(err)
	}
	client.reject = run.prefix() + journal.File
	runner := &terraformRunner{t: t, onApply: func() { t.Fatal("apply ran before the checkpoint") }}
	up := terraform.Up{Variables: map[string]string{"owner": run.owner}, Bound: time.Minute, Output: "cluster"}
	if _, err := cloud.Up(t.Context(), newStage(t, runner), up); !errors.Is(err, ErrRecovery) || strings.Contains(err.Error(), "private fixture") {
		t.Fatalf("expected a redacted error from the rejected S3 write: %v", err)
	}
}

func TestUnitCloudStageMakesApplyStatusDurableBeforeReturning(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                    string
		beforeFails, afterFails bool
	}{
		{name: "successful apply"},
		{name: "caller stops before apply", beforeFails: true},
		{name: "caller fails after apply", afterFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, run, _ := fixture(t)
			root, err := run.Root("aws", "cluster")
			if err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			const output = `{"endpoint":"https://fixture.example"}`
			rejected := errors.New("fixture caller interrupted")
			var events []string
			assertStage := func(want string) {
				t.Helper()
				j, _, err := run.LoadJournal(ctx)
				if err != nil || j.Clouds["aws"].Stages["cluster"] != want {
					t.Fatalf("remote state did not record %s: %v", want, err)
				}
			}
			runner := &terraformRunner{t: t, output: output, onApply: func() {
				events = append(events, "apply")
				assertStage("applying")
			}}
			stage := newStage(t, runner)
			if _, err := root.Up(ctx, stage, terraform.Up{}); !errors.Is(err, ErrRecovery) {
				t.Fatalf("apply allowed implicit variables: %v", err)
			}
			assertStage("pending")
			up := terraform.Up{
				Variables: map[string]string{"owner": run.owner}, Bound: time.Minute, Output: "cluster",
				Applying: func() error {
					events = append(events, "before")
					assertStage("applying")
					if _, err := root.LoadInputs(ctx); err != nil {
						t.Fatal(err)
					}
					if tc.beforeFails {
						return rejected
					}
					return nil
				},
				Applied: func() error {
					events = append(events, "after")
					assertStage("applied")
					if tc.afterFails {
						return rejected
					}
					return nil
				},
			}
			got, err := root.Up(ctx, stage, up)
			if tc.beforeFails {
				if !errors.Is(err, rejected) || got != nil || !slices.Equal(events, []string{"before"}) {
					t.Fatalf("apply ran after the caller stopped: %v, %v", events, err)
				}
				assertStage("applying")
				return
			}
			if !slices.Equal(events, []string{"before", "apply", "after"}) {
				t.Fatalf("checkpoint callbacks ran out of order: %v", events)
			}
			assertStage("applied")
			if tc.afterFails && (!errors.Is(err, rejected) || got != nil) || !tc.afterFails && (err != nil || string(got) != output) {
				t.Fatalf("apply returned unexpected output %q or error %v", got, err)
			}
		})
	}
}

func TestUnitRunStateRefusesAnotherOwnersVariables(t *testing.T) {
	t.Parallel()
	_, run, client := fixture(t)
	root, err := run.Root("azure", "cluster")
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(fmt.Sprintf(`{"ownership":{"owner":%q}}`, journal.NewOwner()))
	if err := root.PutInputs(t.Context(), raw); !errors.Is(err, ErrRecovery) {
		t.Fatalf("stored another owner's variables: %v", err)
	}
	client.values[root.prefix+terraform.VariablesFile] = object{raw: raw, tag: `"test"`}
	if _, err := root.LoadInputs(t.Context()); !errors.Is(err, ErrRecovery) {
		t.Fatalf("restored another owner's variables: %v", err)
	}
}

const fixtureRevision = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func fixture(t *testing.T) (Store, Run, *memoryS3) {
	t.Helper()
	client := &memoryS3{t: t, values: make(map[string]object)}
	store := Store{settings: Settings{Bucket: "state-fixture", Region: "eu-north-1", Profile: "state-profile"}, client: client}
	run, err := store.Run(journal.NewOwner())
	if err != nil {
		t.Fatal(err)
	}
	value := &journal.Deployment{
		Owner: run.owner, Schema: journal.Schema, Kind: journal.KindManagedCloudWorkers, Revision: fixtureRevision,
		Clouds: map[string]*journal.Cloud{"aws": {Stages: map[string]string{"cluster": "pending"}}},
	}
	if _, err := run.PutJournal(t.Context(), value, ""); err != nil {
		t.Fatal(err)
	}
	return store, run, client
}

type object struct {
	raw []byte
	tag string
}

type memoryS3 struct {
	t            *testing.T
	values       map[string]object
	reject       string
	rejectDelete string
	beforeDelete func(string)
	denyGet      string
	getOverride  *s3.GetObjectOutput
	listOverride *s3.ListObjectsV2Output
	writes       int
	deleted      []string
}

func (m *memoryS3) GetObject(_ context.Context, in *s3.GetObjectInput, _ ...func(*s3.Options)) (*s3.GetObjectOutput, error) {
	m.t.Helper()
	key := aws.ToString(in.Key)
	if key == m.denyGet {
		return nil, &smithy.GenericAPIError{Code: "AccessDenied", Message: "private fixture"}
	}
	if m.getOverride != nil {
		return m.getOverride, nil
	}
	value, ok := m.values[key]
	if !ok {
		return nil, &types.NoSuchKey{}
	}
	return &s3.GetObjectOutput{
		Body: io.NopCloser(bytes.NewReader(value.raw)), ETag: aws.String(value.tag),
		ServerSideEncryption: types.ServerSideEncryptionAes256,
	}, nil
}

func (m *memoryS3) PutObject(_ context.Context, in *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	m.t.Helper()
	key := aws.ToString(in.Key)
	create := aws.ToString(in.IfNoneMatch) == "*"
	if in.ServerSideEncryption != types.ServerSideEncryptionAes256 || aws.ToString(in.Bucket) != "state-fixture" || aws.ToString(in.IfMatch) == "*" ||
		create == (in.IfMatch != nil) {
		m.t.Fatalf("unconditional or unencrypted S3 write to %q", key)
	}
	if key == m.reject {
		return nil, errors.New("private fixture")
	}
	old, exists := m.values[key]
	if (exists && aws.ToString(in.IfNoneMatch) == "*") || (in.IfMatch != nil && old.tag != *in.IfMatch) {
		return nil, &smithy.GenericAPIError{Code: "PreconditionFailed"}
	}
	raw, err := io.ReadAll(in.Body)
	if err != nil {
		return nil, err
	}
	m.writes++
	tag := fmt.Sprintf(`"%d"`, m.writes)
	m.values[key] = object{raw: raw, tag: tag}
	return &s3.PutObjectOutput{ETag: aws.String(tag)}, nil
}

func (m *memoryS3) ListObjectsV2(_ context.Context, in *s3.ListObjectsV2Input, _ ...func(*s3.Options)) (*s3.ListObjectsV2Output, error) {
	m.t.Helper()
	prefix := aws.ToString(in.Prefix)
	if !strings.HasPrefix(prefix, Prefix+"iw-lab-") || aws.ToString(in.Bucket) != "state-fixture" {
		m.t.Fatalf("list outside a run's prefix: %q", prefix)
	}
	if m.listOverride != nil {
		return m.listOverride, nil
	}
	var out s3.ListObjectsV2Output
	for key, value := range m.values {
		if strings.HasPrefix(key, prefix) {
			out.Contents = append(out.Contents, types.Object{Key: aws.String(key), ETag: aws.String(value.tag)})
		}
	}
	return &out, nil
}

func (m *memoryS3) DeleteObject(_ context.Context, in *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	m.t.Helper()
	key := aws.ToString(in.Key)
	if aws.ToString(in.IfMatch) == "" || !strings.HasPrefix(key, Prefix+"iw-lab-") {
		m.t.Fatalf("unconditional or unscoped delete: %q", key)
	}
	if key == m.rejectDelete {
		return nil, errors.New("private fixture")
	}
	if m.beforeDelete != nil {
		m.beforeDelete(key)
	}
	if m.values[key].tag != *in.IfMatch {
		return nil, &smithy.GenericAPIError{Code: "PreconditionFailed"}
	}
	m.deleted = append(m.deleted, key)
	delete(m.values, key)
	return &s3.DeleteObjectOutput{}, nil
}

func newStage(t *testing.T, runner command.Runner) *terraform.Stage {
	t.Helper()
	return &terraform.Stage{
		Directory: t.TempDir(), Root: t.TempDir(), Terraform: "terraform", Runner: runner,
		Env: []string{"TF_WORKSPACE=wrong", "TF_CLI_ARGS_apply=-lock=false", "TF_CLI_ARGS=-lock=false", "TF_VAR_test_input=ambient"},
	}
}

type terraformRunner struct {
	t          *testing.T
	onApply    func()
	applyErr   error
	output     string
	stateOwner string
	destroyed  bool
}

func (r *terraformRunner) Start(s command.Spec) (command.Process, error) {
	r.t.Helper()
	if !slices.Contains(s.Env, "TF_WORKSPACE=default") || slices.ContainsFunc(s.Env, func(kv string) bool {
		return strings.HasPrefix(kv, "TF_CLI_ARGS") || strings.HasPrefix(kv, "TF_VAR_")
	}) {
		r.t.Fatal("ambient Terraform settings can change the workspace, locking, or saved inputs")
	}
	var err error
	switch s.Args[1] {
	case "plan":
		for _, arg := range s.Args {
			if out, ok := strings.CutPrefix(arg, "-out="); ok {
				err = os.WriteFile(out, []byte("saved plan"), 0o600)
			}
		}
	case "apply":
		r.onApply()
		err = r.applyErr
	case "output":
		_, err = io.WriteString(s.Stdout, r.output)
	case "state":
		if !r.destroyed {
			_, err = io.WriteString(s.Stdout, "terraform_data.cluster\n")
		}
	case "show":
		_, err = fmt.Fprintf(s.Stdout, `{"values":{"root_module":{"resources":[{"mode":"managed","type":"terraform_data","values":{"tags":{%q:%q}}}]}}}`,
			journal.OwnerLabel, r.stateOwner)
	case "destroy":
		r.destroyed = true
	}
	done := make(chan struct{})
	close(done)
	return finished{done: done, err: err}, nil
}

type finished struct {
	done <-chan struct{}
	err  error
}

func (p finished) Done() <-chan struct{}                      { return p.done }
func (p finished) Wait() error                                { return p.err }
func (finished) Terminate(time.Duration, time.Duration) error { return nil }

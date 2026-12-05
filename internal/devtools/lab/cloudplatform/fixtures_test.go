package cloudplatform

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitFixtureRecoveryRequiresProviderProofBeforeRetiringState(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{name: "successful apply"},
		{name: "interrupted apply", want: terraform.ErrFailed},
		{name: "applied fixture without test inputs", want: ErrStage},
		{name: "intentional failure after apply", want: ErrFixtureFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verifyFixtureRecovery(t, tc.want)
		})
	}
}

func verifyFixtureRecovery(t *testing.T, wantFailure error) {
	t.Helper()
	interrupted := errors.Is(wantFailure, terraform.ErrFailed)
	const (
		cloud        = "aws"
		suite        = "kek-cloud"
		account      = "123456789012"
		keyARN       = "arn:aws:kms:eu-north-1:" + account + ":key/00000000-0000-4000-8000-000000000001"
		privateValue = "private-test-input"
		outputName   = "INFRAWEAVE_TEST_AWSKMS_SIGNING_KEY"
		lockID       = "00000000-0000-4000-8000-000000000001"
	)
	ctx := t.Context()
	owner := journal.NewOwner()
	ids := map[string]string{"account_id": account, "region": "eu-north-1"}
	bucket := &fixtureStateBucket{objects: make(map[string]fixtureStateObject)}
	directory := t.TempDir()
	var interruptRetirement atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if interruptRetirement.Load() && r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/"+journal.File) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPut && r.Header.Get("If-None-Match") == "*" && strings.HasSuffix(r.URL.Path, "/"+journal.File) {
			receipt, err := journal.Read(directory)
			if err != nil || receipt.Owner != owner || receipt.Suite != suite || receipt.Platform != cloud || receipt.State == nil {
				t.Errorf("remote journal was created before the local receipt was recoverable: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		bucket.ServeHTTP(w, r)
	}))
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
	root, err := state.Root(cloud, suite)
	if err != nil {
		t.Fatal(err)
	}
	prefix := runstate.Prefix + owner + "/"
	stateKey := prefix + cloud + "/" + suite + "/" + terraform.StateFile
	var planned []byte
	provider := &fakeReadback{found: []string{keyARN}}
	runner := &fixtureTerraform{
		t: t, revision: strings.Repeat("b", 40), stateKey: stateKey, keyARN: keyARN, owner: owner,
		outputs: map[string]string{"test_environment": fmt.Sprintf(`{%q:%q}`, outputName, keyARN)},
	}
	if errors.Is(wantFailure, ErrStage) {
		runner.outputs["test_environment"] = `{}`
	}
	runner.apply = func() error {
		current, _, err := state.LoadJournal(ctx)
		if err != nil || current.Clouds[cloud].Stages[suite] != "applying" {
			t.Fatalf("apply began without a durable applying record: %v", err)
		}
		planned, err = root.LoadInputs(ctx)
		if err != nil || !bytes.Contains(planned, []byte(privateValue)) {
			t.Fatalf("apply began without its exact private Terraform inputs: %v", err)
		}
		bucket.saveState(stateKey)
		if interrupted {
			return &command.ExitError{Code: 1}
		}
		return nil
	}
	stages := FixtureStages{
		State: state, Repository: t.TempDir(), Directory: directory, Revision: runner.revision, Suite: suite, Cloud: cloud,
		Terraform: "terraform", Git: "git", Runner: runner, Providers: map[string]ReadbackProvider{cloud: provider},
		FailAfterApply: errors.Is(wantFailure, ErrFixtureFailure),
	}
	if _, err := stages.Begin(ctx, owner, ids, time.Minute); err != nil {
		t.Fatal(err)
	}
	output, err := stages.Apply(ctx, Variables{"private_input": json.RawMessage(`"private-test-input"`)}, time.Minute)
	if wantFailure != nil {
		if !errors.Is(err, wantFailure) || output != nil {
			t.Fatalf("failed fixture output = %v, error = %v, want %v", output, err, wantFailure)
		}
	} else if err != nil || output[outputName] != keyARN {
		t.Fatalf("fixture output = %v, error = %v", output, err)
	}
	wantStage := "applied"
	if interrupted {
		wantStage = "applying"
	}
	checkpoint, tag, err := state.LoadJournal(ctx)
	if err != nil || checkpoint.Clouds[cloud].Stages[suite] != wantStage {
		t.Fatalf("expected durable %s checkpoint before cleanup: %v", wantStage, err)
	}

	// The replacement runner has the owner and private backend, with an empty local directory.
	replacement, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	resumed := stages
	resumed.State, resumed.Directory = replacement, t.TempDir()
	foreign := resumed
	foreign.Suite = "objectstore-cloud"
	if err := foreign.Down(ctx); !errors.Is(err, ErrStage) {
		t.Fatalf("cleanup accepted a different suite for the same owner: %v", err)
	}
	foreign = resumed
	foreign.Cloud = "azure"
	if err := foreign.Down(ctx); !errors.Is(err, ErrStage) {
		t.Fatalf("cleanup accepted a different cloud for the same owner: %v", err)
	}
	location := checkpoint.State
	checkpoint.State = &journal.StateLocation{Bucket: "other-state-bucket", Region: location.Region}
	tag, err = state.PutJournal(ctx, checkpoint, tag)
	if err != nil {
		t.Fatal(err)
	}
	if err := resumed.Down(ctx); !errors.Is(err, ErrStage) {
		t.Fatalf("cleanup accepted a journal for another state bucket: %v", err)
	}
	checkpoint.State = location
	if _, err := state.PutJournal(ctx, checkpoint, tag); err != nil {
		t.Fatal(err)
	}
	fresh := &fixtureTerraform{t: t, revision: runner.revision, stateKey: stateKey, keyARN: keyARN, owner: owner}
	fresh.beforeDestroy = func(path string) error {
		current, _, err := replacement.LoadJournal(ctx)
		if err != nil || len(current.Clouds[cloud].Inventory) != 1 {
			t.Fatalf("destroy began without checkpointed key inventory: %v", err)
		}
		if restored, err := repofiles.Read(t, path); err != nil || !bytes.Equal(planned, restored) {
			t.Fatalf("replacement runner did not restore the original variables: %v", err)
		}
		return nil
	}
	resumed.Runner = fresh
	const privateMarker = "fixture-private-readback-material"
	provider.err = fmt.Errorf("owner query unavailable for %s\n-----BEGIN PRIVATE KEY-----\n%s\n-----END PRIVATE KEY-----", account, privateMarker)
	if err := resumed.Down(ctx); !errors.Is(err, ErrReadback) || strings.Contains(err.Error(), account) || strings.Contains(err.Error(), privateMarker) ||
		!strings.Contains(err.Error(), evidence.PrivateKeyMarker) {
		t.Fatalf("an unavailable provider must prevent retirement with a redacted error: %v", err)
	}
	failedReport, err := repofiles.Read(t, filepath.Join(resumed.Directory, evidence.Directory, "cloud-readback.json"))
	if err != nil || bytes.Contains(failedReport, []byte(account)) || bytes.Contains(failedReport, []byte(privateMarker)) ||
		!bytes.Contains(failedReport, []byte(evidence.PrivateKeyMarker)) {
		t.Fatalf("the failed readback did not publish redacted evidence: %v", err)
	}
	current, _, err := replacement.LoadJournal(ctx)
	if err != nil || current.TeardownVerified || current.Clouds[cloud].Stages[suite] != "destroyed" ||
		len(current.Clouds[cloud].Inventory) != 1 || len(bucket.deletions()) != 0 {
		t.Fatalf("failed readback did not preserve recovery state: %v", err)
	}
	if raw, err := root.LoadInputs(ctx); err != nil || !bytes.Equal(raw, planned) {
		t.Fatalf("failed readback lost private inputs: %v", err)
	}
	provider.err = nil
	provider.states = map[string]DeletionState{keyARN: Scheduled}
	blocked := resumed
	blocked.Directory = t.TempDir()
	if err := os.WriteFile(filepath.Join(blocked.Directory, evidence.Directory), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := blocked.Down(ctx); !errors.Is(err, runstate.ErrTeardown) || len(bucket.deletions()) != 0 {
		t.Fatalf("unwritable evidence must preserve recovery records: %v", err)
	}
	verified, _, err := replacement.LoadJournal(ctx)
	if err != nil || !verified.TeardownVerified || bytes.Contains(verified.TeardownReadback, []byte(account)) ||
		!bytes.Contains(verified.TeardownReadback, []byte("[account_id]")) {
		t.Fatalf("verified readback was not stored in redacted form: %v", err)
	}
	resumed.Providers = nil
	// A stopped process can leave a lock after teardown verification and before retirement.
	lockKey := stateKey + ".tflock"
	bucket.mu.Lock()
	bucket.objects[lockKey] = fixtureStateObject{
		Key: lockKey, Tag: `"fixture-lock"`, body: fmt.Appendf(nil, `{"ID":%q,"Path":%q}`, lockID, settings.Bucket+"/"+stateKey),
	}
	bucket.mu.Unlock()
	selector := cloud + "/" + suite + "=" + lockID
	if err := resumed.Down(ctx); !errors.Is(err, runstate.ErrTeardown) || !strings.Contains(err.Error(), "--unlock="+selector) || len(bucket.deletions()) != 0 {
		t.Fatalf("verified teardown did not preserve the outstanding lock: %v", err)
	}
	resumed.Unlock, err = runstate.ParseLockRef(selector)
	if err != nil {
		t.Fatal(err)
	}
	fresh.revision = strings.Repeat("c", 40)
	if err := resumed.Down(ctx); !errors.Is(err, ErrStage) || len(bucket.deletions()) != 0 {
		t.Fatalf("retirement accepted an unlock from a different checkout: %v", err)
	}
	fresh.revision = runner.revision
	interruptRetirement.Store(true)
	if err := resumed.Down(ctx); !errors.Is(err, runstate.ErrRecovery) {
		t.Fatalf("expected the runner to stop after recording provider readback: %v", err)
	}
	interruptRetirement.Store(false)
	resumed.Directory = t.TempDir()
	if err := resumed.Down(ctx); err != nil {
		t.Fatal(err)
	}
	if err := resumed.Down(ctx); err != nil || fresh.destroys != 1 {
		t.Fatalf("verified teardown should be idempotent, got %d destroys and %v", fresh.destroys, err)
	}
	deleted := bucket.deletions()
	if len(deleted) != 4 || deleted[0] != lockKey || deleted[3] != prefix+journal.File ||
		!slices.Contains(deleted, stateKey) || !slices.Contains(deleted, prefix+cloud+"/"+suite+"/"+terraform.VariablesFile) {
		t.Fatalf("recovery records were not retired with the journal last: %v", deleted)
	}
	file := filepath.Join(resumed.Directory, evidence.Directory, "cloud-readback.json")
	report, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(report, []byte(account)) || bytes.Contains(report, []byte(privateValue)) ||
		!bytes.Contains(report, []byte("[account_id]")) {
		t.Fatalf("unsafe or unredacted readback report: %s", report)
	}
	var proof map[string]CloudReadback
	if err := json.Unmarshal(report, &proof); err != nil || len(proof[cloud].Remaining) != 0 ||
		len(proof[cloud].Scheduled) != 1 || proof[cloud].Scheduled[0].Kind != "kms:key" {
		t.Fatalf("missing scheduled key deletion evidence: %s (%v)", report, err)
	}
}

type fixtureTerraform struct {
	t                                 *testing.T
	revision, stateKey, keyARN, owner string
	outputs                           map[string]string
	apply                             func() error
	beforeDestroy                     func(string) error
	destroys                          int
}

func (f *fixtureTerraform) Start(spec command.Spec) (command.Process, error) {
	f.t.Helper()
	err := f.run(spec)
	done := make(chan struct{})
	close(done)
	return fixtureProcess{done: done, err: err}, nil
}

func (f *fixtureTerraform) run(spec command.Spec) error {
	f.t.Helper()
	if spec.Path == "git" {
		switch spec.Args[0] {
		case "rev-parse":
			_, err := fmt.Fprintln(spec.Stdout, f.revision)
			return err
		case "status":
			return nil
		}
	}
	if spec.Path != "terraform" || !slices.Contains(spec.Env, "TF_WORKSPACE=default") {
		f.t.Fatalf("fixture command escaped the Terraform workspace: %s %v", spec.Path, spec.Args)
	}
	switch spec.Args[1] {
	case "init":
		for _, arg := range []string{"key=" + f.stateKey, "encrypt=true", "use_lockfile=true"} {
			if !slices.Contains(spec.Args, "-backend-config="+arg) {
				f.t.Fatalf("missing fixed backend setting %q: %v", arg, spec.Args)
			}
		}
		return nil
	case "plan":
		return os.WriteFile(fixtureArg(f.t, spec.Args, "-out="), []byte("plan"), 0o600)
	case "apply":
		return f.apply()
	case "output":
		name := spec.Args[len(spec.Args)-1]
		out, ok := f.outputs[name]
		if !ok {
			return fmt.Errorf("unexpected Terraform output %s", name)
		}
		_, err := io.WriteString(spec.Stdout, out)
		return err
	case "state":
		if f.destroys > 0 {
			return nil
		}
		_, err := fmt.Fprintln(spec.Stdout, "aws_kms_key.signing")
		return err
	case "show":
		kind := "terraform_data"
		if f.keyARN != "" {
			kind = "aws_kms_key"
		}
		_, err := fmt.Fprintf(spec.Stdout, `{"values":{"root_module":{"resources":[{"mode":"managed","type":%q,"values":{"arn":%q,"tags":{%q:%q}}}]}}}`,
			kind, f.keyARN, journal.OwnerLabel, f.owner)
		return err
	case "destroy":
		if err := f.beforeDestroy(fixtureArg(f.t, spec.Args, "-var-file=")); err != nil {
			return err
		}
		f.destroys++
		return nil
	}
	f.t.Fatalf("unexpected fixture command: %s %v", spec.Path, spec.Args)
	return errors.New("unexpected fixture command")
}

func fixtureArg(t *testing.T, args []string, prefix string) string {
	t.Helper()
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, prefix); ok {
			return value
		}
	}
	t.Fatalf("missing argument prefix %s in %v", prefix, args)
	return ""
}

type fixtureProcess struct {
	done <-chan struct{}
	err  error
}

func (p fixtureProcess) Done() <-chan struct{}                      { return p.done }
func (p fixtureProcess) Wait() error                                { return p.err }
func (fixtureProcess) Terminate(time.Duration, time.Duration) error { return nil }

type fixtureStateBucket struct {
	mu      sync.Mutex
	objects map[string]fixtureStateObject
	deleted []string
	version int
}

type fixtureStateObject struct {
	Key  string `xml:"Key"`
	Tag  string `xml:"ETag"`
	body []byte
}

func (b *fixtureStateBucket) saveState(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.objects[key] = fixtureStateObject{Key: key, Tag: `"terraform"`, body: []byte("{}")}
}

func (b *fixtureStateBucket) deletions() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.deleted)
}

func (b *fixtureStateBucket) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if r.URL.Path == "/state-fixture" || r.URL.Path == "/state-fixture/" {
		b.list(w, r)
		return
	}
	key, ok := strings.CutPrefix(r.URL.Path, "/state-fixture/")
	if !ok || !strings.HasPrefix(key, runstate.Prefix) {
		http.NotFound(w, r)
		return
	}
	value, exists := b.objects[key]
	switch r.Method {
	case http.MethodGet:
		if !exists {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
			return
		}
		w.Header().Set("ETag", value.Tag)
		w.Header().Set("X-Amz-Server-Side-Encryption", "AES256")
		_, _ = w.Write(value.body)
	case http.MethodPut:
		if exists && r.Header.Get("If-Match") != value.Tag || !exists && r.Header.Get("If-None-Match") != "*" ||
			r.Header.Get("X-Amz-Server-Side-Encryption") != "AES256" {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		b.version++
		tag := strconv.Quote(strconv.Itoa(b.version))
		b.objects[key] = fixtureStateObject{Key: key, Tag: tag, body: raw}
		w.Header().Set("ETag", tag)
	case http.MethodDelete:
		if !exists || r.Header.Get("If-Match") != value.Tag {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		b.deleted = append(b.deleted, key)
		delete(b.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (b *fixtureStateBucket) list(w http.ResponseWriter, r *http.Request) {
	prefix := r.URL.Query().Get("prefix")
	if r.Method != http.MethodGet || r.URL.Query().Get("list-type") != "2" || !strings.HasPrefix(prefix, runstate.Prefix) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	result := struct {
		XMLName xml.Name             `xml:"ListBucketResult"`
		Objects []fixtureStateObject `xml:"Contents"`
	}{}
	for key, object := range b.objects {
		if strings.HasPrefix(key, prefix) {
			result.Objects = append(result.Objects, object)
		}
	}
	_ = xml.NewEncoder(w).Encode(result)
}

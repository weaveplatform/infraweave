package lab

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitFixtureDownRestoresTheRecordedTerraformOnAReplacementRunner(t *testing.T) {
	t.Run("recorded executable", func(t *testing.T) { verifyFixtureDown(t, "") })
	t.Run("explicit override", func(t *testing.T) { verifyFixtureDown(t, "replacement-terraform") })
}

func verifyFixtureDown(t *testing.T, override string) {
	t.Helper()
	const (
		bucket   = "state-fixture"
		region   = "eu-north-1"
		account  = "123456789012"
		fixture  = "kek-cloud"
		revision = "0123456789abcdef0123456789abcdef01234567"
		pinned   = "pinned-terraform"
		lockID   = "00000000-0000-4000-8000-000000000001"
	)
	owner := journal.NewOwner()
	prefix := runstate.Prefix + owner + "/"
	root := filepath.Join("test", "terraform", "cloud", "kek", "aws", "run")
	location := journal.StateLocation{Bucket: bucket, Region: region}
	record := journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindCloudFixture, Owner: owner, Suite: fixture, Platform: "aws",
		Revision: revision, Terraform: pinned, CleanupSeconds: 60, State: &location,
		Clouds: map[string]*journal.Cloud{
			"aws": {Root: root, Identifiers: map[string]string{"account_id": account, "region": region}, Stages: map[string]string{fixture: "applying"}},
		},
	}
	if override != "" {
		record.State = nil
	}
	raw, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	stateKey := prefix + "aws/" + fixture + "/" + terraform.StateFile
	lockKey := stateKey + ".tflock"
	inputs := fmt.Sprintf(`{"ownership":{"owner":%q}}`, owner)
	journalKey := prefix + journal.File
	backend := &fixtureStateBackend{bucket: bucket, prefix: prefix, objects: map[string]string{
		journalKey: string(raw), stateKey: `{}`, prefix + "aws/" + fixture + "/" + terraform.VariablesFile: inputs,
		lockKey: fmt.Sprintf(`{"ID":%q,"Path":%q}`, lockID, bucket+"/"+stateKey),
	}}
	serveFixtureState(t, backend)
	recovery := t.TempDir()
	privateInputs := filepath.Join(recovery, "clouds", "aws", fixture, terraform.VariablesFile)
	lab, _ := labTools(t, repository(t))
	executable := pinned
	if override != "" {
		executable = override
	}
	var initialized, readback bool
	lab.commands = fixtureCommands(func(spec command.Spec) error {
		switch {
		case spec.Path == "git" && slices.Equal(spec.Args, []string{"rev-parse", "HEAD"}):
			_, err := fmt.Fprintln(spec.Stdout, revision)
			return err
		case spec.Path == "git" && slices.Equal(spec.Args, []string{"status", "--porcelain", "-z", "--untracked-files=all", "--ignored=matching", "--", root}):
			return nil
		case spec.Path == "aws" && slices.Equal(spec.Args, []string{"sts", "get-caller-identity", "--region", region, "--output", "json", "--no-cli-pager"}):
			_, err := fmt.Fprintf(spec.Stdout, `{"Account":%q}`, account)
			return err
		case spec.Path == "aws" && slices.Equal(spec.Args, []string{
			"resourcegroupstaggingapi", "get-resources", "--region", region,
			"--tag-filters", "Key=" + journal.OwnerLabel + ",Values=" + owner, "--output", "json", "--no-cli-pager",
		}):
			readback = true
			_, err := io.WriteString(spec.Stdout, `{"ResourceTagMappingList":[]}`)
			return err
		case spec.Path == executable && slices.Contains(spec.Args, "init") && slices.Contains(spec.Args, "-backend-config=key="+stateKey) &&
			slices.Contains(spec.Args, "-backend-config=use_lockfile=true"):
			backend.mu.Lock()
			_, locked := backend.objects[lockKey]
			backend.mu.Unlock()
			if locked {
				return fmt.Errorf("Terraform initialized before the recorded lock was released")
			}
			got, err := repofiles.Read(t, privateInputs)
			if err != nil {
				return fmt.Errorf("read the restored private inputs: %w", err)
			}
			if string(got) != inputs {
				return fmt.Errorf("the restored private inputs differ from the saved ones")
			}
			initialized = true
			return nil
		case spec.Path == executable && initialized && len(spec.Args) == 3 && slices.Equal(spec.Args[1:], []string{"state", "list"}):
			return nil
		default:
			return fmt.Errorf("unexpected recovery command %s %v", spec.Path, spec.Args)
		}
	})
	args := []string{
		"down", "--owner", owner, "--directory", recovery, "--state-bucket", bucket,
		"--state-region", region, "--state-profile", "fixture-state",
	}
	if override != "" {
		args = append(args, "--terraform", override)
	}
	occupied := t.TempDir()
	if err := os.WriteFile(filepath.Join(occupied, "unrelated.txt"), []byte("another run"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		extra   []string
		problem string
	}{
		{extra: []string{"--directory", occupied}, problem: "not empty"},
		{extra: []string{"--owner", "invalid"}, problem: "run owner is malformed"},
		{extra: []string{"--owner", journal.NewOwner()}, problem: "load the remote recovery journal"},
	} {
		_, diagnostics, code := runWith(t, lab, append(slices.Clone(args), tc.extra...)...)
		if code == 0 || !strings.Contains(diagnostics, tc.problem) {
			t.Fatalf("fixture recovery should refuse %v with %q: %d, %s", tc.extra, tc.problem, code, diagnostics)
		}
	}
	if initialized || readback {
		t.Fatal("refused recovery reached Terraform or provider readback")
	}
	if _, err := journal.Read(occupied); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused recovery wrote a receipt into an occupied directory: %v", err)
	}
	unlock := "--unlock=aws/" + fixture + "=" + lockID
	for _, tc := range []struct {
		extra   []string
		problem string
	}{
		{problem: unlock},
		{extra: []string{"--unlock=aws/" + fixture + "=00000000-0000-4000-8000-000000000002"}, problem: "has a different lock"},
		{extra: []string{"--unlock=azure/" + fixture + "=" + lockID}, problem: "requires the recorded checkout and Terraform root"},
	} {
		_, diagnostics, code := runWith(t, lab, append(slices.Clone(args), tc.extra...)...)
		if code == 0 || !strings.Contains(diagnostics, tc.problem) || initialized || readback {
			t.Fatalf("fixture recovery should refuse %v with %q before Terraform: %d, %s", tc.extra, tc.problem, code, diagnostics)
		}
	}
	for range 2 {
		out, diagnostics, code := runWith(t, lab, append(slices.Clone(args), unlock)...)
		var cleanup journal.Cleanup
		if code != 0 || json.Unmarshal([]byte(out), &cleanup) != nil || !cleanup.Passed || !cleanup.PrivateInputsRemoved || cleanup.Owner != owner {
			t.Fatalf("replacement runner cleanup: %d\n%s\n%s", code, out, diagnostics)
		}
	}
	receipt, err := journal.Read(recovery)
	if err != nil || receipt.State == nil || *receipt.State != location {
		t.Fatalf("the recovered receipt did not record its backend: %v", err)
	}
	for _, tc := range []struct {
		extra   []string
		problem string
	}{
		{extra: []string{"--owner", journal.NewOwner()}, problem: "belongs to another run"},
		{extra: []string{"--state-bucket", "other-state"}, problem: "backend differs from the fixture receipt"},
	} {
		_, diagnostics, code := runWith(t, lab, append(slices.Clone(args), tc.extra...)...)
		if code == 0 || !strings.Contains(diagnostics, tc.problem) {
			t.Fatalf("local receipt should refuse %v with %q: %d, %s", tc.extra, tc.problem, code, diagnostics)
		}
	}
	if !initialized || !readback {
		t.Fatal("cleanup omitted Terraform initialization or provider readback")
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.objects) != 0 || len(backend.deleted) != 4 || backend.deleted[0] != lockKey || backend.deleted[3] != journalKey {
		t.Fatalf("cleanup left %d objects and deleted %v", len(backend.objects), backend.deleted)
	}
	if _, err := os.Stat(filepath.Join(recovery, evidence.Directory, "cloud-readback.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(privateInputs); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restored private inputs remain after teardown: %v", err)
	}
}

func TestUnitFixtureRunRecordsContractResultAndVerifiedCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cloud fixture runner requires POSIX private file modes")
	}
	for _, tc := range []struct {
		name, failure      string
		denyCleanup, dirty bool
	}{
		{name: "passing contract"},
		{name: "passing contract on a modified checkout", dirty: true},
		{name: "test skipped", failure: "TestE2EAWSKMSLive"},
		{name: "injected apply failure", failure: "intentional cloud fixture failure"},
		{name: "teardown credentials change", denyCleanup: true},
	} {
		t.Run(tc.name, func(t *testing.T) { verifyFixtureRun(t, tc.failure, tc.denyCleanup, tc.dirty) })
	}
}

func TestUnitFixturePreflightRejectsInvalidRunsBeforeProvisioning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cloud fixture runner requires POSIX private file modes")
	}
	for _, tc := range []struct {
		name, problem, cloud, input      string
		extra                            []string
		missingInputs, noRepo, noGit     bool
		occupied, wrongAccount           bool
		missingTerraform, wrongTerraform bool
	}{
		{name: "missing inputs", missingInputs: true, problem: "supply one --cloud-inputs"},
		{name: "mismatched cloud", extra: []string{"--cloud", "google"}, problem: "--cloud must match"},
		{name: "package override", extra: []string{"--packages", "./cmd/..."}, problem: "own package checks"},
		{name: "unknown cloud", cloud: "unknown", problem: "has no checks for unknown"},
		{name: "invalid private inputs", input: `{"identifiers":{}}`, problem: "want the cloud identifiers"},
		{name: "no repository", noRepo: true, problem: "holds the go.mod"},
		{name: "no checkout revision", noGit: true, problem: "read fixture checkout revision"},
		{name: "missing state location", extra: []string{"--state-region="}, problem: "bucket, region and profile are required"},
		{name: "invalid owner", extra: []string{"--owner", "another-run"}, problem: "run owner is malformed"},
		{name: "occupied run directory", occupied: true, problem: "not empty"},
		{name: "no Terraform", missingTerraform: true, problem: "check Terraform"},
		{name: "unapproved Terraform", wrongTerraform: true, problem: "want Terraform " + deps.Terraform.Version},
		{name: "foreign provider account", wrongAccount: true, problem: "begin cloud fixture: check fixture provider identity"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const revision = "0123456789abcdef0123456789abcdef01234567"
			dir := t.TempDir()
			if tc.occupied {
				if err := os.WriteFile(filepath.Join(dir, "previous-run.txt"), []byte("existing run"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			owner := journal.NewOwner()
			backend := &fixtureStateBackend{bucket: "state-fixture", prefix: runstate.Prefix + owner + "/", objects: make(map[string]string)}
			serveFixtureState(t, backend)
			input := filepath.Join(t.TempDir(), "fixture.json")
			document := tc.input
			if document == "" {
				document = `{"identifiers":{"account_id":"123456789012","region":"eu-north-1"},"variables":{},"identities":{"tester":"tester"}}`
			}
			if err := os.WriteFile(input, []byte(document), 0o600); err != nil {
				t.Fatal(err)
			}
			lab, _ := labTools(t, repository(t))
			if tc.noRepo {
				lab.dir = t.TempDir()
			}
			lab.commands = fixtureCommands(func(spec command.Spec) error {
				switch {
				case spec.Path == "git" && (slices.Equal(spec.Args, []string{"rev-parse", "HEAD"}) ||
					len(spec.Args) == 4 && spec.Args[0] == "-C" && slices.Equal(spec.Args[2:], []string{"rev-parse", "HEAD"})):
					if tc.noGit {
						return fmt.Errorf("no Git checkout")
					}
					_, err := fmt.Fprintln(spec.Stdout, revision)
					return err
				case spec.Path == "git" && len(spec.Args) == 4 && spec.Args[0] == "-C" && slices.Equal(spec.Args[2:], []string{"status", "--porcelain"}):
					return nil
				case spec.Path == "terraform" && slices.Equal(spec.Args, []string{"version", "-json"}):
					if tc.missingTerraform {
						return fmt.Errorf("missing Terraform executable")
					}
					if tc.wrongTerraform {
						_, err := io.WriteString(spec.Stdout, `{"terraform_version":"0.1.0"}`)
						return err
					}
					if tc.wrongAccount {
						_, err := fmt.Fprintf(spec.Stdout, `{"terraform_version":%q}`, deps.Terraform.Version)
						return err
					}
				case tc.wrongAccount && spec.Path == "git" && spec.Args[0] == "status":
					return nil
				case tc.wrongAccount && spec.Path == "aws" && spec.Args[0] == "sts":
					_, err := io.WriteString(spec.Stdout, `{"Account":"000000000000"}`)
					return err
				}
				t.Errorf("fixture preflight should stop before starting %s %v", spec.Path, spec.Args)
				return fmt.Errorf("unexpected command during fixture preflight")
			})
			args := []string{"run", "kek-cloud", "--owner", owner, "--directory", dir, "--state-bucket", backend.bucket, "--state-profile", "fixture-state"}
			if !tc.missingInputs {
				cloud := tc.cloud
				if cloud == "" {
					cloud = "aws"
				}
				args = append(args, "--cloud-inputs", cloud+"="+input)
			}
			out, diagnostics, code := runWith(t, lab, append(args, tc.extra...)...)
			if code == 0 || out != "" || !strings.Contains(diagnostics, tc.problem) {
				t.Fatalf("fixture preflight did not name %q: %d\n%s\n%s", tc.problem, code, out, diagnostics)
			}
			if _, err := journal.Read(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("preflight wrote a deployment receipt: %v", err)
			}
			backend.mu.Lock()
			defer backend.mu.Unlock()
			if len(backend.objects) != 0 || len(backend.deleted) != 0 {
				t.Fatal("preflight wrote or removed remote recovery objects")
			}
		})
	}
}

func verifyFixtureRun(t *testing.T, failure string, denyCleanup, dirty bool) {
	t.Helper()
	const (
		bucket      = "state-fixture"
		region      = "eu-north-1"
		account     = "123456789012"
		fixture     = "kek-cloud"
		revision    = "0123456789abcdef0123456789abcdef01234567"
		profile     = "fixture-tester"
		signingKey  = "arn:aws:kms:" + region + ":" + account + ":key/00000000-0000-4000-8000-000000000001"
		federateKey = "arn:aws:kms:" + region + ":" + account + ":key/00000000-0000-4000-8000-000000000002"
	)
	owner := journal.NewOwner()
	prefix := runstate.Prefix + owner + "/"
	stateKey := prefix + "aws/" + fixture + "/" + terraform.StateFile
	inputsKey := prefix + "aws/" + fixture + "/" + terraform.VariablesFile
	backend := &fixtureStateBackend{bucket: bucket, prefix: prefix, objects: make(map[string]string)}
	serveFixtureState(t, backend)
	file := filepath.Join(t.TempDir(), "fixture.json")
	input := fmt.Sprintf(`{"identifiers":{"account_id":%q,"region":%q},"variables":{},"identities":{"tester":%q}}`, account, region, profile)
	if err := os.WriteFile(file, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	coverage := filepath.Join(directory, scenario.CoverLab, "tester", "coverage.out")
	repo := repository(t)
	lab, _ := labTools(t, repo)
	injected := strings.HasPrefix(failure, "intentional")
	lab.environ = func() []string {
		return []string{"AWS_PROFILE=fixture-provisioner", "GH_TOKEN=provisioning-only", fmt.Sprintf("INFRAWEAVE_LAB_FAIL_FIXTURE_AFTER_APPLY=%t", injected)}
	}
	var tested bool
	var scheduled []string
	tf := fixtureRunTerraform{
		root:     filepath.Join(repo, "test", "terraform", "cloud", "kek", "aws", "run"),
		stateKey: stateKey, owner: owner, signingKey: signingKey, federateKey: federateKey,
		saveState: func() error {
			backend.mu.Lock()
			defer backend.mu.Unlock()
			var saved journal.Deployment
			if err := json.Unmarshal([]byte(backend.objects[prefix+journal.File]), &saved); err != nil {
				return fmt.Errorf("read durable fixture journal: %w", err)
			}
			if saved.Clouds["aws"] == nil || saved.Clouds["aws"].Stages[fixture] != "applying" || !strings.Contains(backend.objects[inputsKey], owner) {
				return fmt.Errorf("apply started before saving its ownership and inputs")
			}
			backend.objects[stateKey] = `{}`
			return nil
		},
	}
	lab.commands = fixtureCommands(func(spec command.Spec) error {
		switch spec.Path {
		case "terraform":
			return tf.run(spec)
		case "go":
			if !tf.applied || tf.destroyed || !slices.Contains(spec.Env, "AWS_PROFILE="+profile) ||
				!slices.Contains(spec.Env, "INFRAWEAVE_TEST_AWSKMS_SIGNING_KEY="+signingKey) ||
				!slices.Contains(spec.Env, "INFRAWEAVE_TEST_AWSKMS_FEDERATION_KEY="+federateKey) ||
				slices.Contains(spec.Env, "AWS_PROFILE=fixture-provisioner") || slices.Contains(spec.Env, "GH_TOKEN=provisioning-only") {
				return fmt.Errorf("the contract did not receive the applied fixture and isolated tester profile")
			}
			if !slices.Contains(spec.Args, "./internal/platform/crypt/signer/awskms") || !slices.Contains(spec.Args, "^(TestE2EAWSKMSLive)$") ||
				!slices.Contains(spec.Args, "-coverprofile="+coverage) {
				return fmt.Errorf("the CLI did not select the AWS signer contract")
			}
			tested = true
			action := "pass"
			if failure != "" {
				action = "skip"
			}
			if err := os.WriteFile(coverage, []byte("mode: atomic\n"), 0o600); err != nil {
				return fmt.Errorf("write fixture coverage: %w", err)
			}
			_, err := fmt.Fprintf(spec.Stdout, `{"Action":%q,"Package":%q,"Test":"TestE2EAWSKMSLive","Output":%q}`+"\n",
				action, scenario.Module+"/internal/platform/crypt/signer/awskms", signingKey+" "+profile)
			return err
		case "git":
			if slices.Equal(spec.Args, []string{"rev-parse", "HEAD"}) || slices.Equal(spec.Args, []string{"-C", repo, "rev-parse", "HEAD"}) {
				_, err := fmt.Fprintln(spec.Stdout, revision)
				return err
			}
			if slices.Equal(spec.Args, []string{"-C", repo, "status", "--porcelain"}) {
				if dirty {
					_, err := fmt.Fprintln(spec.Stdout, " M internal/platform/crypt/signer/awskms/live_test.go")
					return err
				}
				return nil
			}
			if spec.Args[0] == "status" && slices.Contains(spec.Args, filepath.Join("test", "terraform", "cloud", "kek", "aws", "run")) {
				return nil
			}
		case "aws":
			switch spec.Args[0] {
			case "sts":
				callerAccount := account
				if denyCleanup && tf.applied {
					callerAccount = "000000000000"
				}
				_, err := fmt.Fprintf(spec.Stdout, `{"Account":%q}`, callerAccount)
				return err
			case "resourcegroupstaggingapi":
				if tf.destroyed && slices.Contains(spec.Args, "Key="+journal.OwnerLabel+",Values="+owner) {
					_, err := fmt.Fprintf(spec.Stdout, `{"ResourceTagMappingList":[{"ResourceARN":%q},{"ResourceARN":%q}]}`, signingKey, federateKey)
					return err
				}
			case "kms":
				if len(spec.Args) < 6 || spec.Args[4] != "--key-id" {
					return fmt.Errorf("missing key ID in KMS readback")
				}
				key := spec.Args[5]
				if tf.destroyed && (key == signingKey || key == federateKey) {
					scheduled = append(scheduled, key)
					_, err := fmt.Fprintf(spec.Stdout, `{"KeyMetadata":{"Arn":%q,"KeyState":"PendingDeletion","DeletionDate":1900000000}}`, key)
					return err
				}
			}
		}
		return fmt.Errorf("unexpected fixture command %s %v", spec.Path, spec.Args)
	})
	out, diagnostics, code := runWith(t, lab, "run", fixture, "--cloud", "aws", "--cloud-inputs", "aws="+file,
		"--owner", owner, "--directory", directory, "--state-bucket", bucket, "--state-region", region, "--state-profile", "fixture-state")
	var result journal.Result
	pass := failure == "" && !denyCleanup
	if err := json.Unmarshal([]byte(out), &result); err != nil || (code == 0) != pass || result.Passed != pass ||
		result.Suite != fixture || result.Cloud != "aws" || result.Revision != revision || result.Dirty != dirty || !strings.Contains(result.Error, failure) {
		t.Fatalf("fixture result did not match the contract outcome: %d\n%s\n%s", code, out, diagnostics)
	}
	if !tf.applied || tested == injected {
		t.Fatalf("the fixture ran the wrong lifecycle stages: applied=%t tested=%t", tf.applied, tested)
	}
	if strings.Contains(out+diagnostics, account) || strings.Contains(out+diagnostics, profile) {
		t.Fatal("the CLI exposed private fixture details")
	}
	var published journal.Result
	if err := journal.ReadJSON(filepath.Join(directory, evidence.Directory, journal.ResultFile), &published); err != nil ||
		published.Revision != revision || published.Dirty != dirty || published.Passed != result.Passed || published.Error != result.Error {
		t.Fatalf("published result differs from the CLI result: %+v, %v", published, err)
	}
	var cleanup journal.Cleanup
	if err := journal.ReadJSON(filepath.Join(directory, evidence.Directory, journal.CleanupFile), &cleanup); err != nil ||
		cleanup.Passed == denyCleanup || cleanup.PrivateInputsRemoved == denyCleanup || cleanup.Error != result.CleanupError {
		t.Fatalf("missing verified cleanup: %+v, %v", cleanup, err)
	}
	if denyCleanup {
		backend.mu.Lock()
		defer backend.mu.Unlock()
		if !strings.Contains(cleanup.Error, "check fixture provider identity") || tf.destroyed || len(backend.deleted) != 0 || len(backend.objects) != 3 {
			t.Fatalf("failed teardown did not preserve its recovery data: %+v", cleanup)
		}
		return
	}
	if !tf.destroyed || !slices.Equal(scheduled, []string{signingKey, federateKey}) {
		t.Fatalf("incomplete teardown: destroyed=%t scheduled=%d", tf.destroyed, len(scheduled))
	}
	report, err := repofiles.Read(t, filepath.Join(directory, evidence.Directory, "cloud-readback.json"))
	if err != nil || strings.Contains(string(report), account) || !strings.Contains(string(report), "[account_id]") {
		t.Fatalf("expected redacted provider report: %v", err)
	}
	if tested {
		if _, err := os.Stat(coverage); err != nil {
			t.Fatalf("cleanup did not retain the contract coverage: %v", err)
		}
		raw, err := repofiles.Read(t, filepath.Join(directory, evidence.Directory, "tester-go-test.log"))
		if err != nil || strings.Contains(string(raw), profile) || strings.Contains(string(raw), account) {
			t.Fatalf("test output exposed a credential reference or a private identifier: %v", err)
		}
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if len(backend.objects) != 0 || len(backend.deleted) != 3 || backend.deleted[2] != prefix+journal.File {
		t.Fatalf("verified cleanup left %d recovery objects", len(backend.objects))
	}
}

type fixtureRunTerraform struct {
	root, stateKey, owner, signingKey, federateKey string
	applied, destroyed                             bool
	saveState                                      func() error
}

func (r *fixtureRunTerraform) run(spec command.Spec) error {
	if slices.Equal(spec.Args, []string{"version", "-json"}) {
		_, err := fmt.Fprintf(spec.Stdout, `{"terraform_version":%q}`, deps.Terraform.Version)
		return err
	}
	if len(spec.Args) < 2 || spec.Args[0] != "-chdir="+r.root {
		return fmt.Errorf("unexpected Terraform root: %v", spec.Args)
	}
	switch spec.Args[1] {
	case "init":
		for _, setting := range []string{"key=" + r.stateKey, "encrypt=true", "use_lockfile=true"} {
			if !slices.Contains(spec.Args, "-backend-config="+setting) {
				return fmt.Errorf("missing Terraform backend setting %s", setting)
			}
		}
		return nil
	case "plan":
		for _, arg := range spec.Args {
			if path, ok := strings.CutPrefix(arg, "-out="); ok {
				return os.WriteFile(path, []byte("plan"), 0o600)
			}
		}
	case "apply":
		r.applied = true
		return r.saveState()
	case "output":
		_, err := fmt.Fprintf(spec.Stdout, `{"INFRAWEAVE_TEST_AWSKMS_SIGNING_KEY":%q,"INFRAWEAVE_TEST_AWSKMS_FEDERATION_KEY":%q}`, r.signingKey, r.federateKey)
		return err
	case "state":
		if r.destroyed {
			return nil
		}
		_, err := io.WriteString(spec.Stdout, "aws_kms_key.signing\naws_kms_key.federation\n")
		return err
	case "show":
		_, err := fmt.Fprintf(
			spec.Stdout,
			`{"values":{"root_module":{"resources":[{"mode":"managed","type":"aws_kms_key","values":{"arn":%q,"tags":{%q:%q}}},{"mode":"managed","type":"aws_kms_key","values":{"arn":%q,"tags":{%q:%q}}}]}}}`,
			r.signingKey,
			journal.OwnerLabel,
			r.owner,
			r.federateKey,
			journal.OwnerLabel,
			r.owner,
		)
		return err
	case "destroy":
		r.destroyed = true
		return nil
	}
	return fmt.Errorf("unexpected Terraform command %v", spec.Args)
}

func serveFixtureState(t *testing.T, backend *fixtureStateBackend) {
	t.Helper()
	s3 := httptest.NewServer(backend)
	t.Cleanup(s3.Close)
	t.Setenv("AWS_ENDPOINT_URL_S3", s3.URL)
	credentials := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(credentials, []byte("[fixture-state]\naws_access_key_id = FIXTURE\naws_secret_access_key = fixture-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentials)
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_SESSION_TOKEN", "")
}

type fixtureCommands func(command.Spec) error

func (f fixtureCommands) Start(spec command.Spec) (command.Process, error) {
	if err := f(spec); err != nil {
		return nil, err
	}
	return done{}, nil
}

type fixtureStateBackend struct {
	mu             sync.Mutex
	bucket, prefix string
	objects        map[string]string
	deleted        []string
}

func (b *fixtureStateBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := strings.TrimPrefix(r.URL.Path, "/"+b.bucket+"/")
	if r.URL.Query().Get("list-type") == "2" {
		prefix := r.URL.Query().Get("prefix")
		if !strings.HasPrefix(prefix, b.prefix) {
			http.Error(w, "unexpected run prefix", http.StatusBadRequest)
			return
		}
		b.list(w, prefix)
		return
	}
	if !strings.HasPrefix(key, b.prefix) {
		http.Error(w, "unexpected object key", http.StatusBadRequest)
		return
	}
	const tag = `"fixture-tag"`
	value, exists := b.objects[key]
	switch {
	case r.Method == http.MethodGet && exists:
		w.Header().Set("ETag", tag)
		w.Header().Set("X-Amz-Server-Side-Encryption", "AES256")
		_, _ = io.WriteString(w, value)
	case r.Method == http.MethodGet:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
	case r.Method == http.MethodPut && r.Header.Get("X-Amz-Server-Side-Encryption") == "AES256" &&
		(exists && r.Header.Get("If-Match") == tag || !exists && r.Header.Get("If-None-Match") == "*"):
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "unreadable checkpoint", http.StatusBadRequest)
			return
		}
		b.objects[key] = string(raw)
		w.Header().Set("ETag", tag)
	case r.Method == http.MethodDelete && exists && r.Header.Get("If-Match") == tag:
		b.deleted = append(b.deleted, key)
		delete(b.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusPreconditionFailed)
	}
}

func (b *fixtureStateBackend) list(w http.ResponseWriter, prefix string) {
	type object struct {
		Key string `xml:"Key"`
		Tag string `xml:"ETag"`
	}
	listing := struct {
		XMLName xml.Name `xml:"ListBucketResult"`
		Objects []object `xml:"Contents"`
	}{}
	for key := range b.objects {
		if strings.HasPrefix(key, prefix) {
			listing.Objects = append(listing.Objects, object{Key: key, Tag: `"fixture-tag"`})
		}
	}
	_ = xml.NewEncoder(w).Encode(listing)
}

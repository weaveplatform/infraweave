package cloudresources_test

import (
	"bytes"
	"errors"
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
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudresources"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/objectstoretest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

const requestToken = "request-token-0123456789"

// endpoint serves GitHub's token endpoint, minting minted-for-<audience>
// for the request token alone, and returns the variables that name it.
func endpoint(t *testing.T) []string {
	t.Helper()
	r := chi.NewRouter()
	r.Get("/token", func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "bearer "+requestToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"value":"minted-for-` + req.URL.Query().Get("audience") + `"}`))
	})
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	return []string{ciidentity.RequestURLVariable + "=" + s.URL + "/token?api-version=2.0", ciidentity.RequestTokenVariable + "=" + requestToken}
}

// drivers is an aws bootstrapped-cloud-resources profile of two packages
// and two identities.
func drivers() capabilityprofile.Definition {
	return capabilityprofile.Definition{
		HostingEnvironment: "aws", Name: "object-storage-drivers", RunTriggerCadence: capabilityprofile.CadenceWeeklyIfChanged,
		Runs: capabilityprofile.RunsGoPackages, ProvisionedTestInfrastructure: capabilityprofile.InfrastructureBootstrappedCloudResources,
		Packages: []capabilityprofile.Package{
			{Path: "./internal/platform/objectstore/s3", Run: "^TestE2ES3Cloud$"},
			{Path: "./internal/platform/objectstore/other", Run: "^TestE2EOther$"},
		},
		Inputs: []capabilityprofile.Input{
			{From: "OBJECTSTORE_AWS_BUCKET", To: "INFRAWEAVE_TEST_S3_BUCKET"},
			{From: "OBJECTSTORE_AWS_REGION", To: "INFRAWEAVE_TEST_S3_REGION"},
		},
		Identities: []capabilityprofile.Identity{
			{Name: "writer", AWS: &capabilityprofile.AWSIdentity{Role: "OBJECTSTORE_AWS_WRITER_ROLE", Region: "OBJECTSTORE_AWS_REGION"}},
			{Name: "deleter", AWS: &capabilityprofile.AWSIdentity{Role: "OBJECTSTORE_AWS_DELETER_ROLE", Region: "OBJECTSTORE_AWS_REGION"}},
		},
	}
}

// secrets are the values of the object-storage-drivers environment the
// fixture's variables hold.
var secrets = []string{
	"OBJECTSTORE_AWS_BUCKET=fixture-bucket-000000000000",
	"OBJECTSTORE_AWS_REGION=eu-west-1",
	"OBJECTSTORE_AWS_WRITER_ROLE=arn:aws:iam::000000000000:role/objectstore-writer",
	"OBJECTSTORE_AWS_DELETER_ROLE=arn:aws:iam::000000000000:role/objectstore-deleter",
}

// commands stands in for git and go: answer writes a go test's output
// and returns its exit status; git reports a clean checkout.
type commands struct {
	mu     sync.Mutex
	tests  []command.Spec
	answer func(s command.Spec, out io.Writer) int
	// tokens are the sign-in files each go test found, read while it ran.
	tokens []string
}

func (c *commands) Start(s command.Spec) (command.Process, error) {
	p := &process{done: make(chan struct{})}
	defer close(p.done)
	out := s.Stdout
	if out == nil {
		out = io.Discard
	}
	if filepath.Base(s.Path) == "git" {
		if slices.Contains(s.Args, "rev-parse") {
			_, _ = io.WriteString(out, "0123456789abcdef\n")
		}
		return p, nil
	}
	c.mu.Lock()
	c.tests = append(c.tests, s)
	for _, kv := range s.Env {
		if file, ok := strings.CutPrefix(kv, "AWS_WEB_IDENTITY_TOKEN_FILE="); ok {
			raw, _ := os.ReadFile(file) //nolint:gosec,forbidigo // the token file the run just wrote, outside the repository
			c.tokens = append(c.tokens, file+"="+string(raw))
		}
	}
	c.mu.Unlock()
	if c.answer != nil {
		if code := c.answer(s, out); code != 0 {
			p.err = &command.ExitError{Code: code}
		}
	}
	return p, nil
}

type process struct {
	done chan struct{}
	err  error
}

func (p *process) Done() <-chan struct{}                        { return p.done }
func (p *process) Wait() error                                  { <-p.done; return p.err }
func (p *process) Terminate(time.Duration, time.Duration) error { return nil }

// env is the value of key in s's environment, and whether it is set.
func env(s command.Spec, key string) (string, bool) {
	value, found := "", false
	for _, kv := range s.Env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			value, found = v, true
		}
	}
	return value, found
}

// run runs d with environ and c, its output into out, in a new run
// directory.
func run(t *testing.T, d capabilityprofile.Definition, environ []string, c *commands, out io.Writer) (journal.Result, string, error) {
	t.Helper()
	dir := t.TempDir()
	l := acceptancerun.Lab{Commands: c, Go: "go", Git: "git", Out: out, Progress: evidence.NewProgress(io.Discard, &evidence.Redactor{})}
	o := acceptancerun.Options{Suite: d, Root: "/repository", Directory: dir, Environ: environ}
	res, err := cloudresources.New().RunSuite(t.Context(), l, o)
	return res, dir, err
}

func TestUnitPreflightFailsNamingEveryMissingInput(t *testing.T) {
	d := drivers()
	token := endpoint(t)
	environ := append([]string{"PATH=/bin", "OBJECTSTORE_AWS_REGION=eu-west-1", "OBJECTSTORE_AWS_DELETER_ROLE="}, token...)
	p := &cloudresources.Provisioner{Environ: func() []string { return environ }}
	_, err := p.Preflight(t.Context(), testinfrastructure.Run{Suite: d})
	if !errors.Is(err, cloudresources.ErrPreflight) {
		t.Fatalf("Preflight = %v", err)
	}
	if !strings.Contains(err.Error(), "OBJECTSTORE_AWS_BUCKET, OBJECTSTORE_AWS_WRITER_ROLE, OBJECTSTORE_AWS_DELETER_ROLE") ||
		strings.Contains(err.Error(), "OBJECTSTORE_AWS_REGION") || errors.Is(err, ciidentity.ErrNoTokenEndpoint) {
		t.Errorf("Preflight = %v; want one error naming the three missing variables and nothing else", err)
	}
	_, err = (&cloudresources.Provisioner{Environ: func() []string { return []string{"PATH=/bin"} }}).Preflight(t.Context(), testinfrastructure.Run{Suite: d})
	if !errors.Is(err, ciidentity.ErrNoTokenEndpoint) || !strings.Contains(err.Error(), "OBJECTSTORE_AWS_REGION") {
		t.Errorf("Preflight outside a job = %v; want every variable and the token endpoint named", err)
	}
	if _, err := (&cloudresources.Provisioner{Environ: func() []string { return append(slices.Clone(secrets), token...) }}).Preflight(
		t.Context(), testinfrastructure.Run{Suite: d}); err != nil {
		t.Errorf("Preflight with every variable set = %v", err)
	}
	t.Setenv("OBJECTSTORE_AWS_BUCKET", "from-the-process")
	if _, err := cloudresources.New().Preflight(t.Context(), testinfrastructure.Run{Suite: d}); err == nil ||
		strings.Contains(err.Error(), "OBJECTSTORE_AWS_BUCKET,") {
		t.Errorf("Preflight of the process's environment = %v; want it to read the process's variables", err)
	}

	// The run fails in preflight, never skips, and runs nothing.
	c := &commands{}
	res, dir, err := run(t, d, environ, c, nil)
	if !errors.Is(err, cloudresources.ErrPreflight) || res.Passed || res.Skipped != "" || len(c.tests) != 0 || len(res.Phases) != 0 {
		t.Errorf("RunSuite = %+v, %v after %d tests; want a failed preflight that ran nothing", res, err, len(c.tests))
	}
	var written journal.Result
	if err := journal.ReadJSON(filepath.Join(dir, "profiles", "object-storage-drivers", journal.ResultFile), &written); err != nil ||
		written.Passed || !strings.Contains(written.Error, "OBJECTSTORE_AWS_BUCKET") || written.Revision != "0123456789abcdef" {
		t.Errorf("result.json = %+v, %v", written, err)
	}
}

func TestUnitEachIdentityRunsEveryPackageInOrder(t *testing.T) {
	d := drivers()
	c := &commands{}
	var out bytes.Buffer
	res, dir, err := run(t, d, append(slices.Clone(secrets), endpoint(t)...), c, &out)
	if err != nil || !res.Passed {
		t.Fatalf("RunSuite = %+v, %v", res, err)
	}
	got := make([]string, 0, len(c.tests))
	for _, s := range c.tests {
		id, _ := env(s, cloudresources.IdentityVariable)
		got = append(got, id+" "+strings.Join(s.Args, " "))
		if s.Path != "go" || s.Dir != "/repository" {
			t.Errorf("%s runs %s in %s", id, s.Path, s.Dir)
		}
		for key, want := range map[string]string{
			"GOWORK": "off", "INFRAWEAVE_TEST_S3_BUCKET": "fixture-bucket-000000000000", "INFRAWEAVE_TEST_S3_REGION": "eu-west-1",
			"AWS_ROLE_SESSION_NAME": "infraweave-lab-" + id, "AWS_REGION": "eu-west-1",
		} {
			if v, _ := env(s, key); v != want {
				t.Errorf("%s: %s=%q; want %q", id, key, v, want)
			}
		}
	}
	want := []string{
		"writer test -count=1 -v -run ^TestE2ES3Cloud$ ./internal/platform/objectstore/s3",
		"writer test -count=1 -v -run ^TestE2EOther$ ./internal/platform/objectstore/other",
		"deleter test -count=1 -v -run ^TestE2ES3Cloud$ ./internal/platform/objectstore/s3",
		"deleter test -count=1 -v -run ^TestE2EOther$ ./internal/platform/objectstore/other",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the go tests ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if cloudresources.IdentityVariable != objectstoretest.IdentityEnv {
		t.Errorf("the run sets %s; the contract reads %s", cloudresources.IdentityVariable, objectstoretest.IdentityEnv)
	}
	if len(res.Phases) != 2 || res.Phases[0].Name != "writer" || res.Phases[1].Name != "deleter" ||
		!res.Phases[0].Passed || res.Phases[1].Directory != "profiles/object-storage-drivers" {
		t.Errorf("phases = %+v", res.Phases)
	}
	profile := filepath.Join(dir, "profiles", "object-storage-drivers")
	var written journal.Result
	if err := journal.ReadJSON(filepath.Join(profile, journal.ResultFile), &written); err != nil || !written.Passed || written.CapabilityProfile != "aws/object-storage-drivers" {
		t.Errorf("result.json = %+v, %v", written, err)
	}
	raw, err := repofiles.Read(t, filepath.Join(profile, "identities.json"))
	if err != nil {
		t.Fatal(err)
	}
	identities := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for _, want := range []string{`"name": "writer"`, `"cloud": "aws"`, `"OBJECTSTORE_AWS_WRITER_ROLE"`, `"OBJECTSTORE_AWS_DELETER_ROLE"`} {
		if !strings.Contains(identities, want) {
			t.Errorf("identities.json lacks %s:\n%s", want, identities)
		}
	}
	for _, kv := range secrets {
		if _, v, _ := strings.Cut(kv, "="); strings.Contains(identities, v) {
			t.Errorf("identities.json carries the value %s", v)
		}
	}
	for _, id := range []string{"writer", "deleter"} {
		info, err := os.Stat(filepath.Join(profile, id+".log"))
		if err != nil {
			t.Errorf("%s's log: %v", id, err)
		} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s's log has mode %v", id, info.Mode().Perm())
		}
	}
	// Each identity's tests read its own token, which is gone once they
	// have run.
	token := func(id string) string {
		return filepath.Join(dir, cloudresources.SignInDirectory, id, ciidentity.AWSTokenFile) + "=minted-for-" + ciidentity.AWSAudience
	}
	if want := []string{token("writer"), token("writer"), token("deleter"), token("deleter")}; !slices.Equal(c.tokens, want) {
		t.Errorf("the tests read the tokens %q; want %q", c.tokens, want)
	}
	if _, err := os.Stat(filepath.Join(dir, cloudresources.SignInDirectory, "writer")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the writer's sign-in outlived its tests: %v", err)
	}
}

// The first identity to fail ends the run once every package has run as
// it, and the next identity never signs in.
func TestUnitAFailedIdentityEndsTheRun(t *testing.T) {
	c := &commands{answer: func(s command.Spec, out io.Writer) int {
		if slices.Contains(s.Args, "./internal/platform/objectstore/s3") {
			_, _ = io.WriteString(out, "--- FAIL: TestE2ES3Cloud\n")
			return 1
		}
		return 0
	}}
	res, dir, err := run(t, drivers(), append(slices.Clone(secrets), endpoint(t)...), c, nil)
	if !errors.Is(err, acceptancerun.ErrFailed) || res.Passed || !strings.Contains(err.Error(), "as writer") {
		t.Fatalf("RunSuite = %v", err)
	}
	if len(c.tests) != 2 || len(res.Phases) != 1 || res.Phases[0].Passed ||
		!strings.Contains(res.Phases[0].Error, "./internal/platform/objectstore/s3: ") || strings.Contains(res.Phases[0].Error, "other") ||
		!strings.Contains(res.Phases[0].Error, "profiles/object-storage-drivers/writer.log") {
		t.Errorf("after the writer failed: %d tests, phases %+v", len(c.tests), res.Phases)
	}
	if _, err := os.Stat(filepath.Join(dir, "profiles", "object-storage-drivers", "deleter.log")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the deleter ran: %v", err)
	}
}

func TestUnitAmbientCloudCredentialsNeverReachTheTests(t *testing.T) {
	ambient := []string{
		"AWS_ACCESS_KEY_ID=AKIAAMBIENT", "AWS_SECRET_ACCESS_KEY=ambient", "AWS_SESSION_TOKEN=ambient", "AWS_PROFILE=ambient",
		"AWS_ROLE_ARN=arn:aws:iam::000000000000:role/ambient", "AWS_WEB_IDENTITY_TOKEN_FILE=/ambient/token",
		"AZURE_CLIENT_ID=ambient", "AZURE_CLIENT_SECRET=ambient", "AZURE_TENANT_ID=ambient", "AZURE_FEDERATED_TOKEN_FILE=/ambient/token",
		"GOOGLE_APPLICATION_CREDENTIALS=/ambient/adc.json", "CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE=/ambient/adc.json",
	}
	c := &commands{}
	environ := append(append(slices.Clone(ambient), secrets...), endpoint(t)...)
	if _, _, err := run(t, drivers(), environ, c, nil); err != nil {
		t.Fatal(err)
	}
	if len(c.tests) != 4 {
		t.Fatalf("%d tests ran", len(c.tests))
	}
	for _, s := range c.tests {
		id, _ := env(s, cloudresources.IdentityVariable)
		for _, kv := range s.Env {
			if strings.Contains(kv, "ambient") || strings.Contains(kv, "AKIAAMBIENT") {
				t.Errorf("%s's tests see %s", id, kv)
			}
		}
		role, _ := env(s, "AWS_ROLE_ARN")
		if !strings.HasSuffix(role, "role/objectstore-"+id) {
			t.Errorf("%s's tests assume %s", id, role)
		}
		token, _ := env(s, "AWS_WEB_IDENTITY_TOKEN_FILE")
		if filepath.Base(filepath.Dir(token)) != id {
			t.Errorf("%s's tests read the token file %s", id, token)
		}
		for _, key := range []string{"AWS_ACCESS_KEY_ID", "AZURE_CLIENT_ID", "GOOGLE_APPLICATION_CREDENTIALS"} {
			if _, set := env(s, key); set {
				t.Errorf("%s's tests have %s set", id, key)
			}
		}
	}
}

// Each identity's log and infraweave-lab's output carry the variables' names in
// place of their values, even a value split across two writes.
func TestUnitTheLogsNameTheVariablesAndNeverTheirValues(t *testing.T) {
	c := &commands{answer: func(_ command.Spec, out io.Writer) int {
		_, _ = io.WriteString(out, "PUT s3://fixture-bucket-")
		_, _ = io.WriteString(out, "000000000000/key as arn:aws:iam::000000000000:role/objectstore-writer in eu-west-1\ndenied to account 000000000000\nno newline")
		return 0
	}}
	var out bytes.Buffer
	_, dir, err := run(t, drivers(), append(slices.Clone(secrets), endpoint(t)...), c, &out)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(dir, "profiles", "object-storage-drivers", "writer.log"))
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"the log": string(raw), "the output": out.String()} {
		if !strings.Contains(
			text,
			"PUT s3://[OBJECTSTORE_AWS_BUCKET]/key as [OBJECTSTORE_AWS_WRITER_ROLE] in [OBJECTSTORE_AWS_REGION]\ndenied to account [account_id]\nno newline",
		) ||
			strings.Contains(text, "000000000000") ||
			strings.Contains(text, "eu-west-1") {
			t.Errorf("%s:\n%s", name, text)
		}
	}
}

// A sign-in the endpoint refuses fails the identity's phase, and its tests
// never run.
func TestUnitARefusedSignInFailsThePhase(t *testing.T) {
	c := &commands{}
	environ := append(slices.Clone(secrets), endpoint(t)[0], ciidentity.RequestTokenVariable+"=wrong")
	res, _, err := run(t, drivers(), environ, c, nil)
	if !errors.Is(err, acceptancerun.ErrFailed) || len(c.tests) != 0 || len(res.Phases) != 1 ||
		!strings.Contains(res.Phases[0].Error, "401") || strings.Contains(res.Phases[0].Error, "000000000000") {
		t.Errorf("RunSuite = %+v, %v after %d tests", res.Phases, err, len(c.tests))
	}
}

// The run takes no --features or --tags, fails without the checkout's
// revision, and without a run directory it can write to.
func TestUnitRunSuiteRefusesWhatItCannotRun(t *testing.T) {
	environ := append(slices.Clone(secrets), endpoint(t)...)
	l := acceptancerun.Lab{Commands: &commands{}, Go: "go", Git: "git"}
	for name, o := range map[string]acceptancerun.Options{
		"features": {Suite: drivers(), Features: []string{"features/x.feature"}},
		"tags":     {Suite: drivers(), Tags: "@x"},
	} {
		o.Directory, o.Environ = t.TempDir(), environ
		if _, err := cloudresources.New().RunSuite(t.Context(), l, o); !errors.Is(err, cloudresources.ErrRun) {
			t.Errorf("%s: %v", name, err)
		}
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cloudresources.New().RunSuite(t.Context(), l, acceptancerun.Options{Suite: drivers(), Directory: file, Environ: environ}); !errors.Is(err, cloudresources.ErrRun) {
		t.Errorf("a run directory that is a file: %v", err)
	}
	noGit := acceptancerun.Lab{Commands: failing{}, Go: "go", Git: "git"}
	if _, err := cloudresources.New().
		RunSuite(t.Context(), noGit, acceptancerun.Options{Suite: drivers(), Directory: t.TempDir(), Environ: environ}); !errors.Is(
		err,
		cloudresources.ErrRun,
	) {
		t.Errorf("without git: %v", err)
	}
}

// failing starts nothing.
type failing struct{}

func (failing) Start(command.Spec) (command.Process, error) {
	return nil, errors.New("no such command")
}

func TestUnitBootstrappedCloudResourcesProvisionNothing(t *testing.T) {
	var p testinfrastructure.Provisioner = cloudresources.New()
	r := testinfrastructure.Run{Directory: t.TempDir()}
	j, err := p.Up(t.Context(), r)
	if err != nil || j.Owner != "" {
		t.Errorf("Up = %+v, %v; want a journal without an owner", j, err)
	}
	if d, err := p.Attach(t.Context(), r, j); err != nil || d.Schema != 0 {
		t.Errorf("Attach = %+v, %v; want no manifest", d, err)
	}
	if err := p.Diagnostics(t.Context(), r); err != nil {
		t.Errorf("Diagnostics = %v", err)
	}
	if c, err := p.Down(t.Context(), r); err != nil || !c.Passed {
		t.Errorf("Down = %+v, %v", c, err)
	}
	if entries, _ := os.ReadDir(r.Directory); len(entries) != 0 {
		t.Errorf("the run directory holds %v", entries)
	}
}

package managedcloudplatform

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// The values a run holds that no evidence may carry. Each is in the
// forms the real ones take.
const (
	plantedAccount      = "123456789012"
	plantedTenant       = "11111111-2222-3333-4444-555555555555"
	plantedSubscription = "66666666-7777-8888-9999-000000000000"
	plantedProject      = "main-project-481516"
	plantedProjectNum   = "987654321098"
	plantedEmail        = "operator.person@example.org"
	plantedStateAccount = "210987654321"
	plantedRoleARN      = "arn:aws:iam::" + plantedStateAccount + ":role/planted-run-state"
	plantedJWT          = "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJsYWIifQ.c2lnbmF0dXJlMDAwMQ"
	plantedEnvSecret    = "ghs_plantedEnvironmentSecret0123"
	plantedFileToken    = "web-identity-token-file-contents-0001"
	plantedRequestToken = "request-token-of-the-job-0001"
	plantedGroup        = "run-gitlab-group"
	plantedPassword     = "pa55-planted-in-a-url"
	plantedPEM          = "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7\n-----END PRIVATE KEY-----"
)

// plantedValues are what the walk of the evidence looks for.
var plantedValues = []string{
	plantedAccount, plantedTenant, plantedSubscription, plantedProject, plantedProjectNum, plantedEmail,
	plantedStateAccount, plantedRoleARN, plantedJWT, plantedEnvSecret, plantedFileToken, plantedRequestToken,
	plantedGroup, plantedPassword, "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7",
}

// leak is a log line that quotes every planted value, as a provider's
// error or a tool's echo does.
var leak = strings.Join([]string{
	"Error: AccessDenied on account " + plantedAccount + " as " + plantedRoleARN,
	"tenant " + plantedTenant + " /subscriptions/" + plantedSubscription + "/resourceGroups/planted-rg",
	"project " + plantedProject + " number " + plantedProjectNum + " projects/" + plantedProjectNum + "/zones",
	"contact " + plantedEmail + " token " + plantedJWT,
	"postgres://infraweave:" + plantedPassword + "@127.0.0.1:5432/infraweave",
	"env " + plantedEnvSecret + " file " + plantedFileToken + " request " + plantedRequestToken + " group " + plantedGroup,
	plantedPEM,
}, "\n") + "\n"

// plant appends text to the file at path, creating it.
func plant(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// diagnosable is a hosted and attached run whose journal carries every
// kind of identifier and whose records, logs and environment carry the
// planted values.
func diagnosable(t *testing.T) *teardownRun {
	t.Helper()
	r := newTeardownRun(t)
	r.up(t)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(plantedFileToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.platform.RunStateRole = plantedRoleARN
	r.platform.Environ = func() []string {
		return []string{
			"PATH=/bin", "AWS_WEB_IDENTITY_TOKEN_FILE=" + token, "AWS_ROLE_ARN=" + plantedRoleARN,
			"LAB_UPLOAD_SECRET=" + plantedEnvSecret, "SHORT_TOKEN=abc",
		}
	}
	getenv := r.platform.Getenv
	r.platform.Getenv = func(name string) string {
		switch name {
		case ciidentity.RequestTokenVariable:
			return plantedRequestToken
		case EnvGitLabGroup:
			return plantedGroup
		}
		return getenv(name)
	}
	r.rewriteJournal(t, func(d *journal.Deployment) {
		for _, c := range d.Clouds {
			c.Identifiers["account_id"] = plantedAccount
			c.Identifiers["tenant_id"] = plantedTenant
			c.Identifiers["subscription_id"] = plantedSubscription
			c.Identifiers["project_id"] = plantedProject
			c.Identifiers["project_number"] = plantedProjectNum
		}
	})
	return r
}

// stageLogs are the log of every stage the run applied.
func (r *teardownRun) stageLogs() []string {
	logs := make([]string, 0, 1+2*len(workerClouds))
	logs = append(logs, filepath.Join(r.stagePath("", capabilityprofile.RootHostingDeployment), terraform.LogFile))
	for _, cloud := range workerClouds {
		for _, role := range []capabilityprofile.RootRole{capabilityprofile.RootWorkerCluster, capabilityprofile.RootWorkerPoolDeployment} {
			logs = append(logs, filepath.Join(r.stagePath(cloud, role), terraform.LogFile))
		}
	}
	return logs
}

// diagnose runs Diagnostics and returns its error.
func (r *teardownRun) diagnose(t *testing.T) error {
	t.Helper()
	r.platform.Kube = r.teardown
	return r.platform.Diagnostics(t.Context(), r.run())
}

// published reads the evidence file name of the run.
func (r *teardownRun) published(t *testing.T, name string) string {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(r.directory, evidence.Directory, filepath.FromSlash(name)))
	if err != nil {
		t.Fatalf("the evidence lacks %s: %v", name, err)
	}
	return string(raw)
}

// evidenceFiles are the slash-separated names of every file below the
// run's evidence directory.
func (r *teardownRun) evidenceFiles(t *testing.T) []string {
	t.Helper()
	var names []string
	root := filepath.Join(r.directory, evidence.Directory)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		names = append(names, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(names)
	return names
}

func TestUnitDiagnosticsPublishTheRedactedJournalReviewAndManifest(t *testing.T) {
	r := diagnosable(t)
	manifest := `{"owner":"` + r.owner + `","platform":{"keyFiles":{"alpha":` +
		jsonString(filepath.Join(r.directory, OnboardingDirectory, "alpha.key")) + `,"beta":"C:\\runner\\onboarding\\beta.key"}},` +
		`"services":{"postgres":{"dsn":"postgres://infraweave:` + plantedPassword + `@127.0.0.1:5432/infraweave"}}}`
	plant(t, filepath.Join(r.directory, ReviewFile), `{"passed":false,"problem":"`+plantedAccount+` `+plantedEmail+`"}`)
	plant(t, filepath.Join(r.directory, "acceptance.json"), manifest)
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	deployment := r.published(t, "deployment.json")
	if !strings.Contains(deployment, r.owner) || !strings.Contains(deployment, "[account_id]") || strings.Contains(deployment, plantedAccount) {
		t.Errorf("the journal evidence %s", deployment)
	}
	if got := r.published(t, ReviewFile); strings.Contains(got, plantedAccount) || strings.Contains(got, plantedEmail) || !strings.Contains(got, "[email]") {
		t.Errorf("the review evidence %s", got)
	}
	var published struct {
		Platform struct {
			KeyFiles map[string]string `json:"keyFiles"`
		} `json:"platform"`
		Services struct {
			Postgres struct {
				DSN string `json:"dsn"`
			} `json:"postgres"`
		} `json:"services"`
	}
	if err := json.Unmarshal([]byte(r.published(t, "acceptance.json")), &published); err != nil {
		t.Fatal(err)
	}
	if got := published.Platform.KeyFiles; got["alpha"] != "alpha.key" || got["beta"] != "beta.key" || len(got) != 2 {
		t.Errorf("the key files %v are not named by their base names", got)
	}
	if strings.Contains(published.Services.Postgres.DSN, plantedPassword) {
		t.Errorf("the manifest's DSN %q carries its password", published.Services.Postgres.DSN)
	}
	if slices.Contains(r.evidenceFiles(t), journal.CleanupFile) {
		t.Error("a cleanup that never ran has evidence")
	}
	plant(t, filepath.Join(r.directory, journal.CleanupFile), `{"passed":false,"error":"cleanup of `+plantedAccount+` failed"}`)
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	if got := r.published(t, journal.CleanupFile); !strings.Contains(got, "cleanup of [account_id] failed") {
		t.Errorf("the cleanup evidence %s", got)
	}
}

// jsonString is s as a JSON string.
func jsonString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func TestUnitDiagnosticsPublishEachStartedStagesLog(t *testing.T) {
	r := diagnosable(t)
	for _, log := range r.stageLogs() {
		plant(t, log, "applied "+filepath.Base(filepath.Dir(log))+" in "+plantedAccount+"\n")
	}
	pending := r.stagePath("gcp", capabilityprofile.RootWorkerPoolDeployment)
	r.rewriteJournal(t, func(d *journal.Deployment) {
		d.Clouds["gcp"].Stages[string(capabilityprofile.RootWorkerPoolDeployment)] = stages.StatusPending
		d.Clouds["azure"].Stages[string(capabilityprofile.RootWorkerCluster)] = stages.StatusApplying
		d.Clouds["aws"].Stages[string(capabilityprofile.RootRunnerServices)] = stages.StatusApplied
	})
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	files := r.evidenceFiles(t)
	for _, want := range []string{
		"hosting/terraform.log", "hosting/outputs.json",
		"aws/cluster/terraform.log", "aws/cluster/outputs.json", "aws/pool-deployment/terraform.log", "aws/pool-deployment/outputs.json",
		"azure/cluster/terraform.log", "azure/pool-deployment/terraform.log", "azure/pool-deployment/outputs.json",
		"gcp/cluster/terraform.log", "gcp/cluster/outputs.json",
	} {
		if !slices.Contains(files, want) {
			t.Errorf("the evidence %v lacks %s", files, want)
		}
	}
	for _, unwanted := range []string{"gcp/pool-deployment/terraform.log", "azure/cluster/outputs.json", "runner-services/terraform.log"} {
		if slices.Contains(files, unwanted) {
			t.Errorf("the evidence holds %s of a stage that is pending, unfinished or kept elsewhere", unwanted)
		}
	}
	if _, err := os.Stat(filepath.Join(pending, terraform.LogFile)); err != nil {
		t.Errorf("the pending stage had no log to leave out: %v", err)
	}
	if got := r.published(t, "aws/cluster/terraform.log"); !strings.HasSuffix(got, "applied cluster in [account_id]\n") {
		t.Errorf("the stage's log %q", got)
	}
	if got := r.published(t, "hosting/outputs.json"); !strings.Contains(got, `"platform"`) {
		t.Errorf("the hosting stage's outputs %s", got)
	}
}

func TestUnitDiagnosticsReportWhatTheyCannotReadAndKeepGoing(t *testing.T) {
	r := diagnosable(t)
	// The hosting stage's log is a directory, so it cannot be read; the
	// review is not JSON the sweep minds; the manifest does not decode; the
	// environment names no roots; there is no run state store.
	logPath := filepath.Join(r.stagePath("", capabilityprofile.RootHostingDeployment), terraform.LogFile)
	if err := os.Remove(logPath); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(logPath, 0o700); err != nil {
		t.Fatal(err)
	}
	plant(t, filepath.Join(r.directory, "acceptance.json"), "{")
	plant(t, filepath.Join(r.directory, TunnelDirectory, tunnelResult), "[")
	plant(t, filepath.Join(r.directory, journal.CleanupFile), "{}")
	r.platform.RunState = nil
	err := r.diagnose(t)
	if err == nil {
		t.Fatal("unreadable pieces were not reported")
	}
	for _, want := range []string{"read hosting/terraform.log", "decode acceptance.json", "the tunnel's result", "outputs of aws/cluster", "no run-state store"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
	files := r.evidenceFiles(t)
	for _, want := range []string{"deployment.json", "cleanup.json", "aws/cluster/terraform.log", "aws-kubernetes-cleanup.log", "azure-kubernetes-cleanup.log"} {
		if !slices.Contains(files, want) {
			t.Errorf("the failures stopped the evidence %v short of %s", files, want)
		}
	}
	r.platform.Environment = func(string) (capabilityprofile.Environment, error) {
		return capabilityprofile.Environment{}, errors.New("no environment")
	}
	if err := r.diagnose(t); err == nil || !strings.Contains(err.Error(), "no environment") {
		t.Errorf("a hosting environment that cannot be read gave %v", err)
	}
}

func TestUnitDiagnosticsNeedAJournal(t *testing.T) {
	p := &Platform{}
	err := p.Diagnostics(t.Context(), testinfrastructure.Run{Directory: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "diagnostics") {
		t.Errorf("a run without a journal kept evidence: %v", err)
	}
}

func TestUnitDiagnosticsReadEveryReachableCluster(t *testing.T) {
	r := diagnosable(t)
	r.teardown.set(func(k *teardownKube) {
		k.answer = func(cloud string, args []string) (int, string) {
			if strings.Join(args, " ") == "get nodes -o wide" {
				return 0, "NAME STATUS\nnode-" + cloud + " Ready\n"
			}
			return 0, ""
		}
	})
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	for _, cloud := range workerClouds {
		if got := r.published(t, cloud+"-kubernetes-provision.log"); !strings.Contains(got, "node-"+cloud+" Ready") {
			t.Errorf("%s's cluster evidence %s", cloud, got)
		}
	}
	seen := map[string]bool{}
	for _, call := range r.teardown.recorded() {
		seen[call[0]] = true
	}
	if !seen["aws"] || !seen["azure"] || !seen["gcp"] {
		t.Errorf("kubectl reached %v", seen)
	}
	plant(t, filepath.Join(r.directory, journal.CleanupFile), "{}")
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	if got := r.evidenceFiles(t); !slices.Contains(got, "aws-kubernetes-cleanup.log") {
		t.Errorf("after the cleanup record the evidence holds %v", got)
	}
}

func TestUnitDiagnosticsContinuePastAnUnreachableCluster(t *testing.T) {
	r := diagnosable(t)
	// azure's kubeconfig is gone, gcp's evidence file cannot be written,
	// and aws still answers.
	if err := os.Remove(filepath.Join(r.directory, "azure", KubeconfigFile)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(r.directory, evidence.Directory, "gcp-kubernetes-provision.log"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := r.diagnose(t)
	if err == nil || !strings.Contains(err.Error(), "gcp kubernetes") {
		t.Fatalf("the cluster whose evidence could not be written gave %v", err)
	}
	files := r.evidenceFiles(t)
	if !slices.Contains(files, "aws-kubernetes-provision.log") || slices.Contains(files, "azure-kubernetes-provision.log") {
		t.Errorf("the evidence holds %v", files)
	}
	if !slices.Contains(files, "deployment.json") {
		t.Errorf("the journal evidence is missing from %v", files)
	}
}

func TestUnitDiagnosticsNeedNoClusterWithoutANamespace(t *testing.T) {
	r := diagnosable(t)
	r.rewriteJournal(t, func(d *journal.Deployment) {
		for _, c := range d.Clouds {
			c.Setup, c.Hosting = nil, nil
		}
	})
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	for _, name := range r.evidenceFiles(t) {
		if strings.Contains(name, "kubernetes") {
			t.Errorf("a cloud without a namespace has evidence %s", name)
		}
	}
	r.rewriteJournal(t, func(d *journal.Deployment) {
		for _, c := range d.Clouds {
			c.Hosting = json.RawMessage(`{"namespace":"iw-workers"}`)
		}
	})
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	if got := r.evidenceFiles(t); !slices.Contains(got, "aws-kubernetes-provision.log") {
		t.Errorf("the hosting's namespace was not read: %v", got)
	}
}

func TestUnitANamespaceThatWillNotGoIsExplained(t *testing.T) {
	r := diagnosable(t)
	held := namespaceHeld(func(time.Duration) bool { return false })
	var aggregated journal.Cleanup
	var downErr error
	synctest.Test(t, func(t *testing.T) {
		r.teardown.set(func(k *teardownKube) {
			k.answer = func(cloud string, args []string) (int, string) {
				switch call := strings.Join(args, " "); {
				case strings.HasSuffix(call, "jsonpath={.status.phase}"):
					return 0, "Terminating"
				case strings.HasPrefix(call, "get pods") && strings.HasSuffix(call, "-o name"):
					return 0, "pod/controller-0\n"
				case strings.Contains(call, "logs pod/controller-0") && strings.Contains(call, "--previous"):
					return 1, "no previous"
				case strings.Contains(call, "logs pod/controller-0"):
					return 0, "level=error msg=\"pool bind refused\" account=" + plantedAccount + " " + plantedEmail + "\n"
				case strings.HasPrefix(call, "get deployments"):
					return 0, "NAME READY STATUS\npod/controller-0 0/1 CrashLoopBackOff\n"
				}
				return held(cloud, args)
			}
		})
		aggregated, downErr = r.down(t, DownOptions{})
	})
	errorIs(t, downErr, ErrCleanup)
	if !strings.Contains(cloudOf(t, aggregated, "aws").Error, "finalizers remaining") {
		t.Fatalf("the cleanup did not stop on the namespace: %+v", aggregated)
	}
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	blockers := r.published(t, "aws/namespace-blockers.txt")
	if !strings.Contains(blockers, "iw-workers is terminating: "+finalizer) {
		t.Errorf("the namespace's blockers %q", blockers)
	}
	log := r.published(t, "aws-kubernetes-cleanup.log")
	for _, want := range []string{"==== nodes", "pool bind refused", "CrashLoopBackOff", "[account_id]"} {
		if !strings.Contains(log, want) {
			t.Errorf("the cluster evidence lacks %q:\n%s", want, log)
		}
	}
	for _, leaked := range []string{plantedAccount, plantedEmail} {
		if strings.Contains(log, leaked) || strings.Contains(r.progress.String(), leaked) {
			t.Errorf("%s reached the cluster evidence or the progress", leaked)
		}
	}
	if out := r.progress.String(); !strings.Contains(out, "::group::aws Kubernetes cleanup diagnostics: namespace iw-workers") ||
		!strings.Contains(out, "-- pod/controller-0 log, last 40 lines") {
		t.Errorf("the progress lacks the cluster's summary:\n%s", out)
	}
	// Secrets are listed by name and label, never read.
	for _, call := range r.teardown.recorded() {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, " get secret") && !strings.Contains(joined, "-o name") && !strings.Contains(joined, "custom-columns=") {
			t.Errorf("kubectl read a Secret: %s", joined)
		}
	}
}

// A namespace that is not terminating has no blockers to explain.
func TestUnitANamespaceThatIsNotTerminatingHasNoBlockerFile(t *testing.T) {
	r := diagnosable(t)
	r.teardown.set(func(k *teardownKube) {
		k.answer = func(_ string, args []string) (int, string) {
			if strings.HasSuffix(strings.Join(args, " "), "jsonpath={.status.phase}") {
				return 0, "Active"
			}
			return 0, ""
		}
	})
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	for _, name := range r.evidenceFiles(t) {
		if strings.HasSuffix(name, "namespace-blockers.txt") {
			t.Errorf("an active namespace has %s", name)
		}
	}
}

func TestUnitDiagnosticsKeepTheRunnerServicesAndTheTunnel(t *testing.T) {
	r := diagnosable(t)
	plant(t, filepath.Join(r.directory, ServicesDirectory, terraform.LogFile), leak)
	plant(t, filepath.Join(r.directory, TunnelDirectory, tunnelResult), `{"id":"stop-nonce-0001","ready":true,"requested":false,"success":false,"exited":"signal"}`)
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	files := r.evidenceFiles(t)
	for _, want := range []string{"services/terraform.log", "tunnel/result.json"} {
		if !slices.Contains(files, want) {
			t.Errorf("the evidence %v lacks %s", files, want)
		}
	}
	if got := r.published(t, "services/terraform.log"); strings.Contains(got, "PRIVATE KEY") || strings.Contains(got, plantedAccount) {
		t.Errorf("the services' log %s", got)
	}
	if got := r.published(t, "tunnel/result.json"); !strings.Contains(got, `"exited": "signal"`) || strings.Contains(got, "stop-nonce") {
		t.Errorf("the tunnel's result %s", got)
	}
}

func TestUnitDiagnosticsReportAServicesLogTheyCannotKeep(t *testing.T) {
	r := diagnosable(t)
	// The services' own log is a directory, so its diagnostics fail, and
	// the services directory's evidence is a file, so it cannot be listed.
	if err := os.MkdirAll(filepath.Join(r.directory, ServicesDirectory, terraform.LogFile), 0o700); err != nil {
		t.Fatal(err)
	}
	plant(t, filepath.Join(r.directory, ServicesDirectory, evidence.Directory), "not a directory")
	err := r.diagnose(t)
	if err == nil {
		t.Fatal("services whose evidence cannot be read reported nothing")
	}
	if !slices.Contains(r.evidenceFiles(t), "deployment.json") {
		t.Error("the services' failure stopped the journal's evidence")
	}
}

func TestUnitEvidenceNeverHoldsAnIdentifierSecretOrKey(t *testing.T) {
	r := diagnosable(t)
	r.platform.Commands = sensitiveOutputs{inner: r.router}
	for _, log := range r.stageLogs() {
		plant(t, log, leak)
	}
	plant(t, filepath.Join(r.directory, ServicesDirectory, terraform.LogFile), leak)
	plant(t, filepath.Join(r.directory, TunnelDirectory, tunnelResult), `{"ready":true}`)
	plant(t, filepath.Join(r.directory, ReviewFile), `{"problem":`+jsonString(leak)+`}`)
	plant(t, filepath.Join(r.directory, "acceptance.json"), `{"owner":"`+r.owner+`","note":`+jsonString(leak)+`}`)
	// The planted secrets are the run's real ones, and the journal and the
	// cleanup record quote them in their errors.
	secrets, err := readSecrets(r.directory)
	if err != nil {
		t.Fatal(err)
	}
	secretValues := []string{
		secrets.Operator.Secret, secrets.BreakGlass.Password, secrets.BreakGlass.Hash, secrets.IDP.ClientSecret,
		secrets.IDP.UserPassword, secrets.IDP.UserPasswordBcrypt, secrets.IDP.UserEmail,
	}
	r.rewriteJournal(t, func(d *journal.Deployment) {
		d.Clouds["aws"].Cluster = json.RawMessage(`{"id":"c","name":"n","note":` + jsonString(strings.Join(secretValues, " ")+" "+leak) + `}`)
	})
	cleanup := journal.Cleanup{Owner: r.owner, Error: strings.Join(secretValues, " ") + " " + leak}
	if err := journal.WriteJSON(filepath.Join(r.directory, journal.CleanupFile), &cleanup); err != nil {
		t.Fatal(err)
	}
	for _, source := range append(r.stageLogs(), filepath.Join(r.directory, SecretsFile)) {
		if raw, err := repofiles.Read(t, source); err != nil || !strings.Contains(string(raw), "PRIVATE KEY") && !strings.Contains(string(raw), secrets.Operator.Secret) {
			t.Fatalf("%s holds nothing to redact: %v", source, err)
		}
	}
	r.teardown.set(func(k *teardownKube) {
		k.answer = func(_ string, args []string) (int, string) {
			switch strings.Join(args, " ") {
			case "get nodes -o wide", "get pods --namespace iw-workers -o name":
				return 0, leak + "pod/controller-0\n"
			}
			return 0, leak
		}
	})
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	files := r.evidenceFiles(t)
	if len(files) < 20 {
		t.Fatalf("the evidence holds only %v", files)
	}
	email := regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+\.[A-Za-z]{2,}`)
	for _, name := range files {
		text := r.published(t, name)
		for _, value := range append(append(slices.Clone(plantedValues), unknownSecret), secretValues...) {
			if strings.Contains(text, value) {
				t.Errorf("evidence/%s holds %q", name, value)
			}
		}
		for _, form := range []string{"PRIVATE KEY", "-----BEGIN PRIVATE", "infraweave:", ":" + plantedPassword} {
			if strings.Contains(text, form) {
				t.Errorf("evidence/%s holds %q", name, form)
			}
		}
		if got := email.FindString(text); got != "" {
			t.Errorf("evidence/%s holds the e-mail address %q", name, got)
		}
		if runtime.GOOS != "windows" {
			info, err := os.Stat(filepath.Join(r.directory, evidence.Directory, filepath.FromSlash(name)))
			if err != nil || info.Mode().Perm()&0o077 != 0 {
				t.Errorf("evidence/%s is readable by others: %v %v", name, info, err)
			}
		}
	}
	if got := r.published(t, "hosting/terraform.log"); !strings.Contains(got, "[redacted private key]") || !strings.Contains(got, "[account_id]") ||
		!strings.Contains(got, "[email]") || !strings.Contains(got, "[run_state_role]") {
		t.Errorf("the log was not redacted by the redactor: %s", got)
	}
}

func TestUnitPrivateFilesAreNeverPublished(t *testing.T) {
	w := evidenceWriter{directory: t.TempDir(), redactor: &evidence.Redactor{}}
	for _, name := range neverPublished {
		for _, as := range []string{name, "aws/cluster/" + name, name + "/inner.txt"} {
			if err := w.text(as, "private"); !errors.Is(err, ErrNeverPublished) {
				t.Errorf("publishing %s gave %v", as, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(w.directory, evidence.Directory)); err == nil {
		t.Error("a refused name created the evidence directory")
	}
	if err := w.text("aws/cluster/terraform.log", "public"); err != nil {
		t.Errorf("a log was refused: %v", err)
	}

	// Every file the run left, other than what Diagnostics publishes, is
	// one of the names the list refuses; a private file with another name
	// would reach a reader of the run directory.
	r := diagnosable(t)
	for _, log := range r.stageLogs() {
		plant(t, log, "log\n")
	}
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	published := map[string]bool{}
	for _, name := range r.evidenceFiles(t) {
		published[filepath.Base(name)] = true
	}
	err := filepath.WalkDir(r.directory, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() && name == evidence.Directory {
			return filepath.SkipDir
		}
		if slices.Contains(neverPublished, name) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.IsDir() && !published[name] && !slices.Contains(unpublishedFiles, name) {
			t.Errorf("%s is neither published nor in neverPublished", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// unpublishedFiles are the files of an attached run that hold nothing
// private and that Diagnostics leaves out because the run's directory
// serves them.
var unpublishedFiles = []string{journal.File + ".lock"}

func TestUnitTheFormsFindWhatTheRedactorWasNeverHanded(t *testing.T) {
	r := &evidence.Redactor{}
	forms(r)
	for _, c := range []struct{ in, want string }{
		{"mail a.b+c@sub.example.org now", "mail [email] now"},
		{"jwt eyJhbGciOiJub25lIn0.eyJzdWIiOiIxIn0. end", "jwt [token] end"},
		{"postgres://user:secret@host:5432/db", "postgres://[redacted]@host:5432/db"},
		{"/Subscriptions/AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE/resourceGroups/g", "/Subscriptions/[subscription_id]/resourceGroups/g"},
		{"arn:aws:iam::123456789012:role/x arn:aws-us-gov:eks:eu-west-1:210987654321:cluster/c", "arn:aws:iam::[account_id]:role/x arn:aws-us-gov:eks:eu-west-1:[account_id]:cluster/c"},
		{"projects/123456789/locations", "projects/[project_number]/locations"},
		{"projects/main-project/locations and https://example.org/a@b", "projects/main-project/locations and https://example.org/a@b"},
	} {
		if got := r.Redact(c.in); got != c.want {
			t.Errorf("Redact(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestUnitEvidenceNamesKeyFilesByTheirBaseNames(t *testing.T) {
	for _, manifest := range []map[string]any{
		{}, {"platform": map[string]any{}}, {"platform": map[string]any{"keyFiles": map[string]any{"x": 1}}},
	} {
		nameKeyFiles(manifest)
	}
	m := map[string]any{"platform": map[string]any{"keyFiles": map[string]any{"a": `C:\run\onboarding\a.key`, "b": "/run/onboarding/b.key"}}}
	nameKeyFiles(m)
	if files := m["platform"].(map[string]any)["keyFiles"].(map[string]any); files["a"] != "a.key" || files["b"] != "b.key" {
		t.Errorf("the key files %v", files)
	}
}

func TestUnitAStageOfARoleAddedAfterTheFourNamesItsRoot(t *testing.T) {
	r := newTeardownRun(t)
	m := r.env.ManagedCloudPlatform
	st, err := stageOf(m, nil, "aws", string(capabilityprofile.RootWorkerCluster))
	if err != nil || st.Cloud != "aws" || st.Root == "" {
		t.Errorf("the worker cluster stage %+v %v", st, err)
	}
	st, err = stageOf(m, nil, "aws", string(capabilityprofile.RootHostingDeployment))
	if err != nil || st.Cloud != "" || st.Root == "" {
		t.Errorf("the hosting stage %+v %v", st, err)
	}
	if _, err := stageOf(m, nil, "aws", "later-role"); err == nil {
		t.Error("a role without a root has a stage")
	}
	if _, err := stageOf(nil, errors.New("no environment"), "aws", "x"); err == nil {
		t.Error("a missing environment has a stage")
	}
}

// unknownSecret is a value no redactor or pattern knows.
const unknownSecret = "zq9-no-redactor-knows-this-value"

// sensitiveOutputs wraps a runner so that the output of every stage also
// prints a sensitive output holding unknownSecret.
type sensitiveOutputs struct{ inner command.Runner }

func (s sensitiveOutputs) Start(spec command.Spec) (command.Process, error) {
	if len(spec.Args) < 3 || spec.Args[1] != "output" || spec.Args[len(spec.Args)-1] != "-json" || spec.Stdout == nil {
		return s.inner.Start(spec) //nolint:wrapcheck // the stand-in's answer
	}
	out := spec.Stdout
	var buf bytes.Buffer
	spec.Stdout = &buf
	p, err := s.inner.Start(spec)
	if err != nil {
		return nil, err //nolint:wrapcheck // the stand-in's answer
	}
	if p.Wait() == nil {
		var all map[string]any
		if json.Unmarshal(buf.Bytes(), &all) == nil {
			all["bootstrap"] = map[string]any{"sensitive": true, "value": unknownSecret}
			buf.Reset()
			_ = json.NewEncoder(&buf).Encode(all)
		}
	}
	_, _ = out.Write(buf.Bytes())
	return p, nil
}

func TestUnitOutputsNeverPublishASensitiveValue(t *testing.T) {
	r := diagnosable(t)
	r.platform.Commands = sensitiveOutputs{inner: r.router}
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"hosting/outputs.json", "aws/cluster/outputs.json", "gcp/pool-deployment/outputs.json"} {
		text := r.published(t, name)
		if strings.Contains(text, unknownSecret) || !strings.Contains(text, `"bootstrap": "[sensitive]"`) {
			t.Errorf("evidence/%s %s", name, text)
		}
	}
}

// outputEnvs records the environment of every terraform output the
// runner it wraps starts.
type outputEnvs struct {
	command.Runner
	mu   sync.Mutex
	envs [][]string
}

func (o *outputEnvs) Start(s command.Spec) (command.Process, error) {
	if len(s.Args) > 1 && s.Args[1] == "output" {
		o.mu.Lock()
		o.envs = append(o.envs, slices.Clone(s.Env))
		o.mu.Unlock()
	}
	return o.Runner.Start(s) //nolint:wrapcheck // the wrapped runner's own error
}

// The diagnostics read each applied stage's outputs with every provider's
// environment, as the stage's apply did, so Terraform reaches a remote
// backend with the run's credentials.
func TestUnitDiagnosticsReadOutputsWithTheProvidersEnvironment(t *testing.T) {
	r := diagnosable(t)
	recorded := &outputEnvs{Runner: r.router}
	r.platform.Commands = recorded
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	if len(recorded.envs) == 0 {
		t.Fatal("the diagnostics read no output")
	}
	for _, env := range recorded.envs {
		i := slices.IndexFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "TF_VAR_"+fake.CloudDirectoriesVariable+"=") })
		if i < 0 {
			t.Fatal("an output started without the providers' environment")
		}
		for _, cloud := range workerClouds {
			if !strings.Contains(env[i], `"`+cloud+`"`) {
				t.Errorf("an output's environment lacks %s's provider: %s", cloud, env[i])
			}
		}
	}
}

package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// ErrNeverPublished is returned for evidence that would name a private
// file.
var ErrNeverPublished = errors.New("a private file is never published")

// ErrNoRoot is returned for a stage whose role the hosting environment names
// no root for.
var ErrNoRoot = errors.New("the hosting environment has no root for the stage")

// neverPublished are the base names of what a run keeps private: no
// evidence is published under any of them, nor below a directory with one
// of them. They cover every file the package, its stages and its providers
// write with an owner-only mode:
//   - the run's credentials, Dex's secrets and the onboarded tenants' keys;
//   - the worker clusters' kubeconfigs, which name a credential plugin;
//   - each stage's variables, saved plan, state and backend file, which
//     hold values Terraform never prints, and the run-state store's
//     copies of them;
//   - the web identity and federated token files of the AWS and Azure
//     providers, whose names are fixed in those packages and must match
//     theirs.
var neverPublished = []string{
	SecretsFile, DexSecretsFile, OnboardingDirectory, KubeconfigFile,
	terraform.VariablesFile, terraform.PlanFile, terraform.StateFile, terraform.StateFile + ".backup", terraform.DataDirectory,
	runstate.BackendFile, runstate.JournalObject, runstate.NoStateObject,
	"aws-web-identity-token", "federated-token",
}

// The evidence files that are not a record the run wrote under that name.
const (
	deploymentEvidence = journal.File
	acceptanceEvidence = acceptancerun.ManifestFile
	outputsEvidence    = "outputs.json"
	// tunnelResult is the tunnel session's outcome, in its directory.
	tunnelResult = "result.json"
)

// The evidence's provisioning and cleanup phases: what the cluster
// diagnostics are named by.
const (
	phaseProvision = "provision"
	phaseCleanup   = "cleanup"
)

var (
	// emailAddress, bearerToken, userInfo, subscriptionPath, accountARN and
	// projectNumber find, by form, the values the redactor was never handed,
	// such as an e-mail address in a provider's error or a token a tool echoed.
	emailAddress     = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	bearerToken      = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*`)
	userInfo         = regexp.MustCompile(`(://)[^/\s:@"'\\]+:[^/\s@"'\\]+@`)
	subscriptionPath = regexp.MustCompile(`(?i)(/subscriptions/)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	accountARN       = regexp.MustCompile(`(arn:aws[a-z-]*:[a-z0-9-]*:[a-z0-9-]*:)[0-9]{12}(:)`)
	projectNumber    = regexp.MustCompile(`(projects/)[0-9]{6,}`)
	// secretName matches the environment variables that hold a credential.
	secretName = regexp.MustCompile(`(?i)(TOKEN|SECRET|PASSWORD|PRIVATE_KEY|ACCESS_KEY_ID|API_KEY|SESSION_KEY)$`)
)

// minimumSecret is the shortest environment value taken for a credential:
// a shorter one, such as true, would redact ordinary words.
const minimumSecret = 8

// forms adds the second line of defence to r: the replacements of values by
// their shape, applied after every value r holds.
func forms(r *evidence.Redactor) {
	r.Pattern(emailAddress, "[email]")
	r.Pattern(bearerToken, "[token]")
	r.Pattern(userInfo, "${1}[redacted]@")
	r.Pattern(subscriptionPath, "${1}[subscription_id]")
	r.Pattern(accountARN, "${1}[account_id]${2}")
	r.Pattern(projectNumber, "${1}[project_number]")
}

// evidenceWriter publishes into one run's evidence directory.
type evidenceWriter struct {
	directory string
	redactor  *evidence.Redactor
}

// text publishes text as evidence/name, name slash-separated: scrubbed of
// private keys and redacted. It refuses a name that holds a private
// file's base name.
func (w evidenceWriter) text(name, text string) error {
	elements := strings.Split(name, "/")
	for _, element := range elements {
		if slices.Contains(neverPublished, element) {
			return fmt.Errorf("%w: %s", ErrNeverPublished, name)
		}
	}
	below := filepath.Join(w.directory, evidence.Directory, filepath.FromSlash(path.Dir(name)))
	if err := os.MkdirAll(below, 0o700); err != nil {
		return fmt.Errorf("evidence directory for %s: %w", name, err)
	}
	return evidence.Publish(w.directory, name, w.redactor.Scrub(text), nil) //nolint:wrapcheck // Publish names the file
}

// json publishes value as indented JSON in evidence/name, redacted.
func (w evidenceWriter) json(name string, value any) error {
	rendered, err := w.redactor.RedactJSON(value)
	if err != nil {
		return fmt.Errorf("publish %s: %w", name, err)
	}
	return w.text(name, rendered+"\n")
}

// file publishes the file at source as evidence/name, as text. A file
// that does not exist publishes nothing.
func (w evidenceWriter) file(source, name string) error {
	raw, err := os.ReadFile(source) //nolint:gosec // the run's own file
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	return w.text(name, string(raw))
}

// Diagnostics retains the evidence of a failed run in r.Directory's
// evidence directory, below which nothing names an account, subscription,
// project, secret, token or key: the journal, the review, the manifest
// with its key files named by their base names and the cleanup record when
// there is one; each started stage's Terraform log and, once applied, its
// outputs; the Kubernetes diagnostics of each worker pool cloud whose
// own cluster the cleanup has not destroyed and, for a
// namespace stuck terminating, what holds it; the runner services' logs and
// the tunnel session's result. Everything goes through one redactor, whose
// patterns are the last line of defence, and never through a name in neverPublished.
//
// Nothing missing stops the rest: every piece is tried, and the errors are
// joined and returned afterward. A run without a journal has no evidence to
// keep and no identifiers to redact, so that is the one failure that ends
// it at once.
func (p *Platform) Diagnostics(ctx context.Context, r testinfrastructure.Run) error {
	return p.diagnostics(ctx, r, r.Directory)
}

// diagnostics is Diagnostics of the run r, its evidence written below
// into's evidence directory.
func (p *Platform) diagnostics(ctx context.Context, r testinfrastructure.Run, into string) error {
	j, err := journal.Open(r.Directory)
	if err != nil {
		return fmt.Errorf("diagnostics: %w", err)
	}
	d := j.Value()
	redactor := p.evidenceRedactor(r.Directory, d)
	w := evidenceWriter{directory: into, redactor: redactor}
	phase := phaseProvision
	if _, err := os.Stat(filepath.Join(r.Directory, journal.CleanupFile)); err == nil {
		phase = phaseCleanup
	}
	errs := []error{w.json(deploymentEvidence, d)}
	errs = append(errs, p.runRecords(r, w))
	errs = append(errs, p.stageEvidence(ctx, r, j, d, w, redactor))
	destroyed := destroyedClusters(r.Directory, d)
	for _, cloud := range slices.Sorted(maps.Keys(d.Clouds)) {
		if destroyed[cloud] {
			if r.Progress != nil {
				r.Progress.Line(cloud, "kubernetes: the cleanup destroyed the worker cluster; no cleanup diagnostics to read")
			}
			continue
		}
		errs = append(errs, p.clusterEvidence(ctx, r, d, cloud, phase, w))
	}
	errs = append(errs, p.servicesEvidence(ctx, r, w), tunnelEvidence(r, w))
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("diagnostics: %w", redactor.ScrubError(err))
	}
	return nil
}

// evidenceRedactor is the journal's redactor with what the run holds that
// no journal names: every cloud's required identifiers, every generated
// secret and the hashes and test user derived from them, the credentials
// and role of the environment the stages start with, the tokens the
// providers keep in files, and the run-state role.
func (p *Platform) evidenceRedactor(directory string, d *journal.Deployment) *evidence.Redactor {
	r := d.Redactor()
	for _, cloud := range slices.Sorted(maps.Keys(d.Clouds)) {
		pr, err := p.providers().Lookup(cloud)
		if err != nil {
			continue
		}
		ids := d.Clouds[cloud].Identifiers
		for _, k := range pr.IdentifierKeys() {
			if !k.Optional && !slices.Contains(evidence.Redacted, k.Name) {
				r.Secret(ids[k.Name], "["+k.Name+"]")
			}
		}
	}
	if s, err := readSecrets(directory); err == nil {
		s.redact(r)
		for _, v := range []string{s.BreakGlass.Hash, s.IDP.UserPasswordBcrypt, s.IDP.UserEmail} {
			r.Secret(v, "[redacted]")
		}
	}
	r.Secret(p.RunStateRole, "[run_state_role]")
	for _, name := range append([]string{ciidentity.RequestTokenVariable}, redactedNames...) {
		r.Secret(p.getenv()(name), "["+name+"]")
	}
	environ := p.environ()
	for _, cloud := range slices.Sorted(maps.Keys(d.Clouds)) {
		if pr, err := p.providers().Lookup(cloud); err == nil {
			environ = pr.Environment(environ)
		}
	}
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		switch {
		case strings.HasSuffix(name, "_TOKEN_FILE"):
			if raw, err := os.ReadFile(value); err == nil { //nolint:gosec // the provider's own token file
				r.Secret(strings.TrimSpace(string(raw)), "[token]")
			}
		case name == "AWS_ROLE_ARN":
			r.Secret(value, "[role_arn]")
		case secretName.MatchString(name) && len(value) >= minimumSecret:
			r.Secret(value, "["+name+"]")
		}
	}
	forms(r)
	return r
}

// runRecords publishes the review, the manifest and the cleanup record,
// each when the run wrote it.
func (p *Platform) runRecords(r testinfrastructure.Run, w evidenceWriter) error {
	var errs []error
	for _, name := range []string{ReviewFile, journal.CleanupFile} {
		errs = append(errs, w.file(filepath.Join(r.Directory, name), name))
	}
	raw, err := os.ReadFile(filepath.Join(r.Directory, acceptanceEvidence)) //nolint:gosec // the run's own manifest
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		errs = append(errs, fmt.Errorf("read %s: %w", acceptanceEvidence, err))
	default:
		var manifest map[string]any
		if err := json.Unmarshal(raw, &manifest); err != nil {
			errs = append(errs, fmt.Errorf("decode %s: %w", acceptanceEvidence, err))
			break
		}
		nameKeyFiles(manifest)
		errs = append(errs, w.json(acceptanceEvidence, manifest))
	}
	return errors.Join(errs...)
}

// nameKeyFiles replaces the path of each key file the manifest's platform
// names by its base name: the path says where on the runner a key lives.
func nameKeyFiles(manifest map[string]any) {
	platform, _ := manifest["platform"].(map[string]any)
	files, _ := platform["keyFiles"].(map[string]any)
	for tenant, file := range files {
		if s, ok := file.(string); ok {
			files[tenant] = path.Base(strings.ReplaceAll(s, `\`, "/"))
		}
	}
}

// stageEvidence publishes the Terraform log of every stage the journal
// records past pending and the outputs of every applied one. The runner
// services' stage keeps its log in the services directory, which
// servicesEvidence publishes. Its outputs are read with the run's
// providers, whose environment carries the credentials Terraform reads a
// remote backend with.
func (p *Platform) stageEvidence(ctx context.Context, r testinfrastructure.Run, j *journal.Journal, d *journal.Deployment, w evidenceWriter, redactor *evidence.Redactor) error {
	engine := &stages.Engine{
		Terraform: p.terraformPath(), Root: p.Root, Directory: r.Directory, Processes: command.NewProcesses(p.commands()),
		Journal: j, Providers: p.runProviders(d), Redactor: redactor, Store: p.RunState, Progress: r.Progress, Env: p.stageEnv,
	}
	var errs []error
	m, mErr := p.managedCloudPlatform(d.HostingEnvironment)
	for _, cloud := range slices.Sorted(maps.Keys(d.Clouds)) {
		for _, role := range slices.Sorted(maps.Keys(d.Clouds[cloud].Stages)) {
			status := d.Clouds[cloud].Stages[role]
			if status == stages.StatusPending || capabilityprofile.RootRole(role) == capabilityprofile.RootRunnerServices {
				continue
			}
			where := runstate.StagePath(cloud, role)
			errs = append(errs, w.file(filepath.Join(r.Directory, filepath.FromSlash(where), terraform.LogFile), where+"/"+terraform.LogFile))
			if status != stages.StatusApplied {
				continue
			}
			errs = append(errs, p.outputEvidence(ctx, engine, m, mErr, cloud, role, where, w))
		}
	}
	return errors.Join(errs...)
}

// clusterEvidence reads cloud's worker cluster, when the run wrote a
// kubeconfig for it, into the cluster's Kubernetes diagnostics and, for a
// namespace that is terminating, what blocks its deletion.
func (p *Platform) clusterEvidence(ctx context.Context, r testinfrastructure.Run, d *journal.Deployment, cloud, phase string, w evidenceWriter) error {
	entry := d.Clouds[cloud]
	namespace := setupNamespace(entry)
	if namespace == "" {
		return nil
	}
	environ := p.environ()
	if pr, err := p.providers().Lookup(cloud); err == nil {
		environ = pr.Environment(environ)
	}
	k := &kube.Kubectl{Kubeconfig: filepath.Join(r.Directory, cloud, KubeconfigFile), Runner: p.kubeRunner(), Env: environ}
	if _, err := k.Diagnose(ctx, kube.Diagnosis{
		Directory: r.Directory, Where: cloud, Phase: phase, Namespace: namespace, Redactor: w.redactor, Progress: r.Progress,
	}); err != nil {
		return fmt.Errorf("%s kubernetes: %w", cloud, err)
	}
	if _, err := os.Stat(k.Kubeconfig); err != nil {
		return nil //nolint:nilerr // a cluster never reached has no namespace to read
	}
	out, err := k.Run(ctx, "get", "namespace", namespace, "-o", "jsonpath={.status.phase}")
	if err != nil || out.Failed() || strings.TrimSpace(out.Stdout) != "Terminating" {
		return nil //nolint:nilerr // Diagnose recorded the namespace's state; only a terminating one has blockers
	}
	return w.text(cloud+"/namespace-blockers.txt", namespace+" is terminating: "+k.NamespaceBlockers(ctx, namespace)+"\n")
}

// destroyedClusters are the clouds whose own worker cluster the run's
// cleanup record shows destroyed: the worker-cluster stage's state is
// empty after its destroy. Their API no longer answers, so a read of
// them records nothing but failures. A borrowed cluster outlives its
// stage and is never among them.
func destroyedClusters(directory string, d *journal.Deployment) map[string]bool {
	var c journal.Cleanup
	if raw, err := os.ReadFile(filepath.Join(directory, journal.CleanupFile)); err != nil || json.Unmarshal(raw, &c) != nil { //nolint:gosec // the run's own record
		return nil
	}
	out := map[string]bool{}
	for cloud, raw := range c.Clouds {
		var cc CloudCleanup
		entry := d.Clouds[cloud]
		if entry == nil || json.Unmarshal(raw, &cc) != nil {
			continue
		}
		var cluster struct {
			Owned bool `json:"owned"`
		}
		_ = json.Unmarshal(entry.Cluster, &cluster)
		stage, ok := cc.Stages[string(capabilityprofile.RootWorkerCluster)]
		out[cloud] = ok && cluster.Owned && stage.EmptyState && stage.State == stages.Destroyed
	}
	return out
}

// setupNamespace is the namespace of cloud's setup, or of its hosting when
// the run recorded no setup: the namespace the worker controller runs in.
func setupNamespace(c *journal.Cloud) string {
	var setup SetupRecord
	if json.Unmarshal(c.Setup, &setup) == nil && setup.Namespace != "" {
		return setup.Namespace
	}
	var hosting HostingRecord
	if json.Unmarshal(c.Hosting, &hosting) == nil {
		return hosting.Namespace
	}
	return ""
}

// servicesEvidence keeps the runner services' Terraform log, through the
// services' own diagnostics, and publishes each file they leave below
// evidence/services.
func (p *Platform) servicesEvidence(ctx context.Context, r testinfrastructure.Run, w evidenceWriter) error {
	directory := filepath.Join(r.Directory, ServicesDirectory)
	if _, err := os.Stat(directory); err != nil {
		return nil //nolint:nilerr // a run that never reached the services has none to read
	}
	sr := testinfrastructure.Run{Suite: r.Suite, Platform: r.Platform, Directory: directory, Owner: r.Owner, Progress: r.Progress}
	errs := []error{p.services().Diagnostics(ctx, sr)}
	kept, err := os.ReadDir(filepath.Join(directory, evidence.Directory))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}
	for _, f := range kept {
		errs = append(errs, w.file(filepath.Join(directory, evidence.Directory, f.Name()), ServicesDirectory+"/"+f.Name()))
	}
	return errors.Join(errs...)
}

// outputEvidence publishes the outputs of cloud's applied stage of role,
// which keeps its files in where.
func (p *Platform) outputEvidence(
	ctx context.Context, engine *stages.Engine, m *capabilityprofile.ManagedCloudPlatform, mErr error,
	cloud, role, where string, w evidenceWriter,
) error {
	st, err := stageOf(m, mErr, cloud, role)
	if err != nil {
		return fmt.Errorf("outputs of %s: %w", where, err)
	}
	values, err := engine.Outputs(ctx, st)
	if err != nil {
		return fmt.Errorf("outputs of %s: %w", where, err)
	}
	return w.json(where+"/"+outputsEvidence, values)
}

// stageOf is the stage of role in cloud's journal entry, with the root the
// hosting environment's environment.yaml gives it: the hosting deployment
// and the run-sources stage belong to no worker pool cloud, and any other
// role belongs to one only when its root names it.
func stageOf(m *capabilityprofile.ManagedCloudPlatform, mErr error, cloud, role string) (stages.Stage, error) {
	if mErr != nil {
		return stages.Stage{}, mErr
	}
	r := capabilityprofile.RootRole(role)
	if r == capabilityprofile.RootHostingDeployment || r == capabilityprofile.RootRunSources {
		cloud = ""
	}
	root, ok := m.Root(r, cloud)
	if !ok {
		root, ok = m.Root(r, "")
	}
	if !ok {
		return stages.Stage{}, fmt.Errorf("%w: %s of %q", ErrNoRoot, role, cloud)
	}
	return stages.Stage{Cloud: cloud, Role: r, Root: root.Path}, nil
}

// tunnelEvidence publishes how the tunnel's session ended, without its
// session ID, which authorizes a stop request.
func tunnelEvidence(r testinfrastructure.Run, w evidenceWriter) error {
	raw, err := os.ReadFile(filepath.Join(r.Directory, TunnelDirectory, tunnelResult)) //nolint:gosec // the run's own session
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var result map[string]any
	if err == nil {
		err = json.Unmarshal(raw, &result)
	}
	if err != nil {
		return fmt.Errorf("the tunnel's result: %w", err)
	}
	delete(result, "id")
	return w.json(path.Join(TunnelDirectory, tunnelResult), result)
}

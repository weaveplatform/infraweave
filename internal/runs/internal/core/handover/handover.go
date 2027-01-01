package handover

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/iac/opentofu"
	"github.com/weaveplatform/infraweave/internal/iac/terragrunt"
	"github.com/weaveplatform/infraweave/internal/iac/version"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/references"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/runtimeconfig"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/surface"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vendorsapi "github.com/weaveplatform/infraweave/internal/vendors/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// WorkspaceRoot is where a run's workspace is mounted in its container.
//
// ref: decision 0008 § "The launcher and the runner"
const WorkspaceRoot = "/mnt/workspace"

// StatePath is the path of a stack's managed state backend, which the
// stack's ULID follows. It must match the state domain's routes, and a
// reslug never moves it.
//
// ref: decision 0010 § "Endpoints"
const StatePath = "/state/v1/stacks/"

// Store is what a handover needs of the runs' storage. Each method joins
// the transaction its context carries.
type Store interface {
	// Handed reads the run id of whichever account has it and locks its
	// row; lifecycle.ErrNotFound when none has it.
	Handed(ctx context.Context, id kernel.ULID) (lifecycle.Run, error)
	// ArtifactKey is run's artifact key, made and stored sealed the first
	// time it is asked for.
	ArtifactKey(ctx context.Context, run lifecycle.Run) (crypt.Value, error)
	// Overrides opens run's environment overrides, none for a run
	// without.
	Overrides(ctx context.Context, run lifecycle.Run) ([]lifecycle.Override, error)
	// SetOverrides seals file variables together with existing custom values
	// in the first handover's transaction, for replay and retry.
	SetOverrides(ctx context.Context, run lifecycle.Run, overrides []lifecycle.Override) error
	// RecordResolved writes run's first resolved configuration in its
	// successful specification transaction, while Handed's row lock is held.
	RecordResolved(ctx context.Context, run lifecycle.Run, record *runtimeconfig.Record) error
	// ConfigElements opens the environment a module's run was created
	// with, none for a run without.
	ConfigElements(ctx context.Context, run lifecycle.Run) ([]runsapi.ConfigElement, error)
}

// Tokens mints a run's in-run API token and its OIDC federation token;
// the access domain's Tokens is one.
type Tokens interface {
	InRunToken(ctx context.Context, r accessapi.InRunRequest) (accessapi.Token, error)
	FederationToken(ctx context.Context, r accessapi.FederationRequest) (accessapi.Token, error)
}

// Renderer checks and renders templates; the expression registry is one.
type Renderer interface {
	Check(req expr.Request) (expr.Check, error)
	Evaluate(ctx context.Context, req expr.Request, in expr.Input) (expr.Result, error)
}

// Inputs resolves the upstream outputs a run's stack references to the
// values its run receives; dependencies.Chain is one.
type Inputs interface {
	Inputs(ctx context.Context, run lifecycle.Run) ([]references.Value, error)
}

// Objects signs the GET of a live object; blobs.Objects is one.
type Objects interface {
	SignGet(ctx context.Context, store objectstore.Name, key string) (objectstore.Signed, error)
}

// Deps are what a handover reads: the runs' storage, the run's stack, the
// slugs of its account and the account's spaces, the stack's resolved
// environment, the tokens it mints, the features domain's options and the
// account's organization, which decide whether its run receives an OIDC
// federation token, the version catalogue its tool's release resolves
// in, the objects a local preview's workspace is signed from, and the
// upstream outputs its stack references. A nil Features or Organization
// mints no federation token, and a nil Inputs hands over no reference.
type Deps struct {
	Store       Store
	Stacks      stacksapi.Stacks
	Spaces      accessapi.Spaces
	Accounts    accessapi.Accounts
	Environment configapi.Environment
	Tokens      Tokens
	Catalog     vendorsapi.Catalog
	Objects     Objects
	UnknownKeys string
	// MaxSourceArchive is runs.source.max_archive_size: the most bytes a
	// run's source archive holds before compression.
	MaxSourceArchive int64
	// RegistryHost is the module registry's host, server.public_url's.
	RegistryHost string

	Features     featuresapi.Options
	Organization func(context.Context, kernel.AccountID) (kernel.OrganizationID, error)
	Inputs       Inputs
}

// Service builds the specifications of claimed runs.
type Service struct {
	store       Store
	stacks      stacksapi.Stacks
	spaces      accessapi.Spaces
	accounts    accessapi.Accounts
	env         configapi.Environment
	tokens      Tokens
	features    featuresapi.Options
	org         func(context.Context, kernel.AccountID) (kernel.OrganizationID, error)
	catalog     vendorsapi.Catalog
	objects     Objects
	exprs       Renderer
	sources     runsapi.RunSources
	modules     runsapi.ModuleRunSources
	credentials cloudapi.Credentials
	inputs      Inputs
	unknownKeys string
	// maxSourceArchive bounds a run's source archive.
	maxSourceArchive int64
	registryHost     string
}

// New returns the service over d.
func New(d Deps) *Service {
	return &Service{
		store: d.Store, stacks: d.Stacks, spaces: d.Spaces, accounts: d.Accounts,
		env: d.Environment, tokens: d.Tokens, catalog: d.Catalog, objects: d.Objects,
		unknownKeys: d.UnknownKeys, features: d.Features, org: d.Organization, inputs: d.Inputs,
		maxSourceArchive: d.MaxSourceArchive, registryHost: d.RegistryHost,
	}
}

// BindExpressions binds the expression registry, which internal/app
// builds after it constructs the domains that declare surfaces. Until it
// is bound, a value with a template fails its handover.
func (s *Service) BindExpressions(r Renderer) { s.exprs = r }

// BindSources binds the vcs domain's run sources, which internal/app
// constructs after the runs domain. Until they are bound, every handover
// fails, since no run's worker could fetch its source.
func (s *Service) BindSources(r runsapi.RunSources) { s.sources = r }

// BindModuleSources binds the vcs domain's module run sources, which
// internal/app constructs after the runs domain. Until they are bound, a
// module's run's handover is unavailable.
func (s *Service) BindModuleSources(r runsapi.ModuleRunSources) { s.modules = r }

// errNoRenderer is a template to render before BindExpressions.
var errNoRenderer = errors.New("runs: no expression registry is bound")

// errNoSources is a handover before BindSources.
var errNoSources = errors.New("runs: no run sources are bound")

// secrets is the document a Handover's Secrets holds, the worker API's
// RunSpecSecrets.
type secrets struct {
	Environment       map[string]string `json:"environment"`
	Files             map[string][]byte `json:"files"`
	APIToken          string            `json:"apiToken"`
	APITokenExpiresAt int64             `json:"apiTokenExpiresAt"`
	ArtifactKey       []byte            `json:"artifactKey"`

	// OIDCToken and OIDCTokenExpiresAt are absent for a run that receives
	// no federation token.
	OIDCToken          string `json:"oidcToken,omitempty"`
	OIDCTokenExpiresAt int64  `json:"oidcTokenExpiresAt,omitempty"`
}

// handed reads run id in the context's transaction, locked, while a
// worker holds it; workersapi.ErrNotOnWorker otherwise.
func (s *Service) handed(ctx context.Context, id kernel.ULID) (lifecycle.Run, error) {
	if !tx.In(ctx) {
		return lifecycle.Run{}, lifecycle.ErrNoTransaction
	}
	r, err := s.store.Handed(ctx, id)
	switch {
	case errors.Is(err, lifecycle.ErrNotFound):
		return r, fmt.Errorf("%w: %s", workersapi.ErrNotOnWorker, id)
	case err != nil:
		return r, err //nolint:wrapcheck // the store names the read
	case r.ExecutionPool() == nil || !r.State.OnWorker():
		return r, fmt.Errorf("%w: run %s is %s", workersapi.ErrNotOnWorker, id, r.State)
	}
	return r, nil
}

// Handover builds run's specification, as workersapi.Scheduler's Handover
// says, in the transaction ctx carries. It opens the stack's environment,
// renders each variable's ${{ … }} templates against the environment
// surface, and puts each write-only value, and each value whose template
// reads one, in the secrets with the in-run API token it mints and the
// run's artifact key. A template renders against the variables as saved,
// at the time the run entered its state and with draws seeded by the
// run's ID, so every handover of the run in one state renders alike.
// Its first successful specification fixes and records hooks, project
// root, a named runtime/stack image, vendor settings and tool versions.
// Later handovers reuse those settings and reread variables and files,
// including rotated secrets. The record commits with the worker's sealed
// answer, token and artifact key; a failed answer rolls the transaction back.
//
// ref: decision 0008 § "The run specification and its secrets"; decision
// 0024 "Environment interpolation"
func (s *Service) Handover(ctx context.Context, id kernel.ULID) (workersapi.Handover, error) {
	r, err := s.handed(ctx, id)
	if err != nil {
		return workersapi.Handover{}, err
	}
	if r.Module != nil {
		return s.moduleHandover(ctx, r)
	}
	st, err := s.stacks.Settings(ctx, r.Account, r.Stack)
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the stacks domain names the read
	}
	labels, err := s.stacks.Labels(ctx, r.Account, []kernel.ULID{r.Stack})
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the stacks domain names the read
	}
	slugs, err := s.spaces.Slugs(ctx, r.Account)
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the access domain names the read
	}
	account, err := s.accounts.Slug(ctx, r.Account)
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the access domain names the read
	}
	runtime, err := s.resolveRuntime(ctx, r, &st, labels[r.Stack])
	if err != nil {
		return workersapi.Handover{}, err
	}
	rc, custom, repository, hasFile := runtime.Effective, runtime.Custom, runtime.Repository, runtime.HasFile
	resolved, ovs, fileVariables := runtime.Environment, runtime.Overrides, runtime.Variables
	stack := workersapi.SpecStack{
		ID:                           r.Stack,
		Slug:                         st.Slug,
		Name:                         st.Name,
		Space:                        slugs[st.Space],
		Labels:                       nonNil(labels[r.Stack]),
		Repository:                   st.Repository,
		Branch:                       st.Branch,
		ProjectRoot:                  st.ProjectRoot,
		Vendor:                       st.Vendor,
		VendorConfig:                 st.VendorConfig,
		EnableWellKnownSecretMasking: st.EnableWellKnownSecretMasking,
		EnableSensitiveOutputUpload:  st.EnableSensitiveOutputUpload,
	}
	var tool *workersapi.SpecTool
	var tg *workersapi.SpecTerragrunt
	if r.ResolvedConfig == nil {
		if tool, tg, err = s.runtimeTools(ctx, st, rc); err != nil {
			return workersapi.Handover{}, err
		}
	}
	spec := workersapi.Spec{
		Run: workersapi.SpecRun{
			Account: r.Account, ID: r.ID, Type: r.Type, State: r.State, StateVersion: r.Version,
			TriggeredBy: r.TriggeredBy, Priority: r.Priority, DriftDetection: r.DriftDetection,
			CreatedAt: r.CreatedAt,
		},
		Stack: stack,
		Commit: workersapi.SpecCommit{
			Branch: r.Commit.Branch,
			Hash:   r.Commit.Hash, Tag: r.Commit.Tag, URL: r.Commit.URL, Message: r.Commit.Message,
			AuthorName: r.Commit.AuthorName, AuthorLogin: r.Commit.AuthorLogin,
			Timestamp: r.Commit.Timestamp,
		},
		RunnerImage:      st.RunnerImage,
		RegistryHost:     s.registryHost,
		Source:           workersapi.SpecSource{SparsePaths: slices.Clone(st.GitSparseCheckoutPaths)},
		Tool:             tool,
		PlanSanitization: planSanitization(stack),
		Terragrunt:       tg,
		Task:             r.Task,
		Hooks:            resolved.Hooks,
	}
	if len(r.RuntimeConfig) > 0 {
		spec.RuntimeConfig, _ = json.Marshal(custom.Public())
	}
	spec.Notices = slices.Clone(repository.Notices)
	if repository.Refusal != nil {
		note := repository.Refusal.Error()
		spec.Refusal = &note
	}
	if r.State == kernel.RunStatePreparingReplan {
		spec.Targets = r.ReplanTargets
	}
	record := r.ResolvedConfig
	if record == nil {
		if record, err = runtimeconfig.New(spec, st.ManagesState); err != nil {
			return workersapi.Handover{}, err //nolint:wrapcheck // the record names the invalid vendor settings
		}
		if hasFile {
			record.Configuration.Environment = runtimeKeys(fileVariables, custom.Environment)
			if repository.Refusal != nil {
				record.Configuration.Environment = []runtimeconfig.Variable{}
			}
			record.Configuration.YAML = repository.YAML
		}
	}
	record.Apply(&spec)
	if spec.PlanSanitization == "" {
		// Records written before sanitization have no frozen choice. Match the
		// artifact receipt's safe compatibility default rather than new labels.
		spec.PlanSanitization = workersapi.SanitizationDefault
	}
	stack = spec.Stack
	if record.Execution.ManagesState {
		spec.StateBackend = &workersapi.StateBackend{Path: StatePath + r.Stack.String()}
	}
	spec.TraceParent, spec.TraceState = trace(r)
	sec := secrets{Environment: map[string]string{}, Files: map[string][]byte{}}
	err = s.environment(ctx, r, stack, account, resolved.Elements, ovs, &spec, &sec)
	if err != nil {
		return workersapi.Handover{}, err
	}
	if err := s.cloud(ctx, r, st.Autodeploy, &spec, &sec); err != nil {
		return workersapi.Handover{}, err
	}
	// The source's token is minted after every check that can refuse the
	// handover, so one refused for its tool, its environment or its cloud
	// credentials mints none.
	if err := s.source(ctx, r, &spec); err != nil {
		return workersapi.Handover{}, err
	}
	tok, err := s.tokens.InRunToken(ctx, accessapi.InRunRequest{
		Account: r.Account, Run: r.ID, Slug: st.Slug,
	})
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the access domain names the mint
	}
	if err := s.federation(ctx, r, st, &sec); err != nil {
		return workersapi.Handover{}, err
	}
	key, err := s.store.ArtifactKey(ctx, r)
	if err != nil {
		return workersapi.Handover{}, err //nolint:wrapcheck // the store names the key
	}
	sec.APIToken, sec.APITokenExpiresAt = tok.Raw, tok.Expires.Unix()
	sec.ArtifactKey = key.Reveal()
	if r.ResolvedConfig == nil {
		if err := s.store.RecordResolved(ctx, r, record); err != nil {
			return workersapi.Handover{}, err //nolint:wrapcheck // the store names the record's write
		}
	}
	// A document of strings, byte slices, an integer and a struct of
	// strings always encodes.
	doc, _ := json.Marshal(sec) //nolint:gosec // the secrets, held only sealed to the pool
	return workersapi.Handover{
		Account: r.Account, Pool: *r.ExecutionPool(), Public: r.WorkerPool == nil, Spec: spec, Secrets: crypt.NewValue(doc),
	}, nil
}

// runtimeTools resolves first-handover tools and names custom constraints in
// both field errors and Detail, which the launcher reports in its failure note.
func (s *Service) runtimeTools(ctx context.Context, st stacksapi.Settings, in runtimeconfig.Input) (*workersapi.SpecTool, *workersapi.SpecTerragrunt, error) {
	tool, err := s.tool(ctx, st)
	if err != nil {
		return nil, nil, runtimeToolError(err, in.OwnsToolVersion())
	}
	tg, err := s.terragrunt(ctx, st)
	if err != nil {
		return nil, nil, runtimeToolError(err, in.Terragrunt != nil)
	}
	return tool, tg, nil
}

func runtimeToolError(err error, owned bool) error {
	if inv, ok := errors.AsType[*kernel.Invalid](err); ok && owned {
		out := at(inv, "/runtimeConfig/yaml")
		out.Detail = "/runtimeConfig/yaml: " + out.Detail
		return out
	}
	return err
}

// source names r's source in spec: a signed GET, which needs no
// credential, of a local preview's uploaded archive, or of the archive
// of the stack's commit the vcs domain builds on the run's first
// handover and every later handover finds again.
//
// ref: decision 0008 § "The run specification and its secrets"
func (s *Service) source(ctx context.Context, r lifecycle.Run, spec *workersapi.Spec) error {
	if r.LocalPreview() {
		signed, err := s.objects.SignGet(ctx, objectstore.Uploads, r.LocalWorkspace)
		if errors.Is(err, objectstore.ErrNotFound) {
			return &kernel.Invalid{Detail: "The run's local workspace has expired."}
		}
		if err != nil {
			return err //nolint:wrapcheck // blobs names the object
		}
		spec.Source.Kind, spec.Source.URL = workersapi.SourceArchive, signed.URL
		return nil
	}
	if s.sources == nil {
		return errNoSources
	}
	src, err := s.sources.Source(ctx, r.Account, r.Stack, r.ID, s.sourceRequest(r, spec))
	if err != nil {
		return sourceError(err)
	}
	return s.signSource(ctx, src, spec)
}

// sourceRequest is the archive r's commit is packed into, narrowed by
// spec's sparse paths and bounded by runs.source.max_archive_size.
func (s *Service) sourceRequest(r lifecycle.Run, spec *workersapi.Spec) runsapi.SourceRequest {
	return runsapi.SourceRequest{
		Commit: r.Commit.Hash, SparsePaths: slices.Clone(spec.Source.SparsePaths), MaxSize: s.maxSourceArchive,
	}
}

// signSource names src's archive in spec through a signed GET.
func (s *Service) signSource(ctx context.Context, src runsapi.Source, spec *workersapi.Spec) error {
	signed, err := s.objects.SignGet(ctx, objectstore.Sources, src.Archive)
	if err != nil {
		return err //nolint:wrapcheck // blobs names the object
	}
	spec.Source.Kind, spec.Source.URL = workersapi.SourceArchive, signed.URL
	return nil
}

// sourceError is a failure to build a run's source archive, a source
// over runs.source.max_archive_size as a refusal whose note names it.
func sourceError(err error) error {
	if errors.Is(err, runsapi.ErrSourceTooLarge) {
		return &kernel.Invalid{Detail: "The run's source is over runs.source.max_archive_size."}
	}
	return err //nolint:wrapcheck // the vcs domain names the source
}

// tools are the infrastructure tool each stack vendor's runs mount: the
// vendor the catalogue lists its releases under, and the binary the
// runner calls. A vendor absent here mounts none; a Terragrunt stack's
// runs mount the one its tool setting drives.
var tools = map[string]struct {
	vendor vendorsapi.Vendor
	binary string
}{
	string(vendorsapi.Terraform): {vendorsapi.Terraform, "terraform"},
	string(vendorsapi.OpenTofu):  {vendorsapi.OpenTofu, "tofu"},
}

// versionPointer is the stack's top-level version constraint, for every
// vendor.
const versionPointer = "/terraformVersion"

// terragruntPointer is a Terragrunt stack's constraint of its Terragrunt
// release.
const terragruntPointer = "/vendorConfig/terragrunt/terragruntVersion"

// tool is the infrastructure tool st's runs mount, nil for a vendor with
// none: the catalogue's newest release that st's constraint allows, or
// its newest when st sets none. A release that does not resolve is a
// *kernel.Invalid naming the setting the constraint comes from, which
// the launcher fails the run in preparation with.
//
// ref: decision 0008 § "The run specification and its secrets"
func (s *Service) tool(ctx context.Context, st stacksapi.Settings) (*workersapi.SpecTool, error) {
	vendor := runtimeconfig.DrivenVendor(st)
	t, ok := tools[vendor]
	if !ok {
		return nil, nil //nolint:nilnil // a vendor that mounts no tool
	}
	constraints, pointer := constraint(st)
	version, err := s.version(ctx, t.vendor, constraints)
	if inv, ok := errors.AsType[*kernel.Invalid](err); ok {
		return nil, at(inv, pointer)
	}
	if err != nil {
		return nil, err
	}
	concisePlan, conciseApply := concise(st, t.vendor, version)
	return &workersapi.SpecTool{
		Name: t.binary, Version: version, Download: !st.SkipVendorBinaryDownload,
		CPUProfiling: profiles(st, t.vendor, version),
		ConcisePlan:  concisePlan, ConciseApply: conciseApply,
		LockfileReadonly: lockfileReadonly(st, t.vendor),
	}, nil
}

// terragrunt is the Terragrunt a Terragrunt stack's runs mount beside
// their tool, nil for a stack of another vendor: the catalogue's newest
// Terragrunt release that st's terragruntVersion allows, or its newest
// when st sets none, which the catalogue lists without alpha, beta or
// release-candidate builds. A release that does not resolve is a
// *kernel.Invalid naming terragruntVersion, as tool's names its setting.
// The first handover has already applied the trigger's typed vendor block.
//
// ref: decision 0008 § "The run specification and its secrets"
func (s *Service) terragrunt(ctx context.Context, st stacksapi.Settings) (*workersapi.SpecTerragrunt, error) {
	if st.Vendor != string(vendorsapi.Terragrunt) {
		return nil, nil //nolint:nilnil // a vendor that mounts no Terragrunt
	}
	settings := terragrunt.Read(st.VendorConfig)
	mode := settings.UseRunAll
	constraints := settings.TerragruntVersion
	if constraints != nil && strings.TrimSpace(*constraints) == "" {
		constraints = nil
	}
	version, err := s.version(ctx, vendorsapi.Terragrunt, constraints)
	if inv, ok := errors.AsType[*kernel.Invalid](err); ok {
		return nil, at(inv, terragruntPointer)
	}
	if err != nil {
		return nil, err
	}
	return &workersapi.SpecTerragrunt{
		Version: version, Download: !st.SkipVendorBinaryDownload, RunAll: mode,
	}, nil
}

// profiles reports whether st's runs profile their tool commands' CPU at
// release: an OpenTofu stack whose settings enable it, on a release that
// writes a profile.
//
// ref: decision 0008 § "Logs and artifacts"
func profiles(st stacksapi.Settings, vendor vendorsapi.Vendor, release string) bool {
	if vendor != vendorsapi.OpenTofu {
		return false
	}
	var c struct {
		EnableCPUProfiling bool `json:"enableCPUProfiling"` //nolint:tagliatelle // the settings name it so
	}
	// The stack's write checked its settings, so a document that does not
	// decode enables nothing.
	if json.Unmarshal(st.VendorConfig, &c) != nil || !c.EnableCPUProfiling {
		return false
	}
	v, err := version.Parse(release)
	return err == nil && v.Compare(opentofu.CPUProfilingRelease) >= 0
}

// concise reports whether st's runs pass -concise to plan, and to apply
// and destroy, at release: an OpenTofu stack whose settings enable it, on
// a release whose command takes the flag. The stack's write refused
// concise on a constraint admitting a release whose plan does not take it.
//
// ref: report 20 section 4.3
func concise(st stacksapi.Settings, vendor vendorsapi.Vendor, release string) (plan, apply bool) {
	if vendor != vendorsapi.OpenTofu {
		return false, false
	}
	var c struct {
		Concise bool `json:"concise"`
	}
	if json.Unmarshal(st.VendorConfig, &c) != nil || !c.Concise {
		return false, false
	}
	v, err := version.Parse(release)
	if err != nil {
		return false, false
	}
	return v.Compare(opentofu.ConciseRelease) >= 0, v.Compare(opentofu.ConciseApplyRelease) >= 0
}

// lockfileReadonly reports whether st's runs pass -lockfile=readonly to
// init: an OpenTofu stack whose settings enable it. The flag is older than
// the first OpenTofu release, so no release lacks it.
//
// ref: https://github.com/opentofu/opentofu/blob/v1.6.0/internal/command/init.go
func lockfileReadonly(st stacksapi.Settings, vendor vendorsapi.Vendor) bool {
	var c struct {
		LockfileReadonly bool `json:"lockfileReadonly"`
	}
	// The stack's write checked its settings, so a document that does not
	// decode enables nothing.
	return vendor == vendorsapi.OpenTofu && json.Unmarshal(st.VendorConfig, &c) == nil && c.LockfileReadonly
}

// constraint is st's version constraint and the pointer of the setting
// it comes from: terraformVersion, which takes precedence as the stack
// input has it, else the vendor settings' version, which Terragrunt's
// settings name terraformVersion; nil, at versionPointer, when neither
// sets one.
func constraint(st stacksapi.Settings) (*string, string) {
	if st.TerraformVersion != nil && strings.TrimSpace(*st.TerraformVersion) != "" {
		return st.TerraformVersion, versionPointer
	}
	var c struct {
		Version          *string `json:"version"`
		TerraformVersion *string `json:"terraformVersion"`
	}
	// The stack's write checked its settings, so a document that does not
	// decode sets no version.
	_ = json.Unmarshal(st.VendorConfig, &c)
	field, v := "version", c.Version
	if st.Vendor == string(vendorsapi.Terragrunt) {
		field, v = "terraformVersion", c.TerraformVersion
	}
	if v == nil || strings.TrimSpace(*v) == "" {
		return nil, versionPointer
	}
	return v, "/vendorConfig/" + st.Vendor + "/" + field
}

// version is the catalogue's newest release of vendor that constraints
// allow, or its newest when constraints are nil; a *kernel.Invalid when
// none is listed.
func (s *Service) version(ctx context.Context, vendor vendorsapi.Vendor, constraints *string) (string, error) {
	if constraints != nil {
		//nolint:wrapcheck // the vendors domain names the read
		return s.catalog.Effective(ctx, vendor, *constraints)
	}
	listed, err := s.catalog.Versions(ctx, vendor)
	if err != nil {
		return "", err //nolint:wrapcheck // as above
	}
	if len(listed) == 0 {
		return "", &kernel.Invalid{
			Detail: fmt.Sprintf("The catalogue lists no %s version.", vendor),
			Errors: []kernel.FieldError{{
				Reason:  kernel.ReasonRule,
				Message: fmt.Sprintf("No %s version is listed to run.", vendor),
			}},
		}
	}
	return listed[0], nil
}

// at is inv with each of its errors pointing at pointer.
func at(inv *kernel.Invalid, pointer string) *kernel.Invalid {
	out := &kernel.Invalid{Detail: inv.Detail, Errors: slices.Clone(inv.Errors)}
	for i := range out.Errors {
		out.Errors[i].Pointer = pointer
	}
	return out
}

// environment fills spec's variables and files from elements, the run's
// overrides ovs and infraweave's own variables of r on stack in account,
// by name and by path, and sec with the write-only values. An override
// replaces the element of its name, unrendered, and stays write-only
// when the element is; one no element names is set in the clear. A
// template reads the overridden value. The upstream outputs r's stack
// references follow, beneath all of them.
//
// ref: decision 0008 § "The run specification and its secrets"
func (s *Service) environment(
	ctx context.Context,
	r lifecycle.Run,
	stack workersapi.SpecStack,
	account string,
	elements []configapi.Element,
	ovs []lifecycle.Override,
	spec *workersapi.Spec,
	sec *secrets,
) error {
	env, writeOnly := map[string]any{}, map[string]bool{}
	for _, e := range elements {
		if !e.FileMount {
			env[e.Name], writeOnly[e.Name] = string(reveal(e.Value)), e.WriteOnly
		}
	}
	overridden := make(map[string]string, len(ovs))
	for _, o := range ovs {
		overridden[o.Name], env[o.Name] = o.Value, o.Value
	}
	in := expr.Input{
		Now:  r.StateChangedAt,
		Seed: binary.BigEndian.Uint64(r.ID[len(r.ID)-8:]),
		Values: map[string]any{
			configapi.EnvVariable: env, configapi.StackVariable: stackValue(stack),
			surface.Name: surface.Value(r),
		},
	}
	for _, e := range elements {
		if e.FileMount {
			// Configuration saves the API's Base64 value. The specification
			// carries raw bytes, whose JSON encoding supplies the wire layer.
			content, err := base64.StdEncoding.DecodeString(string(reveal(e.Value)))
			if err != nil {
				return fmt.Errorf("runs: decode mounted file %s: %w", e.Name, err)
			}
			f := workersapi.File{
				Path: e.Name, Mode: e.FileMode, Checksum: e.Checksum, WriteOnly: e.WriteOnly,
			}
			if e.WriteOnly {
				sec.Files[e.Name] = content
			} else {
				f.Content = content
			}
			spec.Files = append(spec.Files, f)
			continue
		}
		v, over := overridden[e.Name]
		secret := false
		if over {
			delete(overridden, e.Name)
		} else {
			var err error
			if v, secret, err = s.render(
				ctx,
				e.Name,
				string(reveal(e.Value)),
				in,
				writeOnly,
			); err != nil {
				return err
			}
		}
		if e.WriteOnly || secret {
			sec.Environment[e.Name] = v
			spec.Environment = append(spec.Environment,
				workersapi.Variable{Name: e.Name, WriteOnly: true})
			continue
		}
		spec.Environment = append(spec.Environment, workersapi.Variable{Name: e.Name, Value: &v})
	}
	for name, v := range overridden {
		spec.Environment = append(spec.Environment, workersapi.Variable{Name: name, Value: &v})
	}
	for _, v := range own(r, stack, account) {
		if _, ok := writeOnly[v.Name]; !ok {
			spec.Environment = append(spec.Environment, v)
		}
	}
	slices.SortFunc(spec.Environment, func(a, b workersapi.Variable) int {
		return strings.Compare(a.Name, b.Name)
	})
	slices.SortFunc(spec.Files, func(a, b workersapi.File) int {
		return strings.Compare(a.Path, b.Path)
	})
	return s.references(ctx, r, spec, sec)
}

// references adds to spec the upstream outputs r's stack references, each
// under its input name, whether its type is ENVIRONMENT_VARIABLE or
// FILE_MOUNT, which reaches the run as an environment variable too, and a
// sensitive one by name in spec and by value in sec. A stack, context or
// run variable of the same name, or one of infraweave's own, replaces a
// reference, as it does the other computed variables. The values stay
// out of the run's recorded configuration, so plan policies' input does
// not hold them.
//
// ref: report 18 § "4.5 Output references"
// ref: decision 0013 § "Delivery to runs"
func (s *Service) references(ctx context.Context, r lifecycle.Run, spec *workersapi.Spec, sec *secrets) error {
	if s.inputs == nil {
		return nil
	}
	values, err := s.inputs.Inputs(ctx, r)
	if err != nil {
		return err //nolint:wrapcheck // the chain names the reference
	}
	set := map[string]bool{}
	for _, v := range spec.Environment {
		set[v.Name] = true
	}
	for _, v := range values {
		name := v.Reference.InputName
		switch {
		case set[name]:
			continue
		case v.Sensitive:
			sec.Environment[name] = v.Text
			spec.Environment = append(spec.Environment, workersapi.Variable{Name: name, WriteOnly: true})
		default:
			spec.Environment = append(spec.Environment, workersapi.Variable{Name: name, Value: &v.Text})
		}
		set[name] = true
	}
	slices.SortFunc(spec.Environment, func(a, b workersapi.Variable) int {
		return strings.Compare(a.Name, b.Name)
	})
	return nil
}

// render is source with its ${{ … }} templates rendered against in, and
// whether it reads a variable writeOnly marks, which makes it a secret.
// A template that fails to render is a *kernel.Invalid naming the
// variable, whose message is left out when the template reads a secret,
// since a failure can quote the value it read.
func (s *Service) render(ctx context.Context, name, source string, in expr.Input, writeOnly map[string]bool) (string, bool, error) {
	if !strings.Contains(source, "${{") {
		return source, false, nil
	}
	if s.exprs == nil {
		return "", false, errNoRenderer
	}
	req := expr.Request{Surface: configapi.Surface, Form: expr.FormTemplate, Source: source}
	chk, err := s.exprs.Check(req)
	if err != nil {
		return "", false, fmt.Errorf("runs: check variable %s's template: %w", name, err)
	}
	secret := slices.ContainsFunc(chk.Reads, func(rd expr.Read) bool {
		return rd.Variable == configapi.EnvVariable && writeOnly[rd.Key]
	})
	res, err := s.exprs.Evaluate(ctx, req, in)
	if err == nil {
		var out string
		if out, err = text(res.Value); err == nil {
			return out, secret, nil
		}
	}
	_, failed := errors.AsType[*expr.Failed](err)
	_, broken := errors.AsType[*expr.CheckError](err)
	if !failed && !broken && !errors.Is(err, errText) {
		return "", false, fmt.Errorf("runs: render variable %s: %w", name, err)
	}
	detail := fmt.Sprintf("The variable %s's template does not render", name)
	if secret {
		return "", false, &kernel.Invalid{Detail: detail + "."}
	}
	return "", false, &kernel.Invalid{Detail: detail + ": " + err.Error()}
}

// errText is a template's value that has no text, such as NaN.
var errText = errors.New("its value has no text")

// text is a rendered value as an environment variable holds it: a string
// as it is, and any other value, which a template that is one whole
// expression keeps, as JSON.
func text(v any) (string, error) {
	if s, ok := v.(string); ok {
		return s, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", errText
	}
	return string(b), nil
}

// own are infraweave's own variables of run r on stack in the account
// whose slug is account, which the server knows at handover.
// TF_VAR_infraweave_run_state changes with each phase, so the runner sets
// it.
//
// ref: decision 0008 § "The run specification and its secrets"
func own(r lifecycle.Run, stack workersapi.SpecStack, account string) []workersapi.Variable {
	root := ""
	if stack.ProjectRoot != nil {
		root = *stack.ProjectRoot
	}
	// A list of strings always encodes, and its JSON is an HCL list
	// literal.
	list, _ := json.Marshal(stack.Labels)
	vars := map[string]string{
		"account_name":      account,
		"commit_branch":     r.Commit.Branch,
		"commit_sha":        r.Commit.Hash,
		"local_preview":     strconv.FormatBool(r.LocalPreview()),
		"project_root":      root,
		"repository":        stack.Repository,
		"run_id":            r.ID.String(),
		"run_trigger":       r.TriggeredBy,
		"run_type":          string(r.Type),
		"space_id":          stack.Space,
		"stack_branch":      stack.Branch,
		"stack_id":          stack.Slug,
		"stack_labels":      strings.Join(stack.Labels, ","),
		"stack_labels_list": string(list),
		"workspace_root":    WorkspaceRoot,
	}
	out := make([]workersapi.Variable, 0, len(vars))
	for k, v := range vars {
		out = append(out, workersapi.Variable{Name: "TF_VAR_infraweave_" + k, Value: &v})
	}
	return out
}

// stackValue is stack as a template reads it, the environment surface's
// StackVariable.
func stackValue(stack workersapi.SpecStack) map[string]any {
	root := ""
	if stack.ProjectRoot != nil {
		root = *stack.ProjectRoot
	}
	labels := make([]any, 0, len(stack.Labels))
	for _, l := range stack.Labels {
		labels = append(labels, l)
	}
	return map[string]any{
		"id": stack.Slug, "name": stack.Name, "space": stack.Space, "labels": labels,
		"repository": stack.Repository, "branch": stack.Branch, "projectRoot": root,
	}
}

// reveal is v's bytes, none when the element has no value.
func reveal(v configapi.Secret) []byte {
	if v == nil {
		return nil
	}
	return v.Reveal()
}

// nonNil is s, empty rather than nil.
func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// planSanitization resolves the explicit label opt-out before the vendor switch.
func planSanitization(stack workersapi.SpecStack) workersapi.SanitizationMode {
	if slices.Contains(stack.Labels, "feature:disable_resource_sanitization") {
		return workersapi.SanitizationNone
	}
	var settings struct {
		Smart bool `json:"useSmartSanitization"`
	}
	// The stack and runtime configuration validate this document before handover.
	_ = json.Unmarshal(stack.VendorConfig, &settings)
	if settings.Smart {
		return workersapi.SanitizationSmart
	}
	return workersapi.SanitizationDefault
}

// trace is the trace context r's execution continues: that of the request or
// job that created r for its first, and none for a later one, which begins a
// trace of its own, as a run that waited days for its confirmation is a
// second piece of work.
func trace(r lifecycle.Run) (parent, state string) {
	if r.State != kernel.RunStatePreparing {
		return "", ""
	}
	return r.TraceParent, r.TraceState
}

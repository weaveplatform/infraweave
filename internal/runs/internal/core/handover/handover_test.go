package handover_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/handover"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/runtimeconfig"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/surface"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vendorsapi "github.com/weaveplatform/infraweave/internal/vendors/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

var errDown = errors.New("down")

// store holds one run and its artifact key; err fails Handed and keyErr
// ArtifactKey.
type store struct {
	run                      lifecycle.Run
	key                      []byte
	overrides                []lifecycle.Override
	err, keyErr, overrideErr error
	recordErr                error
}

func (s *store) RecordResolved(_ context.Context, _ lifecycle.Run, record *runtimeconfig.Record) error {
	if s.recordErr != nil {
		return s.recordErr
	}
	doc, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return json.Unmarshal(doc, &s.run.ResolvedConfig)
}

func (*store) ConfigElements(context.Context, lifecycle.Run) ([]runsapi.ConfigElement, error) {
	return nil, nil
}

func (s *store) Overrides(context.Context, lifecycle.Run) ([]lifecycle.Override, error) {
	return s.overrides, s.overrideErr
}

func (s *store) SetOverrides(_ context.Context, _ lifecycle.Run, values []lifecycle.Override) error {
	if s.overrideErr != nil {
		return s.overrideErr
	}
	s.overrides = slices.Clone(values)
	return nil
}

func (s *store) Handed(_ context.Context, id kernel.ULID) (lifecycle.Run, error) {
	if s.err != nil {
		return lifecycle.Run{}, s.err
	}
	if id != s.run.ID {
		return lifecycle.Run{}, lifecycle.ErrNotFound
	}
	return s.run, nil
}

func (s *store) ArtifactKey(context.Context, lifecycle.Run) (crypt.Value, error) {
	return crypt.NewValue(s.key), s.keyErr
}

// stacks answers one stack's settings and labels; fail names the method
// that fails.
type stacks struct {
	stacksapi.Stacks
	settings stacksapi.Settings
	labels   []string
	fail     string
}

func (s *stacks) Settings(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, error) {
	if s.fail == "Settings" {
		return stacksapi.Settings{}, errDown
	}
	return s.settings, nil
}

func (s *stacks) Labels(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID][]string, error) {
	if s.fail == "Labels" {
		return nil, errDown
	}
	return map[kernel.ULID][]string{ids[0]: s.labels}, nil
}

// spaces answers slugs, or err.
type spaces struct {
	accessapi.Spaces
	slugs map[kernel.ULID]string
	err   error
}

func (s *spaces) Slugs(context.Context, kernel.AccountID) (map[kernel.ULID]string, error) {
	return s.slugs, s.err
}

// accounts names every account slug, or fails with err.
type accounts struct {
	slug string
	err  error
}

func (a *accounts) Slug(context.Context, kernel.AccountID) (string, error) {
	return a.slug, a.err
}

// environment resolves every stack to resolved, or fails with err.
type environment struct {
	resolved configapi.Resolved
	err      error
	hooks    map[string][]string
}

func (e *environment) Resolve(context.Context, kernel.AccountID, kernel.ULID) (configapi.Resolved, error) {
	return e.resolved, e.err
}

func (e *environment) ResolveWithHooks(_ context.Context, _ kernel.AccountID, _ kernel.ULID, hooks map[string][]string) (configapi.Resolved, error) {
	e.hooks = hooks
	return e.resolved, e.err
}

// ResolveFor answers what Resolve answers: no handover resolves a
// module's environment.
func (e *environment) ResolveFor(context.Context, kernel.AccountID, configapi.ResolveRequest) (configapi.Resolved, error) {
	return e.resolved, e.err
}

// tokens mints in-run tokens, recording each request, or fails with err,
// and federation tokens, recording each request in federation, or fails
// with federationErr.
type tokens struct {
	got []accessapi.InRunRequest
	err error

	federation    []accessapi.FederationRequest
	federationErr error
}

func (t *tokens) InRunToken(_ context.Context, r accessapi.InRunRequest) (accessapi.Token, error) {
	t.got = append(t.got, r)
	return accessapi.Token{Raw: "in-run", Expires: time.Unix(2e9, 0)}, t.err
}

func (t *tokens) FederationToken(_ context.Context, r accessapi.FederationRequest) (accessapi.Token, error) {
	t.federation = append(t.federation, r)
	return accessapi.Token{Raw: "oidc-" + string(r.Phase), Expires: time.Unix(2e9+7, 0)}, t.federationErr
}

// catalog lists versions, newest first, for every vendor but refused,
// and answers Effective with the vendor's release in releases, else
// effective, recording each constraint and vendor it is asked; err fails
// both.
type catalog struct {
	versions  []string
	effective string
	// releases answers a vendor's resolution in place of effective, where
	// it names the vendor.
	releases map[vendorsapi.Vendor]string
	asked    []string
	// vendors are the vendors resolved, in order.
	vendors []vendorsapi.Vendor
	invalid bool
	// refused is a vendor that lists no release, so no constraint resolves.
	refused vendorsapi.Vendor
	err     error
}

func (c *catalog) Versions(_ context.Context, v vendorsapi.Vendor) ([]string, error) {
	c.vendors = append(c.vendors, v)
	if v == c.refused {
		return nil, c.err
	}
	return c.versions, c.err
}

func (c *catalog) Effective(_ context.Context, v vendorsapi.Vendor, constraints string) (string, error) {
	c.asked = append(c.asked, constraints)
	c.vendors = append(c.vendors, v)
	if c.invalid || v == c.refused {
		return "", &kernel.Invalid{Detail: "none", Errors: []kernel.FieldError{{
			Pointer: "#/query/constraints", Reason: kernel.ReasonRule,
		}}}
	}
	if r, ok := c.releases[v]; ok {
		return r, c.err
	}
	return c.effective, c.err
}

// sources answers every run's source with src, recording each commit it
// is asked for and the last request, or fails with err.
type sources struct {
	src       runsapi.Source
	asked     []string
	req       runsapi.SourceRequest
	err       error
	file      []byte
	fileErr   error
	fileAsked []string
}

func (s *sources) File(_ context.Context, _ kernel.AccountID, _ kernel.ULID, commit, path string) ([]byte, bool, error) {
	s.fileAsked = append(s.fileAsked, commit+" "+path)
	return s.file, s.file != nil, s.fileErr
}

func (s *sources) Source(_ context.Context, _ kernel.AccountID, _, _ kernel.ULID, req runsapi.SourceRequest) (runsapi.Source, error) {
	s.asked, s.req = append(s.asked, req.Commit), req
	return s.src, s.err
}

func (*sources) Release(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

// objects signs a GET of each live key of the uploads store and of any
// key of the sources store, answers objectstore.ErrNotFound for any
// other, or fails with err.
type objects struct {
	live map[string]bool
	err  error
}

func (o *objects) SignGet(_ context.Context, store objectstore.Name, key string) (objectstore.Signed, error) {
	switch {
	case o.err != nil:
		return objectstore.Signed{}, o.err
	case store == objectstore.Sources:
	case store != objectstore.Uploads || !o.live[key]:
		return objectstore.Signed{}, objectstore.ErrNotFound
	}
	return objectstore.Signed{URL: "https://store.test/" + string(store) + "/" + key}, nil
}

// secret is an opened value.
type secret string

func (s secret) Reveal() []byte { return []byte(s) }

type (
	db     struct{}
	fakeTx struct{ pgx.Tx }
)

func (db) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return fakeTx{}, nil }
func (fakeTx) Commit(context.Context) error                       { return nil }
func (fakeTx) Rollback(context.Context) error                     { return nil }

// registry is the environment surface as the configuration and runs
// domains declare it.
func registry(t *testing.T) *expr.Registry {
	t.Helper()
	r, err := expr.NewRegistry(expr.Defaults(),
		expr.Surface{Name: configapi.Surface, Variables: []expr.Variable{
			{
				Name: configapi.EnvVariable,
				Schema: json.RawMessage(
					`{"type": "object", "additionalProperties": {"type": "string"}}`,
				),
			},
			{
				Name: configapi.StackVariable,
				Schema: json.RawMessage(`{"type": "object", "properties": {
				"id": {"type": "string"}, "space": {"type": "string"},
				"labels": {"type": "array", "items": {"type": "string"}},
				"projectRoot": {"type": "string"}
			}, "additionalProperties": true}`),
			},
		}},
		expr.Surface{Name: configapi.Surface, Variables: []expr.Variable{surface.Variable()}},
	)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// world is a service over one run of stack infra, on a worker of a pool,
// whose environment the test sets.
type world struct {
	svc      *handover.Service
	store    *store
	stacks   *stacks
	spaces   *spaces
	accounts *accounts
	env      *environment
	tokens   *tokens
	catalog  *catalog
	sources  *sources
	objects  *objects
	run      lifecycle.Run
	space    kernel.ULID
}

func newWorld(t *testing.T) *world {
	t.Helper()
	pool, space := kernel.NewULID(), kernel.NewULID()
	stackRoot, image := "stack-root", "ghcr.io/acme/stack"
	run := lifecycle.Run{
		Account: kernel.NewAccountID(), ID: kernel.NewULID(), Stack: kernel.NewULID(),
		Type: kernel.RunTypeTracked, State: kernel.RunStatePreparing, Version: 2,
		StateChangedAt: time.Unix(1_800_000_000, 0).UTC(),
		Commit: stacksapi.Commit{
			Hash: "abc", Message: "Fix", AuthorName: "Alice", Branch: "main",
		},
		TriggeredBy: "alice", Priority: kernel.RunPriorityNormal, WorkerPool: &pool,
		CreatedAt: time.Unix(1_700_000_000, 0).UTC(),
	}
	w := &world{
		store: &store{run: run, key: []byte("0123456789abcdef0123456789abcdef")},
		stacks: &stacks{
			settings: stacksapi.Settings{
				Stack: stacksapi.Stack{
					ID:    run.Stack,
					Slug:  "infra",
					Name:  "Infra",
					Space: space,
				},
				Repository:   "infra",
				Branch:       "main",
				ProjectRoot:  &stackRoot,
				RunnerImage:  &image,
				Vendor:       "terraform",
				VendorConfig: json.RawMessage(`{"version":"1.9"}`),
			},
			labels: []string{"a", "b"},
		},
		spaces:   &spaces{slugs: map[kernel.ULID]string{space: "legacy"}},
		accounts: &accounts{slug: "acme"},
		env:      &environment{},
		tokens:   &tokens{},
		catalog:  &catalog{versions: []string{"1.14.2", "1.13.0"}, effective: "1.9.8"},
		sources:  &sources{src: runsapi.Source{Archive: "acct/run"}},
		objects:  &objects{live: map[string]bool{"acct/stack/upload": true}},
		run:      run,
		space:    space,
	}
	w.svc = handover.New(handover.Deps{
		Store: w.store, Stacks: w.stacks, Spaces: w.spaces, Accounts: w.accounts,
		Environment: w.env, Tokens: w.tokens, Catalog: w.catalog, Objects: w.objects,
		MaxSourceArchive: 2 << 30, RegistryHost: "infraweave.example.test:8443",
	})
	w.svc.BindExpressions(registry(t))
	w.svc.BindSources(w.sources)
	return w
}

// handover hands over id in a transaction.
func (w *world) handover(t *testing.T, id kernel.ULID) (workersapi.Handover, error) {
	t.Helper()
	var h workersapi.Handover
	err := tx.Do(t.Context(), db{}, tx.Options{}, func(ctx context.Context) error {
		var err error
		h, err = w.svc.Handover(ctx, id)
		return err
	})
	return h, err
}

// firstHandover isolates independent resolution cases that share a fixture.
// Replay tests use handover directly to retain the stored record.
func (w *world) firstHandover(t *testing.T, id kernel.ULID) (workersapi.Handover, error) {
	t.Helper()
	w.store.run.ResolvedConfig = nil
	return w.handover(t, id)
}

// variable is v of the environment.
func variable(name string, value string, writeOnly bool) configapi.Element {
	return configapi.Element{Name: name, Value: secret(value), WriteOnly: writeOnly}
}

// TestUnitComputedEnvironmentNames compares the server's real handover
// with the shared view's names; the runner supplies the remaining three.
func TestUnitComputedEnvironmentNames(t *testing.T) {
	w := newWorld(t)
	h, err := w.handover(t, w.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(h.Spec.Environment))
	for _, v := range h.Spec.Environment {
		names = append(names, v.Name)
	}
	want := slices.DeleteFunc(kernel.ComputedEnvironmentNames(), func(name string) bool {
		return name == kernel.APITokenVariable || name == kernel.APIEndpointVariable || name == kernel.RunStateVariable
	})
	if len(want) != 15 || !slices.Equal(names, want) {
		t.Errorf("server environment %v; computed server names %v", names, want)
	}
}

func storedRuntime(t *testing.T, vendor string, raw json.RawMessage) json.RawMessage {
	t.Helper()
	input, err := runtimeconfig.Parse(raw, vendor)
	if err != nil {
		t.Fatal(err)
	}
	return input.Stored()
}

// sealed is the secrets document of h.
type sealed struct {
	Environment       map[string]string `json:"environment"`
	Files             map[string][]byte `json:"files"`
	APIToken          string            `json:"apiToken"`
	APITokenExpiresAt int64             `json:"apiTokenExpiresAt"`
	ArtifactKey       []byte            `json:"artifactKey"`

	OIDCToken          *string `json:"oidcToken"`
	OIDCTokenExpiresAt *int64  `json:"oidcTokenExpiresAt"`
}

// TestUnitHandover checks that a handover renders each variable's
// templates against env, stack and run, puts a write-only value and one
// whose template reads a write-only variable in the secrets, by name
// alone in the spec, with the in-run API token and the artifact key, and
// adds infraweave's own variables unless the stack sets one; that the
// runtime configuration's runner image and project root win over the
// stack's; and that a stack with no labels has an empty list.
func TestUnitHandover(t *testing.T) {
	w := newWorld(t)
	w.store.run.RuntimeConfig = storedRuntime(t, "terraform", json.RawMessage(
		`{"runnerImage":"ghcr.io/acme/run","projectRoot":"run-root"}`))
	mode := "600"
	w.env.resolved = configapi.Resolved{
		Elements: []configapi.Element{
			variable("REGION", "eu", false),
			variable("TOKEN", "s3cret", true),
			variable("URL", "https://${{ env.REGION }}/${{ stack.id }}/${{ run.type }}", false),
			variable("AUTH", "Bearer ${{ env.TOKEN }}", false),
			variable("SHELL", "${HOME}/bin", false),
			variable("COUNT", "${{ 1 + 2 }}", false),
			variable("ROOT", "${{ stack.projectRoot }}:${{ stack.labels[1] }}:${{ stack.space }}",
				false),
			variable("TF_VAR_infraweave_stack_id", "mine", false),
			{Name: "EMPTY"},
			{Name: "main.tf", FileMount: true, Checksum: "x", Value: secret("dGVycmFmb3JtIHt9")},
			{
				Name: "key.pem", FileMount: true, WriteOnly: true, FileMode: &mode, Checksum: "y",
				Value: secret("UFJJVkFURQ=="),
			},
		},
		Hooks: map[string][]string{"before_init": {"echo hi"}},
	}
	h, err := w.firstHandover(t, w.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if h.Account != w.run.Account || h.Pool != *w.run.WorkerPool {
		t.Errorf("handover of %s in %s", h.Account, h.Pool)
	}
	spec := h.Spec
	if spec.Run != (workersapi.SpecRun{
		Account: w.run.Account, ID: w.run.ID, Type: kernel.RunTypeTracked, State: kernel.RunStatePreparing,
		StateVersion: 2, TriggeredBy: "alice", Priority: kernel.RunPriorityNormal,
		CreatedAt: w.run.CreatedAt,
	}) {
		t.Errorf("run = %+v", spec.Run)
	}
	if st := spec.Stack; st.Slug != "infra" || st.Space != "legacy" ||
		!slices.Equal(st.Labels, []string{"a", "b"}) || *st.ProjectRoot != "run-root" ||
		st.Vendor != "terraform" || string(st.VendorConfig) != `{"version":"1.9"}` ||
		st.EnableWellKnownSecretMasking || st.EnableSensitiveOutputUpload {
		t.Errorf("stack = %+v", st)
	}
	if spec.RegistryHost != "infraweave.example.test:8443" {
		t.Errorf("registry host %q", spec.RegistryHost)
	}
	if *spec.RunnerImage != "ghcr.io/acme/run" || spec.Commit.Hash != "abc" ||
		!slices.Equal(spec.Hooks["before_init"], []string{"echo hi"}) {
		t.Errorf("image %s, commit %+v, hooks %v", *spec.RunnerImage, spec.Commit, spec.Hooks)
	}
	plain := map[string]string{}
	var hidden, names []string
	for _, v := range spec.Environment {
		names = append(names, v.Name)
		if v.WriteOnly {
			if v.Value != nil {
				t.Errorf("%s is write-only with a value", v.Name)
			}
			hidden = append(hidden, v.Name)
			continue
		}
		plain[v.Name] = *v.Value
	}
	if !slices.IsSorted(names) || !slices.Equal(hidden, []string{"AUTH", "TOKEN"}) {
		t.Errorf("variables %v, write-only %v", names, hidden)
	}
	for name, want := range map[string]string{
		"REGION": "eu", "URL": "https://eu/infra/TRACKED", "SHELL": "${HOME}/bin", "COUNT": "3",
		"ROOT": "run-root:b:legacy", "EMPTY": "", "TF_VAR_infraweave_stack_id": "mine",
		"TF_VAR_infraweave_run_id": w.run.ID.String(), "TF_VAR_infraweave_commit_sha": "abc",
		"TF_VAR_infraweave_project_root": "run-root", "TF_VAR_infraweave_repository": "infra",
		"TF_VAR_infraweave_run_trigger": "alice", "TF_VAR_infraweave_run_type": "TRACKED",
		"TF_VAR_infraweave_space_id": "legacy", "TF_VAR_infraweave_stack_branch": "main",
		"TF_VAR_infraweave_stack_labels": "a,b", "TF_VAR_infraweave_stack_labels_list": `["a","b"]`,
		"TF_VAR_infraweave_workspace_root": handover.WorkspaceRoot,
		"TF_VAR_infraweave_account_name":   "acme", "TF_VAR_infraweave_commit_branch": "main",
		"TF_VAR_infraweave_local_preview": "false",
	} {
		if plain[name] != want {
			t.Errorf("%s = %q, want %q", name, plain[name], want)
		}
	}
	if len(spec.Files) != 2 || spec.Files[0].Path != "key.pem" || spec.Files[0].Content != nil ||
		!spec.Files[0].WriteOnly || *spec.Files[0].Mode != "600" ||
		string(spec.Files[1].Content) != "terraform {}" {
		t.Errorf("files = %+v", spec.Files)
	}
	if fmt.Sprint(h.Secrets) != "[redacted]" {
		t.Errorf("the secrets print as %v", h.Secrets)
	}
	var got sealed
	if err := json.Unmarshal(h.Secrets.Reveal(), &got); err != nil {
		t.Fatal(err)
	}
	secrets := map[string]string{"TOKEN": "s3cret", "AUTH": "Bearer s3cret"}
	if !maps.Equal(got.Environment, secrets) || string(got.Files["key.pem"]) != "PRIVATE" ||
		len(got.Files) != 1 || got.APIToken != "in-run" || got.APITokenExpiresAt != 2e9 ||
		string(got.ArtifactKey) != string(w.store.key) {
		t.Errorf("secrets = %+v", got)
	}
	if strings.Contains(string(h.Secrets.Reveal()), "sourceCredential") {
		t.Errorf("the secrets carry a source credential: %s", h.Secrets.Reveal())
	}
	if spec.Source.Kind != workersapi.SourceArchive || spec.Source.URL != "https://store.test/sources/acct/run" ||
		!slices.Equal(w.sources.asked, []string{"abc"}) || w.sources.req.MaxSize != 2<<30 ||
		!slices.Equal(w.sources.req.SparsePaths, spec.Source.SparsePaths) {
		t.Errorf("source = %+v, asked for %v with %+v", spec.Source, w.sources.asked, w.sources.req)
	}
	if spec.Tool == nil || *spec.Tool != (workersapi.SpecTool{
		Name: "terraform", Version: "1.9.8", Download: true,
	}) || !slices.Equal(w.catalog.asked, []string{"1.9"}) {
		t.Errorf("tool = %+v, asked %v", spec.Tool, w.catalog.asked)
	}
	if !slices.Equal(w.tokens.got, []accessapi.InRunRequest{
		{Account: w.run.Account, Run: w.run.ID, Slug: "infra"},
	}) {
		t.Errorf("in-run tokens minted for %+v", w.tokens.got)
	}
	w.store.run.RuntimeConfig, w.stacks.labels = nil, nil
	w.env.resolved = configapi.Resolved{}
	h, err = w.firstHandover(t, w.run.ID)
	if err != nil || *h.Spec.RunnerImage != "ghcr.io/acme/stack" ||
		*h.Spec.Stack.ProjectRoot != "stack-root" || h.Spec.RuntimeConfig != nil ||
		h.Spec.Stack.Labels == nil || len(h.Spec.Stack.Labels) != 0 {
		t.Errorf("with no runtime configuration = %+v, %v", h.Spec, err)
	}
}

// TestUnitHandoverMetadata checks the account, commit branch and local
// preview variables of a tracked run, a run proposed on a pull request's
// head branch and a run that previews a local workspace, and that a stack
// variable of the same name overrides each.
func TestUnitHandoverMetadata(t *testing.T) {
	for _, tc := range []struct {
		name         string
		typ          kernel.RunType
		branch       string
		localPreview bool
		set          []configapi.Element
		want         map[string]string
	}{
		{
			name: "a tracked run", typ: kernel.RunTypeTracked, branch: "main",
			want: map[string]string{
				"account_name": "acme", "commit_branch": "main",
				"local_preview": "false",
			},
		},
		{
			name: "a run proposed on a pull request", typ: kernel.RunTypeProposed,
			branch: "feature/vpc",
			want: map[string]string{
				"account_name": "acme", "commit_branch": "feature/vpc",
				"local_preview": "false",
			},
		},
		{
			name: "a local preview", typ: kernel.RunTypeProposed, branch: "main",
			localPreview: true,
			want: map[string]string{
				"account_name": "acme", "commit_branch": "main",
				"local_preview": "true",
			},
		},
		{
			name: "stack variables", typ: kernel.RunTypeTracked, branch: "main",
			set: []configapi.Element{
				variable("TF_VAR_infraweave_account_name", "other", false),
				variable("TF_VAR_infraweave_commit_branch", "release", false),
				variable("TF_VAR_infraweave_local_preview", "true", true),
			},
			want: map[string]string{"account_name": "other", "commit_branch": "release"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.store.run.Type, w.store.run.Commit.Branch = tc.typ, tc.branch
			if tc.localPreview {
				w.store.run.LocalWorkspace = "acct/stack/upload"
			}
			w.env.resolved.Elements = tc.set
			h, err := w.firstHandover(t, w.run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if h.Spec.Commit.Branch != tc.branch || h.Spec.Stack.ID != w.store.run.Stack {
				t.Fatal("worker admission lost the immutable stack or run source branch")
			}
			got := map[string]string{}
			count := map[string]int{}
			for _, v := range h.Spec.Environment {
				name, ok := strings.CutPrefix(v.Name, "TF_VAR_infraweave_")
				if !ok {
					continue
				}
				count[name]++
				if v.Value != nil {
					got[name] = *v.Value
				}
			}
			for name, want := range tc.want {
				if got[name] != want || count[name] != 1 {
					t.Errorf("%s = %q (%d set), want %q", name, got[name], count[name], want)
				}
			}
			if tc.set != nil && (got["local_preview"] != "" || count["local_preview"] != 1) {
				t.Errorf("a write-only local_preview = %q (%d set)", got["local_preview"],
					count["local_preview"])
			}
		})
	}
}

// TestUnitHandoverOverrides checks that a run's overrides replace the
// stack's variables of their names, unrendered, keeping a write-only
// one sealed; that a template reads the overridden value; that an
// override no variable names is set in the clear; and that a failed read
// of the overrides fails the handover.
func TestUnitHandoverOverrides(t *testing.T) {
	w := newWorld(t)
	w.env.resolved.Elements = []configapi.Element{
		variable("REGION", "eu", false),
		variable("TOKEN", "s3cret", true),
		variable("URL", "https://${{ env.REGION }}.example.com", false),
	}
	w.store.overrides = []lifecycle.Override{
		{Name: "REGION", Value: "${{ us }}"},
		{Name: "TOKEN", Value: "t3st"},
		{Name: "DEBUG", Value: "1"},
	}
	h, err := w.firstHandover(t, w.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	clear, writeOnly := map[string]string{}, map[string]bool{}
	for _, v := range h.Spec.Environment {
		if v.Value != nil {
			clear[v.Name] = *v.Value
		}
		writeOnly[v.Name] = v.WriteOnly
	}
	if clear["REGION"] != "${{ us }}" || clear["DEBUG"] != "1" ||
		clear["URL"] != "https://${{ us }}.example.com" || !writeOnly["TOKEN"] {
		t.Errorf("environment = %v, write-only %v", clear, writeOnly)
	}
	var got sealed
	if err := json.Unmarshal(h.Secrets.Reveal(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Environment["TOKEN"] != "t3st" {
		t.Errorf("the sealed TOKEN = %q", got.Environment["TOKEN"])
	}

	down := errors.New("store down")
	w.store.overrideErr = down
	if _, err := w.firstHandover(t, w.run.ID); !errors.Is(err, down) {
		t.Errorf("a handover whose overrides fail = %v", err)
	}
}

// TestUnitHandoverRuntimeConfiguration crosses the typed input, configuration
// resolver and immutable record seams; the configuration package checks the
// actual context wrapping order independently.
func TestUnitHandoverRuntimeConfiguration(t *testing.T) {
	w := newWorld(t)
	w.store.run.RuntimeConfig = storedRuntime(t, "terraform", json.RawMessage(`{
		"beforePlan":["echo runtime"], "afterPlan":[],
		"projectRoot":"infra", "runnerImage":"runtime:one", "gitSparseCheckoutPaths":["infra"],
		"environment":[{"key":"TOKEN","value":"runtime-secret"},{"key":"LEVEL","value":"${{ literal }}"}]
	}`))
	w.store.overrides = []lifecycle.Override{
		{Name: "TOKEN", Value: "runtime-secret"},
		{Name: "LEVEL", Value: "${{ literal }}"},
	}
	w.env.resolved.Hooks = map[string][]string{"before_plan": {"context guard", "echo runtime"}}
	w.env.resolved.Elements = []configapi.Element{variable("TOKEN", "stack-secret", true), variable("LEVEL", "context", false)}
	h, err := w.firstHandover(t, w.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(w.env.hooks["before_plan"], []string{"echo runtime"}) ||
		w.env.hooks["after_plan"] == nil || len(w.env.hooks["after_plan"]) != 0 ||
		*w.stacks.settings.ProjectRoot == "infra" || *h.Spec.Stack.ProjectRoot != "infra" ||
		h.Spec.RunnerImage == nil || *h.Spec.RunnerImage != "runtime:one" ||
		!slices.Equal(h.Spec.Source.SparsePaths, []string{"infra"}) {
		t.Fatalf("runtime overrides: hooks %v, spec %+v", w.env.hooks, h.Spec)
	}
	var sec sealed
	if err := json.Unmarshal(h.Secrets.Reveal(), &sec); err != nil || sec.Environment["TOKEN"] != "runtime-secret" {
		t.Fatalf("write-only runtime variable: %+v, %v", sec.Environment, err)
	}
	for _, v := range h.Spec.Environment {
		if v.Name == "TOKEN" && (v.Value != nil || !v.WriteOnly) ||
			v.Name == "LEVEL" && (v.Value == nil || *v.Value != "${{ literal }}") {
			t.Fatalf("runtime variables stay unrendered and keep write-only: %+v", v)
		}
	}
	c := w.store.run.ResolvedConfig.Configuration
	if !reflect.DeepEqual(c.Environment, []runtimeconfig.Variable{{Key: "TOKEN"}, {Key: "LEVEL"}}) ||
		!slices.Equal(c.BeforePlan, h.Spec.Hooks["before_plan"]) ||
		!slices.Equal(c.GitSparseCheckoutPaths, []string{"infra"}) ||
		strings.Contains(string(h.Spec.RuntimeConfig), "runtime-secret") {
		t.Fatalf("recorded effective configuration: %+v", c)
	}
	w.stacks.settings.GitSparseCheckoutPaths = []string{"changed"}
	w.env.resolved.Hooks = map[string][]string{"before_plan": {"changed"}}
	w.store.overrides[0].Value = "fresh-secret"
	h, err = w.handover(t, w.run.ID)
	if err != nil || !slices.Equal(h.Spec.Source.SparsePaths, []string{"infra"}) ||
		!slices.Equal(h.Spec.Hooks["before_plan"], c.BeforePlan) {
		t.Fatalf("runtime record replay: %+v, %v", h.Spec, err)
	}
	if err := json.Unmarshal(h.Secrets.Reveal(), &sec); err != nil || sec.Environment["TOKEN"] != "fresh-secret" {
		t.Fatalf("replay reopens variables: %+v, %v", sec.Environment, err)
	}
}

func TestUnitHandoverRuntimeVersions(t *testing.T) {
	for name, c := range map[string]struct{ vendor, yaml, driven string }{
		"Terraform":       {"terraform", "terraform_version: 1.6.6", "terraform"},
		"legacy OpenTofu": {"terraform", "terraform_workflow_tool: OPEN_TOFU\nopentofu_version: 1.6.3", "tofu"},
		"native OpenTofu": {"opentofu", "opentofu: {version: 1.6.3}", "tofu"},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.stacks.settings.Vendor = c.vendor
			raw, _ := json.Marshal(map[string]string{"yaml": c.yaml})
			w.store.run.RuntimeConfig = storedRuntime(t, c.vendor, raw)
			h, err := w.firstHandover(t, w.run.ID)
			if err != nil || h.Spec.Tool == nil || h.Spec.Tool.Name != c.driven || len(w.catalog.asked) != 1 ||
				!strings.Contains(c.yaml, w.catalog.asked[0]) {
				t.Fatalf("runtime version: %+v, constraints %v, %v", h.Spec.Tool, w.catalog.asked, err)
			}
			w.catalog.invalid = true
			if _, err := w.firstHandover(t, w.run.ID); err == nil {
				t.Fatal("unmatched runtime constraint accepted")
			} else if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || inv.Errors[0].Pointer != "/runtimeConfig/yaml" ||
				!strings.Contains(inv.Detail, "/runtimeConfig/yaml") {
				t.Fatalf("runtime constraint diagnostic: %v", err)
			}
		})
	}
	for _, config := range []string{`{}`, `{"gitSparseCheckoutPaths":[]}`} {
		w := newWorld(t)
		w.store.run.RuntimeConfig = storedRuntime(t, "terraform", json.RawMessage(config))
		w.stacks.settings.GitSparseCheckoutPaths = []string{"stack"}
		h, err := w.firstHandover(t, w.run.ID)
		if err != nil || !slices.Equal(h.Spec.Source.SparsePaths, []string{"stack"}) {
			t.Fatalf("sparse fallback for %s: %+v, %v", config, h.Spec.Source, err)
		}
	}
}

// TestUnitHandoverStateBackend checks that the specification names the
// state backend, StatePath and the stack's ULID, exactly when infraweave
// keeps the stack's state.
func TestUnitHandoverStateBackend(t *testing.T) {
	w := newWorld(t)
	h, err := w.firstHandover(t, w.run.ID)
	if err != nil || h.Spec.StateBackend != nil {
		t.Errorf("a stack without managed state = %+v, %v", h.Spec.StateBackend, err)
	}
	w.stacks.settings.ManagesState = true
	h, err = w.firstHandover(t, w.run.ID)
	want := "/state/v1/stacks/" + w.run.Stack.String()
	if err != nil || h.Spec.StateBackend == nil || h.Spec.StateBackend.Path != want {
		t.Errorf("a stack with managed state = %+v, %v; want %s", h.Spec.StateBackend, err, want)
	}
}

// TestUnitHandoverTask checks that a TASK run's specification carries its
// command and skipInitialization, and that no other run's carries a task.
func TestUnitHandoverTask(t *testing.T) {
	w := newWorld(t)
	h, err := w.firstHandover(t, w.run.ID)
	if err != nil || h.Spec.Task != nil {
		t.Errorf("a tracked run's task = %+v, %v", h.Spec.Task, err)
	}
	task := kernel.Task{Command: "terraform output -json", SkipInitialization: true}
	w.store.run.Type, w.store.run.Task = kernel.RunTypeTask, &task
	h, err = w.firstHandover(t, w.run.ID)
	if err != nil || h.Spec.Task == nil || *h.Spec.Task != task ||
		h.Spec.Run.Type != kernel.RunTypeTask {
		t.Errorf("a task's specification = %+v, %v", h.Spec.Task, err)
	}
}

// TestUnitHandoverTargets checks that the specification of a run claimed
// from REPLAN_REQUESTED carries its replan's targets, and that of a run
// in any other state none, though the run keeps them.
func TestUnitHandoverTargets(t *testing.T) {
	w := newWorld(t)
	targets := []string{"terraform_data.this", `module.app["a"].aws_instance.web[0]`}
	w.store.run.ReplanTargets = targets
	h, err := w.firstHandover(t, w.run.ID)
	if err != nil || h.Spec.Targets != nil {
		t.Errorf("a run in %s carries targets %q, %v", w.store.run.State, h.Spec.Targets, err)
	}
	w.store.run.State = kernel.RunStatePreparingReplan
	h, err = w.firstHandover(t, w.run.ID)
	if err != nil || !slices.Equal(h.Spec.Targets, targets) {
		t.Errorf("a replan's targets = %q, %v; want %q", h.Spec.Targets, err, targets)
	}
}

// renderer fails every Check with check and every Evaluate with eval.
type renderer struct{ check, eval error }

func (r renderer) Check(expr.Request) (expr.Check, error) { return expr.Check{}, r.check }

func (r renderer) Evaluate(context.Context, expr.Request, expr.Input) (expr.Result, error) {
	return expr.Result{}, r.eval
}

// TestUnitHandoverRefused checks that a run no account has, or that is not
// on a private pool's worker, is workersapi.ErrNotOnWorker, that a
// template that fails to render is a *kernel.Invalid naming the variable
// and, when it reads a secret, nothing of the failure, and that each
// read's failure fails the handover.
func TestUnitHandoverRefused(t *testing.T) {
	w := newWorld(t)
	if _, err := w.svc.Handover(t.Context(), w.run.ID); !errors.Is(err,
		lifecycle.ErrNoTransaction) {
		t.Errorf("outside a transaction = %v", err)
	}
	if _, err := w.firstHandover(t, kernel.NewULID()); !errors.Is(err, workersapi.ErrNotOnWorker) {
		t.Errorf("no such run = %v", err)
	}
	w.store.run.State = kernel.RunStateFinished
	if _, err := w.firstHandover(t, w.run.ID); !errors.Is(err, workersapi.ErrNotOnWorker) {
		t.Errorf("a finished run = %v", err)
	}
	w.store.run.State, w.store.run.WorkerPool = kernel.RunStatePreparing, nil
	if _, err := w.firstHandover(t, w.run.ID); !errors.Is(err, workersapi.ErrNotOnWorker) {
		t.Errorf("a public pool's run = %v", err)
	}
	w.store.run.WorkerPool = w.run.WorkerPool
	w.env.resolved.Elements = []configapi.Element{
		variable("TOKEN", "s3cret", true),
		variable("BAD", "${{ env.MISSING }}", false),
	}
	_, err := w.firstHandover(t, w.run.ID)
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok ||
		!strings.Contains(inv.Detail, "BAD") || !strings.Contains(inv.Detail, "MISSING") {
		t.Errorf("a missing variable = %v", err)
	}
	for source, want := range map[string]string{
		"${{ int(env.TOKEN) }}": "The variable BAD's template does not render.",
		"${{ env. }}":           "",
		"${{ 0.0 / 0.0 }}":      "",
	} {
		w.env.resolved.Elements[1] = variable("BAD", source, false)
		_, err := w.firstHandover(t, w.run.ID)
		inv, ok := errors.AsType[*kernel.Invalid](err)
		if !ok || !strings.Contains(inv.Detail, "BAD") || strings.Contains(inv.Detail, "s3cret") ||
			want != "" && inv.Detail != want {
			t.Errorf("%s = %v", source, err)
		}
	}
	w.env.resolved.Elements = []configapi.Element{variable("URL", "${{ 1 }}", false)}
	for name, r := range map[string]handover.Renderer{
		"a check that fails":       renderer{check: expr.ErrUnknownSurface},
		"an evaluation that fails": renderer{eval: context.Canceled},
	} {
		w.svc.BindExpressions(r)
		if _, err := w.firstHandover(t, w.run.ID); err == nil || errors.As(err, new(*kernel.Invalid)) {
			t.Errorf("%s = %v", name, err)
		}
	}
	w.svc.BindExpressions(nil)
	if _, err := w.firstHandover(t, w.run.ID); err == nil {
		t.Error("a template with no registry bound rendered")
	}
	w.env.resolved.Elements = nil
	w.store.run.RuntimeConfig = json.RawMessage(`[`)
	if _, err := w.firstHandover(t, w.run.ID); err == nil {
		t.Error("a runtime configuration that does not decode was handed over")
	}
	w.store.run.RuntimeConfig = nil
	for name, fail := range map[string]func(bool){
		"the run":         func(on bool) { w.store.err = cond(on) },
		"the settings":    func(on bool) { w.stacks.fail = map[bool]string{true: "Settings"}[on] },
		"the labels":      func(on bool) { w.stacks.fail = map[bool]string{true: "Labels"}[on] },
		"the spaces":      func(on bool) { w.spaces.err = cond(on) },
		"the account":     func(on bool) { w.accounts.err = cond(on) },
		"the environment": func(on bool) { w.env.err = cond(on) },
		"the token":       func(on bool) { w.tokens.err = cond(on) },
		"the source":      func(on bool) { w.sources.err = cond(on) },
		"the catalogue":   func(on bool) { w.catalog.err = cond(on) },
		"the key":         func(on bool) { w.store.keyErr = cond(on) },
	} {
		fail(true)
		if _, err := w.firstHandover(t, w.run.ID); !errors.Is(err, errDown) {
			t.Errorf("%s down = %v", name, err)
		}
		fail(false)
	}
}

// cond is errDown when on.
func cond(on bool) error {
	if on {
		return errDown
	}
	return nil
}

// TestUnitHandoverLocalPreview checks that a local preview's source is a
// signed GET of its uploaded archive, with no credential and no Git source
// asked for, even before sources are bound; that an expired upload is a
// *kernel.Invalid saying so; and that a failed signing fails the
// handover.
func TestUnitHandoverLocalPreview(t *testing.T) {
	w := newWorld(t)
	w.store.run.Type, w.store.run.LocalWorkspace = kernel.RunTypeProposed, "acct/stack/upload"
	w.svc = handover.New(handover.Deps{
		Store: w.store, Stacks: w.stacks, Spaces: w.spaces, Accounts: w.accounts,
		Environment: w.env, Tokens: w.tokens, Catalog: w.catalog, Objects: w.objects,
		MaxSourceArchive: 2 << 30,
	})
	w.svc.BindExpressions(registry(t))
	h, err := w.firstHandover(t, w.run.ID)
	if err != nil || !reflect.DeepEqual(h.Spec.Source, workersapi.SpecSource{
		Kind: workersapi.SourceArchive, URL: "https://store.test/uploads/acct/stack/upload",
	}) || len(w.sources.asked) != 0 {
		t.Fatalf("a local preview = %+v, %v; asked %v", h.Spec.Source, err, w.sources.asked)
	}
	if strings.Contains(string(h.Secrets.Reveal()), "sourceCredential") {
		t.Errorf("a local preview's secrets name a credential: %s", h.Secrets.Reveal())
	}
	w.objects.live = nil
	if _, err := w.firstHandover(t, w.run.ID); err == nil ||
		!strings.Contains(err.Error(), "local workspace has expired") {
		t.Errorf("an expired upload = %v", err)
	}
	w.objects.err = errDown
	if _, err := w.firstHandover(t, w.run.ID); !errors.Is(err, errDown) {
		t.Errorf("a failed signing = %v", err)
	}
}

// TestUnitHandoverCPUProfiling checks that a run profiles its tool's CPU
// only on an OpenTofu stack whose settings enable it, at a release of
// 1.11 or later.
func TestUnitHandoverCPUProfiling(t *testing.T) {
	w := newWorld(t)
	w.sources.src = runsapi.Source{Archive: "acct/run"}
	constraint := ">= 1.0"
	w.stacks.settings.TerraformVersion = &constraint
	for _, c := range []struct {
		vendor, settings, release string
		want                      bool
	}{
		{"opentofu", `{"enableCPUProfiling":true}`, "1.11.0", true},
		{"opentofu", `{"enableCPUProfiling":true}`, "1.12.3", true},
		{"opentofu", `{"enableCPUProfiling":true}`, "1.10.7", false},
		{"opentofu", `{"enableCPUProfiling":true}`, "1.11.0-beta1", false},
		{"opentofu", `{"enableCPUProfiling":false}`, "1.11.0", false},
		{"opentofu", `{}`, "1.11.0", false},
		{"opentofu", `[`, "1.11.0", false},
		{"terraform", `{"enableCPUProfiling":true}`, "1.14.2", false},
	} {
		w.stacks.settings.Vendor = c.vendor
		w.stacks.settings.VendorConfig = json.RawMessage(c.settings)
		w.catalog.effective = c.release
		h, err := w.firstHandover(t, w.run.ID)
		if c.settings == "[" {
			if err == nil || w.store.run.ResolvedConfig != nil {
				t.Errorf("invalid vendor settings were recorded: %v", err)
			}
			continue
		}
		if err != nil || h.Spec.Tool == nil || h.Spec.Tool.CPUProfiling != c.want {
			t.Errorf("%s %s at %s: %+v, %v", c.vendor, c.settings, c.release, h.Spec.Tool, err)
		}
	}
}

// TestUnitHandoverConcise checks that a run's plan passes -concise only
// on an OpenTofu stack whose settings enable it, at 1.7 or later, and its
// apply and destroy at 1.10 or later.
func TestUnitHandoverConcise(t *testing.T) {
	w := newWorld(t)
	w.sources.src = runsapi.Source{Archive: "acct/run"}
	constraint := ">= 1.7"
	w.stacks.settings.TerraformVersion = &constraint
	for _, c := range []struct {
		vendor, settings, release string
		plan, apply               bool
	}{
		{"opentofu", `{"concise":true}`, "1.13.9", true, true},
		{"opentofu", `{"concise":true}`, "1.10.0", true, true},
		{"opentofu", `{"concise":true}`, "1.9.4", true, false},
		{"opentofu", `{"concise":true}`, "1.7.0", true, false},
		{"opentofu", `{"concise":true}`, "1.6.3", false, false},
		{"opentofu", `{"concise":true}`, "not a release", false, false},
		{"opentofu", `{"concise":false}`, "1.13.9", false, false},
		{"opentofu", `{}`, "1.13.9", false, false},
		{"terraform", `{}`, "1.14.2", false, false},
	} {
		w.stacks.settings.Vendor = c.vendor
		w.stacks.settings.VendorConfig = json.RawMessage(c.settings)
		w.catalog.effective = c.release
		h, err := w.firstHandover(t, w.run.ID)
		if err != nil || h.Spec.Tool == nil || h.Spec.Tool.ConcisePlan != c.plan ||
			h.Spec.Tool.ConciseApply != c.apply {
			t.Errorf("%s %s at %s: %+v, %v", c.vendor, c.settings, c.release, h.Spec.Tool, err)
		}
	}
}

// TestUnitHandoverLockfileReadonly checks that a run's init keeps the
// dependency lock file on every release of an OpenTofu stack whose
// settings ask it, and on no other stack's.
func TestUnitHandoverLockfileReadonly(t *testing.T) {
	w := newWorld(t)
	w.sources.src = runsapi.Source{Archive: "acct/run"}
	constraint := ">= 1.6"
	w.stacks.settings.TerraformVersion = &constraint
	for _, c := range []struct {
		vendor, settings, release string
		want                      bool
	}{
		{"opentofu", `{"lockfileReadonly":true}`, "1.13.9", true},
		{"opentofu", `{"lockfileReadonly":true}`, "1.6.0", true},
		{"opentofu", `{"lockfileReadonly":false}`, "1.13.9", false},
		{"opentofu", `{}`, "1.13.9", false},
		{"terraform", `{}`, "1.14.2", false},
	} {
		w.stacks.settings.Vendor = c.vendor
		w.stacks.settings.VendorConfig = json.RawMessage(c.settings)
		w.catalog.effective = c.release
		h, err := w.firstHandover(t, w.run.ID)
		if err != nil || h.Spec.Tool == nil || h.Spec.Tool.LockfileReadonly != c.want {
			t.Errorf("%s %s at %s: %+v, %v", c.vendor, c.settings, c.release, h.Spec.Tool, err)
		}
	}
}

// TestUnitHandoverSourceAndTool checks a raw Git source, with no
// credential and not narrowed; an OpenTofu stack's tofu at the release
// its terraformVersion resolves to, over its settings' version, run from
// the image when the stack skips the download; masking and sensitive
// output upload as the stack sets them; no tool for a vendor that mounts none; that a constraint no release
// meets is a *kernel.Invalid naming the setting it comes from, and a
// catalogue that lists none one naming /terraformVersion; and that a
// handover refused for its tool, or with no sources bound, mints neither
// the source's token nor the in-run API token.
func TestUnitHandoverSourceAndTool(t *testing.T) {
	w := newWorld(t)
	w.sources.src = runsapi.Source{Archive: "acct/run"}
	constraint := " ~> 1.9 "
	w.stacks.settings.Vendor, w.stacks.settings.TerraformVersion = "opentofu", &constraint
	w.stacks.settings.SkipVendorBinaryDownload = true
	w.stacks.settings.EnableWellKnownSecretMasking = true
	w.stacks.settings.EnableSensitiveOutputUpload = true
	h, err := w.firstHandover(t, w.run.ID)
	if err != nil || h.Spec.Source.URL != "https://store.test/sources/acct/run" ||
		h.Spec.Tool == nil ||
		*h.Spec.Tool != (workersapi.SpecTool{Name: "tofu", Version: "1.9.8"}) ||
		!slices.Equal(w.catalog.asked, []string{" ~> 1.9 "}) ||
		!h.Spec.Stack.EnableWellKnownSecretMasking || !h.Spec.Stack.EnableSensitiveOutputUpload {
		t.Fatalf("an OpenTofu stack on raw Git = %+v, %v; asked %v", h.Spec, err, w.catalog.asked)
	}
	if strings.Contains(string(h.Secrets.Reveal()), "sourceCredential") {
		t.Errorf("raw Git's secrets name a credential: %s", h.Secrets.Reveal())
	}

	w.stacks.settings.Vendor = "pulumi"
	if h, err = w.firstHandover(t, w.run.ID); err != nil || h.Spec.Tool != nil {
		t.Errorf("a vendor with no tool = %+v, %v", h.Spec.Tool, err)
	}

	w.stacks.settings.Vendor = "terraform"
	asked, minted := len(w.sources.asked), len(w.tokens.got)
	for _, tc := range []struct {
		name, pointer string
		set           func()
	}{
		{"a constraint no release meets", "/terraformVersion", func() { w.catalog.invalid = true }},
		{
			"a settings' version no release meets", "/vendorConfig/terraform/version",
			func() { w.stacks.settings.TerraformVersion = nil },
		},
		{"a catalogue that lists none", "/terraformVersion", func() {
			w.catalog.invalid, w.stacks.settings.VendorConfig = false, nil
			w.catalog.versions = nil
		}},
	} {
		tc.set()
		_, err := w.firstHandover(t, w.run.ID)
		inv, ok := errors.AsType[*kernel.Invalid](err)
		if !ok || len(inv.Errors) != 1 || inv.Errors[0].Pointer != tc.pointer {
			t.Errorf("%s = %v", tc.name, err)
		}
	}
	if len(w.sources.asked) != asked || len(w.tokens.got) != minted {
		t.Errorf("a refused tool minted: sources %v, tokens %v", w.sources.asked, w.tokens.got)
	}

	w.catalog.versions = []string{"1.14.2"}
	w.svc.BindSources(nil)
	if _, err := w.firstHandover(t, w.run.ID); err == nil || len(w.tokens.got) != minted {
		t.Errorf("no sources bound = %v, tokens %v", err, w.tokens.got)
	}
}

// TestUnitHandoverSourceArchive checks that a source over
// runs.source.max_archive_size refuses the handover with a note naming
// the setting, that another failure to build it keeps its cause, and
// that an archive the store cannot sign fails the handover.
func TestUnitHandoverSourceArchive(t *testing.T) {
	w := newWorld(t)
	w.sources.err = fmt.Errorf("vcs: %w: 9 bytes", runsapi.ErrSourceTooLarge)
	_, err := w.firstHandover(t, w.run.ID)
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok ||
		!strings.Contains(inv.Detail, "runs.source.max_archive_size") {
		t.Errorf("a source over the limit = %v", err)
	}
	offline := errors.New("the provider is offline")
	w.sources.err = offline
	if _, err := w.firstHandover(t, w.run.ID); !errors.Is(err, offline) {
		t.Errorf("a failing source = %v", err)
	}
	w.sources.err, w.objects.err = nil, offline
	if _, err := w.firstHandover(t, w.run.ID); !errors.Is(err, offline) {
		t.Errorf("an archive the store cannot sign = %v", err)
	}
}

// TestUnitHandoverTerragrunt checks a Terragrunt stack's run: it mounts
// the tool its tool setting drives, at the release the stack's
// terraformVersion, else its settings' terraformVersion, allows, and
// Terragrunt at the release its terragruntVersion allows, each the newest
// listed when it sets none and each run from the image when the stack
// skips the download; a constraint either way that no release meets is a
// *kernel.Invalid naming its setting; and a stack of another vendor mounts
// no Terragrunt.
func TestUnitHandoverTerragrunt(t *testing.T) {
	w := newWorld(t)
	w.sources.src = runsapi.Source{Archive: "acct/run"}
	w.stacks.settings.Vendor, w.stacks.settings.TerraformVersion = "terragrunt", nil
	w.stacks.settings.VendorConfig = json.RawMessage(`{"tool":"OPEN_TOFU",
		"terragruntVersion":"~> 0.93.0","terraformVersion":"~> 1.10.0","useRunAll":true}`)
	w.catalog.releases = map[vendorsapi.Vendor]string{
		vendorsapi.OpenTofu: "1.10.7", vendorsapi.Terragrunt: "0.93.3", vendorsapi.Terraform: "1.13.4",
	}
	w.catalog.asked, w.catalog.vendors = nil, nil
	h, err := w.firstHandover(t, w.run.ID)
	if err != nil || h.Spec.Tool == nil || h.Spec.Terragrunt == nil ||
		*h.Spec.Tool != (workersapi.SpecTool{Name: "tofu", Version: "1.10.7", Download: true}) ||
		*h.Spec.Terragrunt != (workersapi.SpecTerragrunt{Version: "0.93.3", Download: true, RunAll: true}) ||
		!slices.Equal(w.catalog.asked, []string{"~> 1.10.0", "~> 0.93.0"}) ||
		!slices.Equal(w.catalog.vendors, []vendorsapi.Vendor{
			vendorsapi.OpenTofu,
			vendorsapi.Terragrunt,
		}) || h.Spec.Stack.Vendor != "terragrunt" {
		t.Fatalf("an OpenTofu Terragrunt stack = tool %+v, terragrunt %+v, %v; asked %v of %v",
			h.Spec.Tool, h.Spec.Terragrunt, err, w.catalog.asked, w.catalog.vendors)
	}

	top := "1.13.4"
	w.stacks.settings.TerraformVersion = &top
	w.stacks.settings.SkipVendorBinaryDownload = true
	w.stacks.settings.VendorConfig = json.RawMessage(`{"terragruntVersion":" ","terraformVersion":"~> 1.14.0"}`)
	w.catalog.versions = []string{"0.99.0"}
	w.catalog.asked, w.catalog.vendors = nil, nil
	h, err = w.firstHandover(t, w.run.ID)
	if err != nil ||
		*h.Spec.Tool != (workersapi.SpecTool{Name: "terraform", Version: "1.13.4"}) ||
		*h.Spec.Terragrunt != (workersapi.SpecTerragrunt{Version: "0.99.0"}) ||
		!slices.Equal(w.catalog.asked, []string{"1.13.4"}) ||
		!slices.Equal(w.catalog.vendors, []vendorsapi.Vendor{
			vendorsapi.Terraform,
			vendorsapi.Terragrunt,
		}) {
		t.Errorf("a Terraform Terragrunt stack = tool %+v, terragrunt %+v, %v; asked %v of %v",
			h.Spec.Tool, h.Spec.Terragrunt, err, w.catalog.asked, w.catalog.vendors)
	}

	for _, tc := range []struct {
		name, settings, pointer string
		refused                 vendorsapi.Vendor
	}{
		{
			"a Terragrunt constraint no release meets", `{"terragruntVersion":"~> 0.50.0"}`,
			"/vendorConfig/terragrunt/terragruntVersion", vendorsapi.Terragrunt,
		},
		{
			"no Terragrunt release listed", `{}`,
			"/vendorConfig/terragrunt/terragruntVersion", vendorsapi.Terragrunt,
		},
		{
			"a tool constraint no release meets", `{"tool":"OPEN_TOFU","terraformVersion":"2.0.0"}`,
			"/vendorConfig/terragrunt/terraformVersion", vendorsapi.OpenTofu,
		},
	} {
		w.stacks.settings.TerraformVersion = nil
		w.stacks.settings.VendorConfig = json.RawMessage(tc.settings)
		w.catalog.refused = tc.refused
		_, err := w.firstHandover(t, w.run.ID)
		inv, ok := errors.AsType[*kernel.Invalid](err)
		if !ok || len(inv.Errors) != 1 || inv.Errors[0].Pointer != tc.pointer {
			t.Errorf("%s = %v", tc.name, err)
		}
	}

	// A tool no table holds mounts none, and a catalogue that fails fails
	// Terragrunt's resolution, whether a constraint is set or not.
	w.catalog.refused, w.catalog.err = "", errors.New("catalogue down")
	for _, settings := range []string{
		`{"tool":"MANUALLY_PROVISIONED"}`,
		`{"tool":"MANUALLY_PROVISIONED","terragruntVersion":"0.93.3"}`,
	} {
		w.stacks.settings.VendorConfig = json.RawMessage(settings)
		if _, err := w.firstHandover(t, w.run.ID); !errors.Is(err, w.catalog.err) {
			t.Errorf("%s while the catalogue fails = %v", settings, err)
		}
	}
	w.catalog.err = nil
	w.stacks.settings.Vendor, w.stacks.settings.VendorConfig = "terraform", nil
	if h, err := w.firstHandover(t, w.run.ID); err != nil || h.Spec.Terragrunt != nil {
		t.Errorf("a Terraform stack mounts Terragrunt %+v, %v", h.Spec.Terragrunt, err)
	}
}

// TestUnitHandoverTerragruntRunAll resolves the mode once from the runtime
// block when present, including an omitted key, otherwise from the stack.
func TestUnitHandoverTerragruntRunAll(t *testing.T) {
	for _, tc := range []struct {
		name, yaml           string
		stack, want, refused bool
	}{
		{name: "stack true", stack: true, want: true},
		{name: "stack false"},
		{name: "runtime false", yaml: "terragrunt: {use_run_all: false}", stack: true},
		{name: "runtime true", yaml: "terragrunt: {use_run_all: true}", want: true},
		{name: "runtime default", yaml: "terragrunt: {}", stack: true},
		{name: "runtime absent block", yaml: "project_root: live", stack: true, want: true},
		{name: "bad stored runtime", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			w.stacks.settings.Vendor = "terragrunt"
			w.stacks.settings.VendorConfig = json.RawMessage(fmt.Sprintf(`{"useRunAll":%t}`, tc.stack))
			if tc.yaml != "" {
				raw, err := json.Marshal(map[string]string{"yaml": tc.yaml})
				if err != nil {
					t.Fatal(err)
				}
				w.store.run.RuntimeConfig = storedRuntime(t, "terragrunt", raw)
			}
			if tc.refused {
				w.store.run.RuntimeConfig = json.RawMessage(`{"terragrunt":{"useRunAll":1}}`)
			}
			h, err := w.firstHandover(t, w.run.ID)
			if tc.refused {
				if err == nil {
					t.Fatalf("invalid runtime = %v", err)
				}
				return
			}
			if err != nil || h.Spec.Terragrunt == nil || h.Spec.Terragrunt.RunAll != tc.want {
				t.Fatalf("Terragrunt %+v, error %v; want runAll %t", h.Spec.Terragrunt, err, tc.want)
			}
		})
	}
}

// TestUnitHandoverInheritedConfiguration starts a new run with another
// run's record, so its first handover uses the inherited hooks and
// release without resolving the stack's changed configuration.
func TestUnitHandoverInheritedConfiguration(t *testing.T) {
	original := newWorld(t)
	original.env.resolved.Hooks = map[string][]string{"before_plan": {"echo original", "exit 1"}}
	first, err := original.handover(t, original.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	retry := newWorld(t)
	retry.store.run.ResolvedConfig = original.store.run.ResolvedConfig
	retry.store.recordErr, retry.catalog.err = errDown, errDown
	retry.stacks.settings.ProjectRoot = new("changed-root")
	retry.stacks.settings.RunnerImage = new("runner:changed")
	retry.stacks.settings.TerraformVersion = new("no-matching-release")
	retry.env.resolved.Hooks = map[string][]string{"before_plan": {"echo changed"}}
	retry.env.resolved.Elements = []configapi.Element{variable("LIVE", "fresh", false)}
	got, err := retry.handover(t, retry.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Spec.Run.ID != retry.run.ID || got.Spec.Run.ID == first.Spec.Run.ID ||
		!reflect.DeepEqual(got.Spec.Hooks, first.Spec.Hooks) || !reflect.DeepEqual(got.Spec.Tool, first.Spec.Tool) ||
		!reflect.DeepEqual(got.Spec.Stack.ProjectRoot, first.Spec.Stack.ProjectRoot) ||
		!reflect.DeepEqual(got.Spec.RunnerImage, first.Spec.RunnerImage) || len(retry.catalog.vendors) != 0 {
		t.Fatalf("inherited handover re-resolves configuration: %+v", got.Spec)
	}
	found := false
	for _, v := range got.Spec.Environment {
		found = found || v.Name == "LIVE" && v.Value != nil && *v.Value == "fresh"
	}
	if !found {
		t.Error("inherited handover does not read the current variables")
	}
}

func TestUnitHandoverReplaysResolvedConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, vendor, settings string
		flags                  bool
	}{
		{"terraform", "terraform", `{"version":"1.17.2","workspace":"original","useSmartSanitization":true,"externalStateAccessEnabled":true}`, true},
		{"opentofu", "opentofu", `{"version":"1.13.9","workspace":"original","enableCPUProfiling":true,"concise":true}`, false},
		{"terragrunt", "terragrunt", `{"terraformVersion":"1.13.9","terragruntVersion":"1.2.2","tool":"OPEN_TOFU","useRunAll":true,"useSmartSanitization":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			st := &w.stacks.settings
			st.Vendor, st.VendorConfig = tc.vendor, json.RawMessage(tc.settings)
			st.ManagesState, st.EnableWellKnownSecretMasking, st.EnableSensitiveOutputUpload = tc.flags, tc.flags, tc.flags
			st.SkipVendorBinaryDownload = !tc.flags
			w.catalog.releases = map[vendorsapi.Vendor]string{
				vendorsapi.Terraform: "1.17.2", vendorsapi.OpenTofu: "1.13.9", vendorsapi.Terragrunt: "1.2.2",
			}
			if tc.vendor == "terragrunt" {
				w.store.run.RuntimeConfig = storedRuntime(t, "terragrunt", json.RawMessage(
					`{"yaml":"terragrunt: {terragrunt_tool: OPEN_TOFU, terraform_version: '1.13.9', terragrunt_version: '1.2.2', use_run_all: false, use_smart_sanitization: true}"}`,
				))
			}
			w.env.resolved = configapi.Resolved{
				Hooks: map[string][]string{"before_plan": {"echo planned"}, "before_apply": {"echo original"}},
				Elements: []configapi.Element{
					variable("LIVE", "value-old-xx", false), variable("SECRET", "private-old-xx", true),
					{Name: "mounted.txt", FileMount: true, Value: secret("ZmlsZS1vbGQteHg=")},
				},
			}
			first, err := w.handover(t, w.run.ID)
			if err != nil || w.store.run.ResolvedConfig == nil {
				t.Fatalf("first handover did not record: %v", err)
			}
			before, err := json.Marshal(w.store.run.ResolvedConfig)
			if err != nil || strings.Contains(string(before), "private-old-xx") || strings.Contains(string(before), "value-old-xx") ||
				strings.Contains(string(before), "file-old-xx") || strings.Contains(string(before), "narrow") {
				t.Fatalf("record contains run values: %s, %v", before, err)
			}
			root, image, constraint := "changed-root", "runner:changed", "no-matching-release"
			st.ProjectRoot, st.RunnerImage, st.TerraformVersion = &root, &image, &constraint
			st.Vendor, st.VendorConfig = "terraform", json.RawMessage(`{"workspace":"changed","enableCPUProfiling":false,"useRunAll":true}`)
			st.ManagesState, st.EnableWellKnownSecretMasking, st.EnableSensitiveOutputUpload = !tc.flags, !tc.flags, !tc.flags
			st.SkipVendorBinaryDownload = tc.flags
			w.catalog.err = errDown
			asked := len(w.catalog.vendors)
			w.store.run.RuntimeConfig = storedRuntime(t, "terragrunt", json.RawMessage(`{"yaml":"terragrunt: {use_run_all: true}"}`))
			w.env.resolved = configapi.Resolved{
				Hooks: map[string][]string{"before_apply": {"echo changed"}},
				Elements: []configapi.Element{
					variable("LIVE", "value-new-xx", false), variable("SECRET", "private-new-xx", true),
					{Name: "mounted.txt", FileMount: true, Value: secret("ZmlsZS1uZXcteHg=")},
				},
			}
			for _, phase := range []kernel.RunState{kernel.RunStatePreparingApply, kernel.RunStatePreparingReplan, kernel.RunStatePreparing} {
				w.store.run.State = phase
				later, err := w.handover(t, w.run.ID)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(later.Spec.Tool, first.Spec.Tool) || !reflect.DeepEqual(later.Spec.Terragrunt, first.Spec.Terragrunt) ||
					!reflect.DeepEqual(later.Spec.Hooks, first.Spec.Hooks) || !reflect.DeepEqual(later.Spec.Stack, first.Spec.Stack) ||
					!reflect.DeepEqual(later.Spec.RunnerImage, first.Spec.RunnerImage) ||
					!reflect.DeepEqual(later.Spec.StateBackend, first.Spec.StateBackend) || len(w.catalog.vendors) != asked {
					t.Fatalf("%s re-resolved configuration: %+v", phase, later.Spec)
				}
				if len(later.Spec.Files) != 1 || string(later.Spec.Files[0].Content) != "file-new-xx" {
					t.Errorf("%s did not reread mounted files: %+v", phase, later.Spec.Files)
				}
				var sec sealed
				if err := json.Unmarshal(later.Secrets.Reveal(), &sec); err != nil || sec.Environment["SECRET"] != "private-new-xx" {
					t.Errorf("%s did not reread secrets: %+v, %v", phase, sec, err)
				}
				found := false
				for _, v := range later.Spec.Environment {
					if v.Name == "LIVE" && v.Value != nil && *v.Value == "value-new-xx" {
						found = true
					}
				}
				if !found {
					t.Errorf("%s did not reread variables", phase)
				}
			}
			after, _ := json.Marshal(w.store.run.ResolvedConfig)
			if string(before) != string(after) {
				t.Fatalf("later handovers rewrote the record:\n%s\n%s", before, after)
			}
		})
	}
}

func TestUnitHandoverFailedFirstRecordsNothing(t *testing.T) {
	for name, fail := range map[string]func(*world){
		"version": func(w *world) { w.catalog.invalid = true },
		"environment": func(w *world) {
			w.env.resolved.Elements = []configapi.Element{variable("BAD", "${{ missing }}", false)}
		},
		"source":       func(w *world) { w.sources.err = errDown },
		"token":        func(w *world) { w.tokens.err = errDown },
		"artifact key": func(w *world) { w.store.keyErr = errDown },
		"record write": func(w *world) { w.store.recordErr = errDown },
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			fail(w)
			if _, err := w.handover(t, w.run.ID); err == nil || w.store.run.ResolvedConfig != nil {
				t.Fatalf("failed first handover recorded a configuration: %v", err)
			}
		})
	}
}

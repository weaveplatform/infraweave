package assembly

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// trackedSources answers every branch with head and every ref with
// commit, or err.
type trackedSources struct {
	registryapi.ModuleSources

	head     string
	commit   registryapi.Commit
	err      error
	resolved []string
}

func (s *trackedSources) Check(context.Context, kernel.AccountID, registryapi.ModuleSource, string) (string, error) {
	return s.head, nil
}

func (s *trackedSources) Resolve(_ context.Context, _ kernel.AccountID, _ kernel.ULID, ref string) (registryapi.Commit, error) {
	s.resolved = append(s.resolved, ref)
	return s.commit, s.err
}

// attached answers each attachment as a context of its own, or err.
type attached struct{ err error }

func (a attached) AttachedContexts(_ context.Context, _ kernel.AccountID, as []configapi.ModuleContextAttachment) ([]configapi.AttachedContext, error) {
	out := make([]configapi.AttachedContext, len(as))
	for i, at := range as {
		out[i] = configapi.AttachedContext{Attachment: at}
	}
	return out, a.err
}

type secret []byte

func (s secret) Reveal() []byte { return s }

// environment records the request it resolves and answers out, or err.
type environment struct {
	configapi.Environment

	out []configapi.Element
	err error
	in  []configapi.ResolveRequest
}

func (e *environment) ResolveFor(_ context.Context, _ kernel.AccountID, in configapi.ResolveRequest) (configapi.Resolved, error) {
	e.in = append(e.in, in)
	return configapi.Resolved{Elements: e.out}, e.err
}

// TestAccRegistryModuleOwners reads a module a task names: by its ID to
// its ULID and space, then with the commit it tracks, whose details its
// repository answers for the hash its row holds, and with its elements
// resolved from its context attachments. A module the account lacks,
// one that tracks no commit, and a failed read of its repository or its
// configuration answer as runsapi.ModuleOwners says.
func TestAccRegistryModuleOwners(t *testing.T) {
	db, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	ctx := t.Context()
	access := oneSpace{team: kernel.NewULID()}
	mode := "0600"
	env := &environment{out: []configapi.Element{
		{Name: "TF_VAR_region", Value: secret("eu-west-1"), Checksum: "sum"},
		{Name: "config.json", FileMount: true, WriteOnly: true, FileMode: &mode},
	}}
	contexts := &attached{}
	d := New(Deps{DB: db, Spaces: access, Authz: access, Pools: anyPool{}, Contexts: contexts, Environment: env})
	acct := kernel.AccountID{ULID: kernel.NewULID()}
	p := kernel.Principal{AccountID: acct, Source: "api", Identity: "admin"}
	owners := d.ModuleOwners()

	untracked, err := d.svc.Create(ctx, p, module.CreateInput{
		Provider: "GIT", Repository: "terraform-aws-untracked", Settings: module.Settings{Branch: "main", Space: "team"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := owners.Request(ctx, acct, untracked.ID); !errors.Is(err, runsapi.ErrModuleNoCommit) {
		t.Errorf("Request of a module that tracks no commit = %v", err)
	}

	at := time.Unix(1_800_000_000, 0).UTC()
	login := "dev"
	src := &trackedSources{head: "c1", commit: registryapi.Commit{
		Hash: "c1", URL: "https://git.example/c1", Message: "Add a subnet", AuthorName: "Dev", AuthorLogin: &login, Timestamp: at,
	}}
	d.BindSources(src)
	url, root, image := "https://git.example/terraform-aws-vpc.git", "net", "runner:1"
	vpc, err := d.svc.Create(ctx, p, module.CreateInput{
		Provider: "GIT", Repository: "terraform-aws-vpc", RepositoryURL: &url,
		Settings: module.Settings{
			Branch: "main", Space: "team", Labels: []string{"b", "a"}, ProjectRoot: &root,
			SparsePaths: []string{"net"}, RunnerImage: &image, Administrative: new(true),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	shared := kernel.NewULID()
	if err := d.ContextAttachments().AttachContext(ctx, configapi.ModuleContextAttachment{
		Account: acct, ID: kernel.NewULID(), Module: vpc.ID, Context: shared, Priority: 3, CreatedAt: at,
	}); err != nil {
		t.Fatal(err)
	}

	ref, err := owners.BySlug(ctx, acct, "terraform-aws-vpc")
	if err != nil || ref != (runsapi.ModuleRef{ID: vpc.ID, Space: access.team}) {
		t.Errorf("BySlug = %+v, %v", ref, err)
	}
	if _, err := owners.BySlug(ctx, acct, "terraform-aws-absent"); !errors.Is(err, runsapi.ErrNoModule) {
		t.Errorf("BySlug of no module = %v", err)
	}

	m, elements, err := owners.Request(ctx, acct, vpc.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := runsapi.Module{
		ID: vpc.ID, Slug: "terraform-aws-vpc", Name: "vpc", TerraformProvider: "aws", Provider: "GIT", Space: access.team,
		Labels: []string{"a", "b"}, Administrative: true, Repository: "terraform-aws-vpc", Branch: "main",
		TrackedCommit: runsapi.Commit{
			Hash: "c1", URL: "https://git.example/c1", Message: "Add a subnet", AuthorName: "Dev", AuthorLogin: &login, Timestamp: at,
		},
		ProjectRoot: "net", SparsePaths: []string{"net"}, WorkflowTool: module.DefaultWorkflowTool, RunnerImage: "runner:1",
	}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("Request = %+v, want %+v", m, want)
	}
	if !reflect.DeepEqual(src.resolved, []string{"c1"}) {
		t.Errorf("the repository resolved %v, want the tracked hash", src.resolved)
	}
	wantElements := []runsapi.ConfigElement{
		{Name: "TF_VAR_region", Checksum: "sum", Value: []byte("eu-west-1")},
		{Name: "config.json", FileMount: true, WriteOnly: true, FileMode: &mode},
	}
	if !reflect.DeepEqual(elements, wantElements) {
		t.Errorf("Request's elements = %+v, want %+v", elements, wantElements)
	}
	wantIn := []configapi.ContextPriority{{Context: shared, Priority: 3}}
	if len(env.in) != 1 || !reflect.DeepEqual(env.in[0].Contexts, wantIn) {
		t.Errorf("the environment resolved %+v, want the contexts %+v", env.in, wantIn)
	}

	if _, _, err := owners.Request(ctx, acct, kernel.NewULID()); !errors.Is(err, runsapi.ErrNoModule) {
		t.Errorf("Request of no module = %v", err)
	}
	errRead := errors.New("down")
	contexts.err = errRead
	if _, _, err := owners.Request(ctx, acct, vpc.ID); !errors.Is(err, errRead) {
		t.Errorf("Request whose contexts fail = %v", err)
	}
	contexts.err, env.err = nil, errRead
	if _, _, err := owners.Request(ctx, acct, vpc.ID); !errors.Is(err, errRead) {
		t.Errorf("Request whose environment fails = %v", err)
	}
	src.err = errRead
	if _, _, err := owners.Request(ctx, acct, vpc.ID); !errors.Is(err, errRead) {
		t.Errorf("Request whose repository fails = %v", err)
	}

	bare := New(Deps{DB: db, Spaces: access, Authz: access, Pools: anyPool{}})
	bare.BindSources(&trackedSources{head: "c1"})
	if _, _, err := bare.ModuleOwners().Request(ctx, acct, vpc.ID); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("Request with no configuration domain = %v", err)
	}
}

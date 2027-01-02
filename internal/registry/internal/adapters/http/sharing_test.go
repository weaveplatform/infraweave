package http_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	registryhttp "github.com/weaveplatform/infraweave/internal/registry/internal/adapters/http"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/consumer"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/sharing"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// sharedModules is one module of the caller's account and its shares,
// with a module of another account shared to the caller's, counting each
// call in f.
type sharedModules struct {
	port.Store

	own    port.Module
	shares []port.ModuleShare
	shared []port.SharedModule
	f      *faults
}

func (s *sharedModules) BySlug(_ context.Context, _ kernel.AccountID, slug string, _ port.Lock) (port.Module, error) {
	if err := s.f.call(); err != nil {
		return port.Module{}, err
	}
	if slug != s.own.Slug {
		return port.Module{}, port.ErrNotFound
	}
	return s.own, nil
}

func (s *sharedModules) ByID(context.Context, kernel.AccountID, kernel.ULID) (port.Module, error) {
	return s.own, s.f.call()
}

func (s *sharedModules) Search(context.Context, kernel.AccountID, search.Input, port.Scope) (search.Result[port.Module], error) {
	return search.Result[port.Module]{
		Edges: []search.Edge[port.Module]{{Cursor: s.own.Slug, Node: s.own}}, End: s.own.Slug,
	}, s.f.call()
}

func (s *sharedModules) Starred(context.Context, kernel.AccountID, kernel.ULID, port.Actor) (bool, error) {
	return false, s.f.call()
}

func (s *sharedModules) Suggest(context.Context, kernel.AccountID, search.SuggestionsInput, port.Scope) (search.Suggestions, error) {
	return search.Suggestions{Count: 1}, s.f.call()
}

func (s *sharedModules) ReplaceShares(_ context.Context, _ kernel.AccountID, _ kernel.ULID, shares []port.ModuleShare) error {
	s.shares = shares
	return s.f.call()
}

func (s *sharedModules) ReplaceAccountShares(ctx context.Context, acct kernel.AccountID, id kernel.ULID, shares []port.ModuleShare) error {
	return s.ReplaceShares(ctx, acct, id, shares)
}

func (s *sharedModules) ModuleShares(context.Context, kernel.AccountID, kernel.ULID) ([]port.ModuleShare, error) {
	return s.shares, s.f.call()
}

func (s *sharedModules) SharedWith(context.Context, kernel.AccountID) ([]port.SharedModule, error) {
	return s.shared, s.f.call()
}

func (s *sharedModules) SharedToSpace(context.Context, kernel.AccountID, kernel.ULID) (bool, error) {
	return false, s.f.call()
}

func (s *sharedModules) PurgeSharesTo(context.Context, kernel.AccountID, int) (bool, error) {
	return true, s.f.call()
}

// heldVersion is a version store in which every module has v, counting
// each call in f; an ID or number that is not v's is not found.
type heldVersion struct {
	version.Store

	v version.Version
	f *faults
}

func (s *heldVersion) byID(id kernel.ULID) (version.Version, error) {
	if err := s.f.call(); err != nil {
		return version.Version{}, err
	}
	if id != s.v.ID {
		return version.Version{}, version.ErrNotFound
	}
	return s.v, nil
}

func (s *heldVersion) Version(_ context.Context, _ kernel.AccountID, _, id kernel.ULID) (version.Version, error) {
	return s.byID(id)
}

func (s *heldVersion) FindVersion(_ context.Context, _ kernel.AccountID, _ kernel.ULID, _ *kernel.ULID, number string) (version.Version, error) {
	if number != s.v.Number.String() {
		return s.byID(kernel.ULID{})
	}
	return s.byID(s.v.ID)
}

func (s *heldVersion) CountVersions(context.Context, kernel.AccountID, kernel.ULID, version.State) (int, error) {
	return 1, s.f.call()
}

func (s *heldVersion) Versions(context.Context, kernel.AccountID, kernel.ULID, version.Page) ([]version.Version, error) {
	return []version.Version{s.v, s.v}, s.f.call()
}

func (s *heldVersion) AnnotateVersion(_ context.Context, _ kernel.AccountID, _, id kernel.ULID, _ *string) (version.Version, error) {
	return s.byID(id)
}

func (s *heldVersion) YankVersion(_ context.Context, _ kernel.AccountID, _, id kernel.ULID, _ time.Time, _ string, _ *string) (version.Version, error) {
	return s.byID(id)
}

func (s *heldVersion) DeleteVersion(_ context.Context, _ kernel.AccountID, _, id kernel.ULID) (version.Version, error) {
	return s.byID(id)
}

func (s *heldVersion) NewestVersion(context.Context, kernel.AccountID, kernel.ULID) (version.Version, error) {
	return s.v, s.f.call()
}

func (s *heldVersion) HighestActiveVersion(context.Context, kernel.AccountID, kernel.ULID) (version.Version, error) {
	return s.v, s.f.call()
}

func (s *heldVersion) TestRuns(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) ([]version.TestRun, error) {
	return []version.TestRun{{Run: kernel.NewULID()}}, s.f.call()
}

func (s *heldVersion) SearchVersions(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, search.Input) (search.Result[version.Version], error) {
	return search.Result[version.Version]{Edges: []search.Edge[version.Version]{{Cursor: "c", Node: s.v}}, End: "c"}, s.f.call()
}

func (s *heldVersion) SuggestVersions(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID, search.SuggestionsInput) (search.Suggestions, error) {
	return search.Suggestions{Count: 1}, s.f.call()
}

// sharingFixture is a server over the caller's module terraform-aws-vpc
// in the space team, the module terraform-aws-net another account shares
// to the caller's twice over, and one yanked version of each.
type sharingFixture struct {
	ctx     context.Context //nolint:containedctx // the caller every call of a test is made as
	srv     registryhttp.Server
	store   *sharedModules
	version version.Version
	svc     *module.Service
}

func newSharingFixture(t *testing.T, f *faults) *sharingFixture {
	t.Helper()
	p := kernel.Principal{
		Kind: kernel.PrincipalUser, ActorID: kernel.NewULID(), Login: "alice",
		AccountID: kernel.NewAccountID(), OrganizationID: kernel.OrganizationID{ULID: kernel.NewULID()},
		Source: "api", Identity: "admin",
	}
	access := &faultyAccess{top: kernel.NewULID(), team: kernel.NewULID(), f: f}
	accounts := &faultyAccounts{dev: kernel.NewAccountID(), org: p.OrganizationID, f: f}
	net := port.Module{
		Account: accounts.dev, ID: kernel.NewULID(), Slug: "terraform-aws-net", Name: "net",
		TerraformProvider: "aws", Space: kernel.NewULID(), Repository: "owner-only",
	}
	yanked := time.Now()
	out := &sharingFixture{
		ctx: kernel.WithPrincipal(t.Context(), p),
		store: &sharedModules{
			own: port.Module{Account: p.AccountID, ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "vpc", Space: access.team},
			f:   f,
		},
		version: version.Version{
			ID: kernel.NewULID(), Number: version.Number{Major: 1}, State: version.StateActive,
			YankedAt: &yanked, YankedBy: "bob", Metadata: &modulemetadata.Metadata{},
		},
	}
	for range 2 {
		out.store.shared = append(out.store.shared, port.SharedModule{Module: net, Share: port.ModuleShare{
			Account: net.Account, ID: kernel.NewULID(), Module: net.ID, TargetAccount: p.AccountID,
		}})
	}
	svc := module.New(module.Deps{Store: out.store, DB: db{}, Spaces: access, Authz: access, Pools: pools{}})
	out.svc = svc
	versions := version.New(version.Deps{Store: &heldVersion{v: out.version, f: f}, Modules: out.store, DB: db{}})
	share := sharing.New(sharing.Deps{
		Store: out.store, DB: db{}, Spaces: access, Authz: access, Accounts: accounts,
	})
	out.srv = registryhttp.New(svc, access, access, accounts, registryhttp.Attached{}, "registry.example.com").
		WithVersions(versions).
		WithSharing(share).
		WithConsumers(consumer.New(consumer.Deps{
			Store: consumerRows{m: out.store.own, v: out.version, f: f}, Rule: share, Authz: access,
			Stacks: stackRow{space: access.team, f: f},
		}))
	return out
}

// operations are the sharing, search and version handlers' calls as ctx
// on the module moduleID and its version versionID, by operation.
func (x *sharingFixture) operations(ctx context.Context, moduleID, versionID string) map[string]func() error {
	result := func(_ any, err error) error { return err }
	return map[string]func() error{
		"ModuleShare": func() error {
			return result(x.srv.ModuleShare(ctx, api.ModuleShareRequestObject{ModuleId: moduleID, Body: &api.ModuleShareInput{
				Spaces: []string{"team"}, Accounts: []string{"dev"},
			}}))
		},
		"SharedModulesV2": func() error {
			return result(x.srv.SharedModulesV2(ctx, api.SharedModulesV2RequestObject{}))
		},
		"SearchModules": func() error {
			return result(x.srv.SearchModules(ctx, api.SearchModulesRequestObject{
				Body: &api.SearchModulesRequest{ReturnModuleSharing: new(true)},
			}))
		},
		"SearchModulesSuggestions": func() error {
			return result(x.srv.SearchModulesSuggestions(ctx, api.SearchModulesSuggestionsRequestObject{
				Body: &api.SearchModulesSuggestionsRequest{ReturnModuleSharing: new(true)},
			}))
		},
		"ModuleVersion": func() error {
			return result(x.srv.ModuleVersion(ctx, api.ModuleVersionRequestObject{
				ModuleId: moduleID, Params: api.ModuleVersionParams{Id: versionID},
			}))
		},
		"ModuleVersionFind": func() error {
			term := versionID
			if versionID == x.version.ID.String() {
				term = "1.0.0"
			}
			return result(x.srv.ModuleVersionFind(ctx, api.ModuleVersionFindRequestObject{
				ModuleId: moduleID, Params: api.ModuleVersionFindParams{Term: term},
			}))
		},
		"ModuleVersions": func() error {
			return result(x.srv.ModuleVersions(ctx, api.ModuleVersionsRequestObject{
				ModuleId: moduleID, Params: api.ModuleVersionsParams{Limit: new(api.Limit(1)), IncludeFailed: new(true)},
			}))
		},
		"ModuleVersionsCount": func() error {
			return result(x.srv.ModuleVersionsCount(ctx, api.ModuleVersionsCountRequestObject{
				ModuleId: moduleID, Params: api.ModuleVersionsCountParams{State: new(api.VersionState(version.StateFailed))},
			}))
		},
		"ModuleSearchModuleVersions": func() error {
			return result(x.srv.ModuleSearchModuleVersions(ctx, api.ModuleSearchModuleVersionsRequestObject{ModuleId: moduleID}))
		},
		"ModuleSearchModuleVersionsSuggestions": func() error {
			return result(x.srv.ModuleSearchModuleVersionsSuggestions(ctx, api.ModuleSearchModuleVersionsSuggestionsRequestObject{ModuleId: moduleID}))
		},
		"VersionAnnotate": func() error {
			return result(x.srv.VersionAnnotate(ctx, api.VersionAnnotateRequestObject{
				ModuleId: moduleID, VersionId: versionID, Body: &api.VersionAnnotateRequest{Notes: new("n")},
			}))
		},
		"VersionYank": func() error {
			return result(x.srv.VersionYank(ctx, api.VersionYankRequestObject{
				ModuleId: moduleID, VersionId: versionID, Body: &api.VersionYankRequest{Note: new("bad")},
			}))
		},
		"VersionDelete": func() error {
			return result(x.srv.VersionDelete(ctx, api.VersionDeleteRequestObject{ModuleId: moduleID, VersionId: versionID}))
		},
	}
}

// versionless are the operations whose path names a module alone, and
// moduleless those that name none.
var (
	versionless = map[string]bool{
		"ModuleShare": true, "ModuleVersions": true, "ModuleVersionsCount": true,
		"ModuleSearchModuleVersions": true, "ModuleSearchModuleVersionsSuggestions": true,
	}
	moduleless = map[string]bool{"SharedModulesV2": true, "SearchModules": true, "SearchModulesSuggestions": true}
)

// TestUnitSharingAndVersionFailures checks that each sharing, module
// search and module version operation answers the failure of any call it
// makes of its stores or the access domain, as does the view of a module
// with shares and versions.
func TestUnitSharingAndVersionFailures(t *testing.T) {
	t.Parallel()
	operations := map[string]func(*testing.T, *faults) func() error{
		"ModuleVersionsUsed": func(t *testing.T, f *faults) func() error {
			x := newSharingFixture(t, f)
			p, _ := kernel.PrincipalFrom(x.ctx)
			return func() error {
				_, err := x.srv.StackVersions().ModuleVersionsUsed(x.ctx, p, []kernel.ULID{kernel.NewULID()})
				return err //nolint:wrapcheck // the handler's answer
			}
		},
		"Module": func(t *testing.T, f *faults) func() error {
			x := newSharingFixture(t, f)
			if err := x.operations(x.ctx, "terraform-aws-vpc", "")["ModuleShare"](); err != nil {
				t.Fatal(err)
			}
			return func() error {
				_, err := x.srv.Module(x.ctx, api.ModuleRequestObject{ModuleId: "terraform-aws-vpc"})
				return err //nolint:wrapcheck // the handler's answer
			}
		},
	}
	for name := range newSharingFixture(t, &faults{}).operations(t.Context(), "", "") {
		operations[name] = func(t *testing.T, f *faults) func() error {
			x := newSharingFixture(t, f)
			return x.operations(x.ctx, "terraform-aws-vpc", x.version.ID.String())[name]
		}
	}
	sweep(t, operations)
}

// TestUnitSharingAndVersionProblems checks that each of those operations
// answers 401 with no principal, and 404 for a module the account lacks,
// for a version the module lacks and for an ID that is no version's.
func TestUnitSharingAndVersionProblems(t *testing.T) {
	t.Parallel()
	x := newSharingFixture(t, &faults{})
	for name, call := range x.operations(t.Context(), "terraform-aws-vpc", x.version.ID.String()) {
		if got := status(call()); got != http.StatusUnauthorized {
			t.Errorf("%s with no principal answers %d, want 401", name, got)
		}
	}
	for name, call := range x.operations(x.ctx, "nosuch", x.version.ID.String()) {
		if got := status(call()); !moduleless[name] && got != http.StatusNotFound {
			t.Errorf("%s of a module the account lacks answers %d, want 404", name, got)
		}
	}
	for _, absent := range []string{kernel.NewULID().String(), "not-an-id"} {
		for name, call := range x.operations(x.ctx, "terraform-aws-vpc", absent) {
			if got := status(call()); !moduleless[name] && !versionless[name] && got != http.StatusNotFound {
				t.Errorf("%s of version %s answers %d, want 404", name, absent, got)
			}
		}
	}
}

// TestUnitSharedModulesPages checks that the shares a caller consumes
// come one page at a time, each once, that a cursor of another list or
// position is refused, and that a consumer reads which version is
// yanked and by whom but none of the owner's settings, its repository's
// tags among them.
func TestUnitSharedModulesPages(t *testing.T) {
	t.Parallel()
	x := newSharingFixture(t, &faults{})
	seen := map[string]bool{}
	var cursor *string
	for range x.store.shared {
		res, err := x.srv.SharedModulesV2(x.ctx, api.SharedModulesV2RequestObject{
			Params: api.SharedModulesV2Params{Limit: new(api.Limit(1)), Cursor: cursor},
		})
		if err != nil {
			t.Fatal(err)
		}
		body := res.(api.SharedModulesV2200JSONResponse).Body
		if len(body.Items) != 1 {
			t.Fatalf("a page of one holds %d shares", len(body.Items))
		}
		seen[body.Items[0].Id] = true
		cursor = body.NextCursor
	}
	if len(seen) != len(x.store.shared) || cursor != nil {
		t.Errorf("the pages hold %d shares and end at %v, want %d and no cursor", len(seen), cursor, len(x.store.shared))
	}
	if _, err := x.srv.SharedModulesV2(x.ctx, api.SharedModulesV2RequestObject{
		Params: api.SharedModulesV2Params{Cursor: new("not-a-cursor")},
	}); status(err) != http.StatusBadRequest {
		t.Errorf("a cursor that is none = %v, want 400", err)
	}

	tags := &repositoryTags{}
	x.svc.BindRepositoryTags(tags)
	res, err := x.srv.SearchModules(x.ctx, api.SearchModulesRequestObject{
		Body: &api.SearchModulesRequest{ReturnModuleSharing: new(true)},
	})
	if err != nil {
		t.Fatal(err)
	}
	edges := res.(api.SearchModules200JSONResponse).Body.Edges
	if len(edges) != 2 {
		t.Fatalf("the search answers %d edges, want the caller's module and the shared one once", len(edges))
	}
	node := edges[1].Node
	if node.Id != "terraform-aws-net" || node.Repository != "" || node.Current == nil || !node.Current.Yanked ||
		node.Current.YankedBy == nil || *node.Current.YankedBy != "bob" {
		t.Errorf("the shared module reads %+v, want its yanked version and no repository", node)
	}
	if len(edges[0].Node.RepositoryTags) == 0 || node.RepositoryTags == nil || len(node.RepositoryTags) != 0 || len(tags.sources) != 1 {
		t.Errorf("the caller's own tags = %v, the shared module's = %v, asked of %v", edges[0].Node.RepositoryTags, node.RepositoryTags, tags.sources)
	}
}

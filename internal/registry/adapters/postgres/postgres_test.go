package postgres_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/postgres"
	"github.com/weaveplatform/infraweave/internal/registry/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/core/testcase"
	"github.com/weaveplatform/infraweave/internal/registry/core/version"
)

// TestMain migrates the registry stream alone: no registry table
// references another domain's.
func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, postgres.Stream())) }

var errSeal = errors.New("no key")

// keys seals a value as itself, or fails to seal or to open one with
// errSeal when sealFails or openFails is set.
type keys struct{ sealFails, openFails bool }

func (k keys) SealColumn(_ context.Context, _ crypt.Column, _ []string, plaintext []byte) ([]byte, error) {
	if k.sealFails {
		return nil, errSeal
	}
	return plaintext, nil
}

func (k keys) OpenColumn(_ context.Context, _ crypt.Column, _ []string, sealed []byte) (crypt.Value, error) {
	if k.openFails {
		return crypt.Value{}, errSeal
	}
	return crypt.NewValue(sealed), nil
}

// unreachable is a pool of a PostgreSQL no one listens for: every query
// fails to connect, as one does while the database is down.
func unreachable(t *testing.T) *pgxpool.Pool {
	t.Helper()
	db, err := pgxpool.New(t.Context(), "postgres://infraweave@127.0.0.1:1/infraweave?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// TestUnitStoreUnavailable calls every read and write of the store while
// PostgreSQL cannot be reached: each answers kernel.ErrUnavailable, which
// the API answers 503 with a Retry-After, rather than a missing module or
// attachment the caller would act on.
func TestUnitStoreUnavailable(t *testing.T) {
	t.Parallel()
	s := postgres.New(unreachable(t), keys{})
	acct := kernel.NewAccountID()
	id := kernel.NewULID()
	ids := []kernel.ULID{id}
	value := crypt.NewValue([]byte("v"))
	result := func(_ any, err error) error { return err }
	found := func(_ any, _ bool, err error) error { return err }
	for name, call := range map[string]func(ctx context.Context) error{
		"Create": func(ctx context.Context) error {
			return s.Create(ctx, port.Module{Account: acct, ID: id, Slug: "terraform-aws-vpc"})
		},
		"BySlug":       func(ctx context.Context) error { return result(s.BySlug(ctx, acct, "terraform-aws-vpc", port.Update)) },
		"ByID":         func(ctx context.Context) error { return result(s.ByID(ctx, acct, id)) },
		"Write":        func(ctx context.Context) error { return s.Write(ctx, port.Module{Account: acct, ID: id}) },
		"Delete":       func(ctx context.Context) error { return s.Delete(ctx, acct, id) },
		"ByPool":       func(ctx context.Context) error { return result(s.ByPool(ctx, acct, id)) },
		"InSpace":      func(ctx context.Context) error { return result(s.InSpace(ctx, acct, id)) },
		"Pooled":       func(ctx context.Context) error { return result(s.Pooled(ctx, acct, ids)) },
		"PoolIDs":      func(ctx context.Context) error { return result(s.PoolIDs(ctx, acct)) },
		"Purge":        func(ctx context.Context) error { return result(s.Purge(ctx, acct, 10)) },
		"HandAttached": func(ctx context.Context) error { return result(s.HandAttached(ctx, acct, true)) },
		"InSpaces":     func(ctx context.Context) error { return result(s.InSpaces(ctx, acct, ids)) },
		"Search":       func(ctx context.Context) error { return result(s.Search(ctx, acct, search.Input{}, port.Scope{})) },
		"Suggest": func(ctx context.Context) error {
			return result(s.Suggest(ctx, acct, search.SuggestionsInput{}, port.Scope{}))
		},
		"ContextDeleted": func(ctx context.Context) error { return s.ContextDeleted(ctx, acct, id) },
		"TestCases":      func(ctx context.Context) error { return result(s.TestCases(ctx, acct, id, id)) },
		"AddTestRun": func(ctx context.Context) error {
			return s.AddTestRun(ctx, version.TestRun{Account: acct, Module: id, Version: id, Run: id})
		},
		"TestRuns":    func(ctx context.Context) error { return result(s.TestRuns(ctx, acct, id, id)) },
		"TestRunOf":   func(ctx context.Context) error { return result(s.TestRunOf(ctx, acct, id)) },
		"LockVersion": func(ctx context.Context) error { return result(s.LockVersion(ctx, acct, id, id)) },
		"LockParsedVersion": func(ctx context.Context) error {
			return result(s.LockParsedVersion(ctx, acct, id, id))
		},
		"SetParseFailed": func(ctx context.Context) error { return s.SetParseFailed(ctx, acct, id, id) },
		"VersionsOf":     func(ctx context.Context) error { return result(s.VersionsOf(ctx, acct, ids)) },
		"CommitTestRuns": func(ctx context.Context) error { return result(s.CommitTestRuns(ctx, acct, ids, "head")) },
		"AddWorkspace": func(ctx context.Context) error {
			return s.AddWorkspace(ctx, version.Workspace{Account: acct, Module: id, ID: id})
		},
		"Workspace":     func(ctx context.Context) error { return result(s.Workspace(ctx, acct, id, id)) },
		"LockWorkspace": func(ctx context.Context) error { return result(s.LockWorkspace(ctx, acct, id, id)) },
		"AddChange": func(ctx context.Context) error {
			return result(s.AddChange(ctx, version.Change{Account: acct, Module: id, ID: id}))
		},
		"Change":            func(ctx context.Context) error { return result(s.Change(ctx, acct, id, id)) },
		"LockChange":        func(ctx context.Context) error { return result(s.LockChange(ctx, acct, id, id)) },
		"ChangeTestRuns":    func(ctx context.Context) error { return result(s.ChangeTestRuns(ctx, acct, id, id)) },
		"WorkspaceTestRuns": func(ctx context.Context) error { return result(s.WorkspaceTestRuns(ctx, acct, id, id)) },
		"SetTrackedCommit":  func(ctx context.Context) error { return s.SetTrackedCommit(ctx, acct, id, "head") },
		"DetachVCS":         func(ctx context.Context) error { return s.DetachVCS(ctx, acct, id) },
		"UsersOf":           func(ctx context.Context) error { return result(s.UsersOf(ctx, acct, id, nil)) },
		"ByRepository": func(ctx context.Context) error {
			return result(s.ByRepository(ctx, acct, id, nil, "acme", "terraform-aws-vpc"))
		},
		"SetStar": func(ctx context.Context) error { return s.SetStar(ctx, acct, id, port.Actor{}, true) },
		"Starred": func(ctx context.Context) error { return result(s.Starred(ctx, acct, id, port.Actor{})) },
		"OfPools": func(ctx context.Context) error { return result(s.OfPools(ctx, acct, ids)) },
		"SetTestPassed": func(ctx context.Context) error {
			return result(s.SetTestPassed(ctx, acct, id, true))
		},
		"CreateVersion with test cases": func(ctx context.Context) error {
			return s.CreateVersion(ctx, version.Version{
				Account: acct, Module: id, ID: id, State: version.StatePending,
				Tests: []testcase.Case{{Name: "plain"}},
			})
		},
		"CreateVersion": func(ctx context.Context) error {
			return s.CreateVersion(ctx, version.Version{Account: acct, Module: id, ID: id, State: version.StatePending})
		},
		"Version": func(ctx context.Context) error { return result(s.Version(ctx, acct, id, id)) },
		"Versions": func(ctx context.Context) error {
			_, err := s.Versions(ctx, acct, id, version.Page{Limit: 1})
			return err
		},
		"HeldVersions": func(ctx context.Context) error { return result(s.HeldVersions(ctx, acct, id)) },
		"HighestActiveBefore": func(ctx context.Context) error {
			_, err := s.HighestActiveBefore(ctx, acct, id, id)
			return err
		},
		"SetVersionState": func(ctx context.Context) error {
			_, err := s.SetVersionState(ctx, acct, id, id, version.StateActive)
			return err
		},
		"SetArchive": func(ctx context.Context) error { return s.SetArchive(ctx, acct, id, id, "k", "s", 1) },
		"SetMetadata": func(ctx context.Context) error {
			return s.SetMetadata(ctx, acct, id, id, modulemetadata.Metadata{})
		},
		"FindVersion":   func(ctx context.Context) error { return result(s.FindVersion(ctx, acct, id, &id, "0.1.0")) },
		"CountVersions": func(ctx context.Context) error { return result(s.CountVersions(ctx, acct, id, version.StateActive)) },
		"AnnotateVersion": func(ctx context.Context) error {
			return result(s.AnnotateVersion(ctx, acct, id, id, nil))
		},
		"YankVersion": func(ctx context.Context) error {
			return result(s.YankVersion(ctx, acct, id, id, time.Now(), "someone", nil))
		},
		"DeleteVersion":        func(ctx context.Context) error { return result(s.DeleteVersion(ctx, acct, id, id)) },
		"ArchiveKeys":          func(ctx context.Context) error { return result(s.ArchiveKeys(ctx, acct, id)) },
		"NewestVersion":        func(ctx context.Context) error { return result(s.NewestVersion(ctx, acct, id)) },
		"HighestActiveVersion": func(ctx context.Context) error { return result(s.HighestActiveVersion(ctx, acct, id)) },
		"SearchVersions": func(ctx context.Context) error {
			return result(s.SearchVersions(ctx, acct, id, id, search.Input{}))
		},
		"SuggestVersions": func(ctx context.Context) error {
			return result(s.SuggestVersions(ctx, acct, id, id, search.SuggestionsInput{}))
		},
		"AttachContext": func(ctx context.Context) error {
			return s.AttachContext(ctx, configapi.ModuleContextAttachment{Account: acct, ID: id, Module: id, Context: id})
		},
		"DetachContext":      func(ctx context.Context) error { return found(s.DetachContext(ctx, acct, id)) },
		"ContextAttachment":  func(ctx context.Context) error { return found(s.ContextAttachment(ctx, acct, id)) },
		"ContextAttachments": func(ctx context.Context) error { return result(s.ContextAttachments(ctx, acct, id)) },
		"ModuleContexts":     func(ctx context.Context) error { return result(s.ModuleContexts(ctx, acct, id)) },
		"AttachPolicy": func(ctx context.Context) error {
			return s.AttachPolicy(ctx, policyapi.ModulePolicyAttachment{Account: acct, ID: id, Module: id, Policy: id})
		},
		"DetachPolicy":      func(ctx context.Context) error { return found(s.DetachPolicy(ctx, acct, id)) },
		"PolicyAttachment":  func(ctx context.Context) error { return found(s.PolicyAttachment(ctx, acct, id)) },
		"PolicyAttachments": func(ctx context.Context) error { return result(s.PolicyAttachments(ctx, acct, id)) },
		"ModulePolicies":    func(ctx context.Context) error { return result(s.ModulePolicies(ctx, acct, id)) },
		"PolicyDeleted":     func(ctx context.Context) error { return s.PolicyDeleted(ctx, acct, id) },
		"SetElement": func(ctx context.Context) error {
			return s.SetElement(ctx, acct, id, configapi.Element{Name: "A", Value: value})
		},
		"SetElement keeping its value": func(ctx context.Context) error {
			return s.SetElement(ctx, acct, id, configapi.Element{Name: "A"})
		},
		"DeleteElement": func(ctx context.Context) error { return result(s.DeleteElement(ctx, acct, id, "A")) },
		"Element":       func(ctx context.Context) error { return found(s.Element(ctx, acct, id, "A")) },
		"Elements":      func(ctx context.Context) error { return result(s.Elements(ctx, acct, id)) },
		"CreateKey": func(ctx context.Context) error {
			return s.CreateKey(ctx, port.GPGKey{Account: acct, ID: id, KeyID: "B50361E549F7E95C"})
		},
		"Key": func(ctx context.Context) error { return result(s.Key(ctx, acct, "B50361E549F7E95C", port.Update)) },
		"Resolve": func(ctx context.Context) error {
			return result(s.Resolve(ctx, acct, "B50361E549F7E95C"))
		},
		"WriteKey":  func(ctx context.Context) error { return s.WriteKey(ctx, port.GPGKey{Account: acct, ID: id}, 1) },
		"Keys":      func(ctx context.Context) error { return result(s.Keys(ctx, acct, port.KeyPosition{}, 10)) },
		"PurgeKeys": func(ctx context.Context) error { return result(s.PurgeKeys(ctx, acct, 10)) },
		"CreateProvider": func(ctx context.Context) error {
			return s.CreateProvider(ctx, port.Provider{Account: acct, Type: "widgets"})
		},
		"Provider": func(ctx context.Context) error { return result(s.Provider(ctx, acct, "widgets", port.NoLock)) },
		"WriteProvider": func(ctx context.Context) error {
			return s.WriteProvider(ctx, port.Provider{Account: acct, Type: "widgets"}, 1)
		},
		"DeleteProvider": func(ctx context.Context) error { return s.DeleteProvider(ctx, acct, "widgets", 1) },
		"ListProviders":  func(ctx context.Context) error { return result(s.ListProviders(ctx, acct)) },
		"PurgeProviders": func(ctx context.Context) error { return result(s.PurgeProviders(ctx, acct, 10)) },
	} {
		if err := call(t.Context()); !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("%s = %v, want kernel.ErrUnavailable", name, err)
		}
	}
}

// fixture is a store on a migrated database with one module of its
// own account.
type fixture struct {
	db     *pgxpool.Pool
	acct   kernel.AccountID
	module kernel.ULID
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	db, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	f := fixture{db: db, acct: kernel.NewAccountID(), module: kernel.NewULID()}
	now := time.Now()
	if err := postgres.New(db, keys{}).Create(t.Context(), port.Module{
		Account: f.acct, ID: f.module, Slug: "terraform-aws-vpc", Name: "vpc", TerraformProvider: "aws",
		Space: f.acct.ULID, Provider: "GIT", Repository: "terraform-aws-vpc", Branch: "main",
		Labels: []string{}, WorkflowTool: "TERRAFORM_FOSS", Version: 1, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestAccModuleElementKeepsItsValue checks that an element written
// without a value keeps the value it has and takes every other field,
// that a delete reports whether the element was there, and that the
// elements read back by name.
func TestAccModuleElementKeepsItsValue(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	s := postgres.New(f.db, keys{})
	mode := "0600"
	if err := s.SetElement(ctx, f.acct, f.module, configapi.Element{
		Name: "B", Value: crypt.NewValue([]byte("secret")), Checksum: "c1", Description: "first",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetElement(ctx, f.acct, f.module, configapi.Element{
		Name: "A", Value: crypt.NewValue([]byte("plain")), Checksum: "c0",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetElement(ctx, f.acct, f.module, configapi.Element{
		Name: "B", FileMount: true, WriteOnly: true, FileMode: &mode, Checksum: "c1", Description: "second",
	}); err != nil {
		t.Fatal(err)
	}
	e, ok, err := s.Element(ctx, f.acct, f.module, "B")
	if err != nil || !ok || string(e.Value.Reveal()) != "secret" || e.Description != "second" ||
		!e.FileMount || !e.WriteOnly || e.FileMode == nil || *e.FileMode != mode {
		t.Errorf("Element(B) = %+v, %t, %v; want the value kept and the rest written", e, ok, err)
	}
	all, err := s.Elements(ctx, f.acct, f.module)
	if err != nil || len(all) != 2 || all[0].Name != "A" || all[1].Name != "B" {
		t.Errorf("Elements = %+v, %v; want A then B", all, err)
	}
	if deleted, err := s.DeleteElement(ctx, f.acct, f.module, "A"); err != nil || !deleted {
		t.Errorf("DeleteElement(A) = %t, %v; want true", deleted, err)
	}
	if deleted, err := s.DeleteElement(ctx, f.acct, f.module, "A"); err != nil || deleted {
		t.Errorf("DeleteElement(A) again = %t, %v; want false", deleted, err)
	}
	if _, ok, err := s.Element(ctx, f.acct, f.module, "A"); err != nil || ok {
		t.Errorf("Element(A) after its delete = %t, %v; want none", ok, err)
	}
}

// TestAccModuleElementSealFails checks that an element whose value
// cannot be sealed is not written, and that an element whose value
// cannot be opened fails its read rather than answering no value.
func TestAccModuleElementSealFails(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	err := postgres.New(f.db, keys{sealFails: true}).SetElement(ctx, f.acct, f.module,
		configapi.Element{Name: "A", Value: crypt.NewValue([]byte("v"))})
	if !errors.Is(err, errSeal) {
		t.Errorf("SetElement without a key = %v", err)
	}
	s := postgres.New(f.db, keys{})
	if _, ok, err := s.Element(ctx, f.acct, f.module, "A"); err != nil || ok {
		t.Errorf("Element(A) after a failed seal = %t, %v; want none", ok, err)
	}
	if err := s.SetElement(ctx, f.acct, f.module, configapi.Element{Name: "A", Value: crypt.NewValue([]byte("v"))}); err != nil {
		t.Fatal(err)
	}
	closed := postgres.New(f.db, keys{openFails: true})
	if _, _, err := closed.Element(ctx, f.acct, f.module, "A"); !errors.Is(err, errSeal) {
		t.Errorf("Element without a key = %v", err)
	}
	if _, err := closed.Elements(ctx, f.acct, f.module); !errors.Is(err, errSeal) {
		t.Errorf("Elements without a key = %v", err)
	}
}

// TestAccAttachmentAbsent checks that a context or policy attachment the
// account lacks is reported missing by a read and by a detach, which the
// API answers 404.
func TestAccAttachmentAbsent(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	s := postgres.New(f.db, keys{})
	id := kernel.NewULID()
	if err := s.AttachContext(ctx, configapi.ModuleContextAttachment{
		Account: f.acct, ID: id, Module: f.module, Context: kernel.NewULID(), CreatedAt: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	other := kernel.NewAccountID()
	for name, call := range map[string]func() (bool, error){
		"ContextAttachment": func() (bool, error) { _, ok, err := s.ContextAttachment(ctx, other, id); return ok, err },
		"DetachContext":     func() (bool, error) { _, ok, err := s.DetachContext(ctx, other, id); return ok, err },
		"PolicyAttachment":  func() (bool, error) { _, ok, err := s.PolicyAttachment(ctx, f.acct, id); return ok, err },
		"DetachPolicy":      func() (bool, error) { _, ok, err := s.DetachPolicy(ctx, f.acct, id); return ok, err },
	} {
		if ok, err := call(); err != nil || ok {
			t.Errorf("%s of an attachment the account lacks = %t, %v; want none", name, ok, err)
		}
	}
	if a, ok, err := s.DetachContext(ctx, f.acct, id); err != nil || !ok || a.Module != f.module {
		t.Errorf("DetachContext of the account's own = %+v, %t, %v", a, ok, err)
	}
}

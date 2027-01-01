package assembly

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// sources is a module's repository of one commit, head, whose tree is
// files, or the error resolveErr or treeErr answers in its place; trees
// counts the fetches of the tree.
type sources struct {
	registryapi.ModuleSources

	mu         sync.Mutex
	files      fstest.MapFS
	resolveErr error
	treeErr    error
	trees      int
	// onTree runs as the tree is fetched, before the archive is stored.
	onTree func()
}

const head = "0123456789abcdef0123456789abcdef01234567"

func (s *sources) Resolve(_ context.Context, _ kernel.AccountID, _ kernel.ULID, ref string) (registryapi.Commit, error) {
	if s.resolveErr != nil {
		return registryapi.Commit{}, s.resolveErr
	}
	hash := head
	if len(ref) == len(head) {
		// A full hash names a commit whose tree is the head's.
		hash = ref
	}
	return registryapi.Commit{Hash: hash, URL: "https://git.example/commit/" + hash, Timestamp: time.Now()}, nil
}

func (s *sources) File(_ context.Context, _ kernel.AccountID, _ kernel.ULID, _, path string) ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[path]
	if !ok {
		return nil, false, nil
	}
	return f.Data, true, nil
}

func (s *sources) Tree(_ context.Context, _ kernel.AccountID, _ kernel.ULID, _, root string, limit int64) (registryapi.Tree, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trees++
	if s.onTree != nil {
		s.onTree()
	}
	if s.treeErr != nil {
		return nil, s.treeErr
	}
	var size int64
	for _, f := range s.files {
		size += int64(len(f.Data))
	}
	if size > limit {
		return nil, registryapi.ErrTooLarge
	}
	sub, err := fs.Sub(s.files, root)
	if err != nil {
		return nil, err //nolint:wrapcheck // a fixture's root
	}
	return tree{FS: sub, files: s.files, root: root}, nil
}

// tree is a fixture's tree under root, whose symbolic links ReadLink and
// Lstat read.
type tree struct {
	fs.FS
	files fstest.MapFS
	root  string
}

func (t tree) full(name string) string {
	if t.root == "" {
		return name
	}
	return t.root + "/" + name
}

func (t tree) ReadLink(name string) (string, error) {
	f, ok := t.files[t.full(name)]
	if !ok || f.Mode&fs.ModeSymlink == 0 {
		return "", &fs.PathError{Op: "readlink", Path: name, Err: fs.ErrInvalid}
	}
	return string(f.Data), nil
}

func (t tree) Lstat(name string) (fs.FileInfo, error) { return fs.Stat(t.FS, name) }

func (tree) Close() error { return nil }

// versionHarness is a registry domain on a migrated database with one
// module, terraform-aws-vpc, whose project root is root.
type versionHarness struct {
	d      *Domain
	src    *sources
	acct   kernel.AccountID
	module kernel.ULID
}

func newVersionHarness(t *testing.T, root string, files fstest.MapFS) versionHarness {
	t.Helper()
	db, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	access := oneSpace{team: kernel.NewULID()}
	d := New(Deps{DB: db, Spaces: access, Authz: access, Pools: anyPool{}})
	acct := kernel.AccountID{ULID: kernel.NewULID()}
	settings := module.Settings{Branch: "main", Space: "team"}
	if root != "" {
		settings.ProjectRoot = &root
	}
	m, err := d.svc.Create(t.Context(), kernel.Principal{AccountID: acct, Source: "api", Identity: "admin"}, module.CreateInput{
		Provider: "GIT", Repository: "terraform-aws-vpc", Settings: settings,
	})
	if err != nil {
		t.Fatal(err)
	}
	src := &sources{files: files}
	d.BindSources(src)
	return versionHarness{d: d, src: src, acct: acct, module: m.ID}
}

// TestAccCreateVersionWithoutAnIntegration checks that a release of a
// module whose integration is gone is refused with ErrNoIntegration and
// records no version.
func TestAccCreateVersionWithoutAnIntegration(t *testing.T) {
	h := newVersionHarness(t, "", fstest.MapFS{"main.tf": {Data: []byte("terraform {}")}})
	h.src.resolveErr = fmt.Errorf("vcs: %w", registryapi.ErrNoIntegration)
	_, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{
		Account: h.acct, Module: h.module, Number: "0.1.0",
	})
	if !errors.Is(err, registryapi.ErrNoIntegration) {
		t.Errorf("CreateVersion = %v, want ErrNoIntegration", err)
	}
	vs, _, err := h.d.ver.Versions(t.Context(), h.acct, h.module, version.Page{IncludeFailed: true, Limit: 10})
	if err != nil || len(vs) != 0 {
		t.Errorf("Versions = %v, %v; want none", vs, err)
	}
}

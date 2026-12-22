package version

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// Deps are what the service is constructed over: the version store, the
// module store, which names a version's module, the database a release's
// transaction begins on, and the clock, time.Now when nil.
type Deps struct {
	Store   Store
	Modules port.Store
	DB      tx.Beginner
	Now     func() time.Time
	// Objects and Jobs store a version's archive and run the job that
	// builds it; a release is refused as unavailable while either is nil.
	Objects Objects
	Jobs    Jobs
	// MaxArchive is the largest archive, and fetched tree, of a version.
	MaxArchive int64
}

// Service is the registry's module version logic.
type Service struct {
	store   Store
	modules port.Store
	db      tx.Beginner
	now     func() time.Time

	objects    Objects
	jobs       Jobs
	maxArchive int64

	mu sync.RWMutex
	// sources reads a module's repository; nil until BindSources.
	sources registryapi.ModuleSources
}

// New returns the service over d.
func New(d Deps) *Service {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		store: d.Store, modules: d.Modules, db: d.DB, now: now,
		objects: d.Objects, jobs: d.Jobs, maxArchive: d.MaxArchive,
	}
}

// BindSources binds the reads of a module's repository a release
// resolves its commit with.
func (s *Service) BindSources(m registryapi.ModuleSources) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sources = m
}

func (s *Service) source() (registryapi.ModuleSources, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.sources == nil {
		return nil, fmt.Errorf("%w: no module source is bound", kernel.ErrUnavailable)
	}
	return s.sources, nil
}

// DefaultNumber is a release's number when its caller gives none and the
// module's configuration file names none.
//
// ref: Spacelift as observed, 2026-12-19; decision 0014 § "Module versions"
const DefaultNumber = "0.1.0"

// fileNumber is the module_version of m's configuration file at commit,
// read under m's project root, or DefaultNumber when the file is absent
// or names none. A file that cannot be read is a *kernel.Invalid in
// Spacelift's words, so no version is recorded.
//
// ref: Spacelift as observed, 2026-12-19 and 2026-12-20
func (s *Service) fileNumber(ctx context.Context, src registryapi.ModuleSources, m port.Module, commit string) (string, error) {
	root := ""
	if m.ProjectRoot != nil {
		root = *m.ProjectRoot
	}
	data, ok, err := src.File(ctx, m.Account, m.ID, commit, path.Join(root, runsapi.RuntimeFilePath))
	if err != nil {
		return "", err //nolint:wrapcheck // the vcs domain names the read
	}
	if !ok {
		return DefaultNumber, nil
	}
	f, err := testcase.ParseFile(data)
	if ve, isVersion := errors.AsType[*testcase.VersionError](err); isVersion {
		return "", &kernel.Invalid{Detail: fmt.Sprintf(
			"'%s' is not a valid module config version in %s module. Valid versions are 1 or 2.", ve.Version, m.Slug)}
	} else if err != nil {
		return "", &kernel.Invalid{Detail: err.Error()}
	}
	if f.ModuleVersion == "" {
		return DefaultNumber, nil
	}
	if _, err := Parse(f.ModuleVersion); err != nil {
		return "", &kernel.Invalid{Detail: err.Error()}
	}
	return f.ModuleVersion, nil
}

// Version reads acct's module's version id; ErrNotFound when the module
// lacks it.
func (s *Service) Version(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (Version, error) {
	return s.store.Version(ctx, acct, module, id) //nolint:wrapcheck // the store names the read
}

// Versions reads a page of acct's module's versions, highest number
// first, and whether another page follows it.
func (s *Service) Versions(ctx context.Context, acct kernel.AccountID, module kernel.ULID, p Page) ([]Version, bool, error) {
	limit := p.Limit
	p.Limit++
	out, err := s.store.Versions(ctx, acct, module, p)
	if err != nil {
		return nil, false, err //nolint:wrapcheck // the store names the read
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// CreateVersion releases a PENDING version of nv's module at nv's commit,
// the tracked branch's head when nv names none.
func (s *Service) CreateVersion(ctx context.Context, nv registryapi.NewVersion) (Version, error) {
	m, err := s.modules.ByID(ctx, nv.Account, nv.Module)
	if err != nil {
		return Version{}, err //nolint:wrapcheck // the store names the read
	}
	src, err := s.source()
	if err != nil {
		return Version{}, err
	}
	ref := nv.CommitSHA
	if ref == "" {
		ref = m.Branch
	}
	commit, err := src.Resolve(ctx, nv.Account, m.ID, ref)
	if errors.Is(err, registryapi.ErrRefNotFound) {
		return Version{}, invalidAt("/commitSha", kernel.ReasonNotFound,
			fmt.Sprintf("could not get the commit by SHA: commit %q was not found", ref))
	} else if err != nil {
		return Version{}, err //nolint:wrapcheck // the vcs domain names the read
	}
	number := nv.Number
	if number == "" {
		if number, err = s.fileNumber(ctx, src, m, commit.Hash); err != nil {
			return Version{}, err
		}
	}
	n, err := Parse(number)
	if err != nil {
		return Version{}, invalidAt("/version", kernel.ReasonFormat, err.Error())
	}
	v := Version{
		Account: nv.Account, Module: m.ID, ID: kernel.NewULID(), Number: n, State: StatePending,
		Commit: commit, TriggeredBy: nv.TriggeredBy, CreatedAt: s.now(),
	}
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		held, err := s.store.HeldVersions(ctx, v.Account, v.Module)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if err := Free(held, n); err != nil {
			return err
		}
		if err := s.store.CreateVersion(ctx, v); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.enqueueArchive(ctx, v)
	})
	if _, ok := errors.AsType[*InUseError](err); ok {
		// Spacelift names the commit the refused request resolved to, not
		// the holder's.
		return Version{}, invalidAt("/version", kernel.ReasonRule, fmt.Sprintf(
			"version %q already exists for %s (commit: %s)", n.String(), m.Name, short(commit.Hash)))
	}
	return v, err //nolint:wrapcheck // each step in the transaction names itself
}

// short is the first seven characters of a commit hash.
func short(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

// invalidAt is a refusal of the request's field pointer, whose message
// is also the problem's detail.
func invalidAt(pointer, reason, message string) *kernel.Invalid {
	return &kernel.Invalid{
		Detail: message,
		Errors: []kernel.FieldError{{Pointer: pointer, Reason: reason, Message: message}},
	}
}

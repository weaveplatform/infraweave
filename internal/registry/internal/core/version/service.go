package version

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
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
	// Outcomes hears of each version that leaves PENDING, which none can
	// while it is nil.
	Outcomes Outcomes
	// MaxArchive is the largest archive, and fetched tree, of a version.
	MaxArchive int64
	// Uploads holds the local workspaces a module's proposal tests; a
	// proposal is refused as unavailable while it is nil.
	Uploads Uploads
	// Fetch fetches a pushed version's tarball within FetchTimeout,
	// DefaultFetchTimeout when it is 0; a push is refused as unavailable
	// while it is nil.
	Fetch        *http.Client
	FetchTimeout time.Duration
}

// Service is the registry's module version logic.
type Service struct {
	store   Store
	modules port.Store
	db      tx.Beginner
	now     func() time.Time

	objects      Objects
	uploads      Uploads
	fetch        *http.Client
	fetchTimeout time.Duration
	jobs         Jobs
	outcomes     Outcomes
	maxArchive   int64

	mu sync.RWMutex
	// sources reads a module's repository; nil until BindSources.
	sources registryapi.ModuleSources
	// testRuns creates a version's test runs; unset until BindTestRuns.
	testRuns TestRunDeps
}

// New returns the service over d.
func New(d Deps) *Service {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	timeout := d.FetchTimeout
	if timeout == 0 {
		timeout = DefaultFetchTimeout
	}
	return &Service{
		store: d.Store, modules: d.Modules, db: d.DB, now: now,
		objects: d.Objects, uploads: d.Uploads, jobs: d.Jobs, outcomes: d.Outcomes, maxArchive: d.MaxArchive,
		fetch: d.Fetch, fetchTimeout: timeout,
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

// readFile reads m's configuration file at commit, under m's project
// root: its number, DefaultNumber when the file is absent or names none,
// and its test cases. A file that cannot be read is a *kernel.Invalid in
// Spacelift's words, so no version is recorded; when the caller names
// the number, numbered, only refused test cases refuse the release.
//
// ref: Spacelift as observed, 2026-12-19 and 2026-12-20
func (s *Service) readFile(ctx context.Context, src registryapi.ModuleSources, m port.Module, commit string, numbered bool) (string, []testcase.Case, error) {
	root := ""
	if m.ProjectRoot != nil {
		root = *m.ProjectRoot
	}
	data, ok, err := src.File(ctx, m.Account, m.ID, commit, path.Join(root, runsapi.RuntimeFilePath))
	if err != nil {
		return "", nil, err //nolint:wrapcheck // the vcs domain names the read
	}
	if !ok {
		return DefaultNumber, nil, nil
	}
	f, err := testcase.ParseFile(data)
	if te, isTests := errors.AsType[*testcase.TestsError](err); isTests {
		return "", nil, &kernel.Invalid{Detail: te.Error()}
	} else if numbered && err != nil {
		return "", nil, nil
	} else if ve, isVersion := errors.AsType[*testcase.VersionError](err); isVersion {
		return "", nil, &kernel.Invalid{Detail: fmt.Sprintf(
			"'%s' is not a valid module config version in %s module. Valid versions are 1 or 2.", ve.Version, m.Slug)}
	} else if err != nil {
		return "", nil, &kernel.Invalid{Detail: err.Error()}
	}
	if numbered {
		return "", f.Tests, nil
	}
	if f.ModuleVersion == "" {
		return DefaultNumber, f.Tests, nil
	}
	if _, err := Parse(f.ModuleVersion); err != nil {
		return "", nil, &kernel.Invalid{Detail: err.Error()}
	}
	return f.ModuleVersion, f.Tests, nil
}

// Version reads acct's module's version id; ErrNotFound when the module
// lacks it.
func (s *Service) Version(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (Version, error) {
	return s.store.Version(ctx, acct, module, id) //nolint:wrapcheck // the store names the read
}

// FindVersion reads acct's module's version whose ID or number is term,
// matched exactly: a number is not normalized, so "v0.1.0" finds no
// 0.1.0. Of a number's versions the one that holds it answers, else the
// first created of the failed ones. ErrNotFound when none matches.
//
// ref: Spacelift as observed, 2026-12-19 and 2026-12-20
func (s *Service) FindVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID, term string) (Version, error) {
	var id *kernel.ULID
	if parsed, err := kernel.ParseULID(term); err == nil {
		id = &parsed
	}
	return s.store.FindVersion(ctx, acct, module, id, term) //nolint:wrapcheck // the store names the read
}

// Annotate sets the notes of p's account's module's version id, clearing them
// when notes is nil, and leaves its state.
//
// ref: decision 0014 § "Module versions"; Spacelift as observed, 2026-12-19
func (s *Service) Annotate(ctx context.Context, p kernel.Principal, module, id kernel.ULID, notes *string) (Version, error) {
	return s.change(ctx, p, audit.VersionAnnotate, func(ctx context.Context) (Version, error) {
		return s.store.AnnotateVersion(ctx, p.AccountID, module, id, notes) //nolint:wrapcheck // the store names the write
	})
}

// change runs write in a transaction and records action, by p, on the
// version write answers.
func (s *Service) change(ctx context.Context, p kernel.Principal, action string, write func(context.Context) (Version, error)) (Version, error) {
	var v Version
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		var err error
		if v, err = write(ctx); err != nil {
			return err
		}
		return s.record(ctx, p, action, v)
	})
	return v, err //nolint:wrapcheck // each step in the transaction names itself
}

// record records that p did action on v, in the transaction on ctx.
func (s *Service) record(ctx context.Context, p kernel.Principal, action string, v Version) error {
	m, err := s.modules.ByID(ctx, p.AccountID, v.Module)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	return audit.Change(ctx, p, action, //nolint:wrapcheck // the trail names the write
		audit.Described("VERSION", v.ID, map[string]string{"id": v.ID.String(), "moduleId": m.Slug, "name": v.Number.String()}),
		audit.Resource("MODULE", m.ID, m.Slug, m.Name))
}

// Yank marks p's account's module's version id as bad, by p's login, with
// note, nil for none. The version keeps its state, stays listed and
// counted, and no call unmarks it; a later mark replaces the note.
//
// ref: decision 0014 § "Module versions"; report 15 § 6.5; Spacelift as observed, 2026-12-19
func (s *Service) Yank(ctx context.Context, p kernel.Principal, module, id kernel.ULID, note *string) (Version, error) {
	return s.change(ctx, p, audit.VersionYank, func(ctx context.Context) (Version, error) {
		return s.store.YankVersion(ctx, p.AccountID, module, id, s.now(), p.Login, note) //nolint:wrapcheck // the store names the write
	})
}

// Delete deletes p's account's module's version id, in any state and yanked or
// not, with its archive, and answers it as it was; its number is free
// again. A PENDING version's archive job then finds no row.
//
// ref: decision 0014 § "Module versions", "Storage"; Spacelift as observed, 2026-12-19
func (s *Service) Delete(ctx context.Context, p kernel.Principal, module, id kernel.ULID) (Version, error) {
	return s.change(ctx, p, audit.VersionDelete, func(ctx context.Context) (Version, error) {
		v, err := s.store.DeleteVersion(ctx, p.AccountID, module, id)
		if err != nil {
			return Version{}, err //nolint:wrapcheck // the store names the write
		}
		return v, s.deleteArchive(ctx, v.ArchiveKey)
	})
}

// DeleteArchives deletes the archive of each of acct's module's
// versions, in the transaction that deletes the module, whose rows take
// the versions with them. A module's versions refuse none of its
// deletion.
//
// ref: decision 0014 § "Storage"; Spacelift as observed, 2026-12-19
func (s *Service) DeleteArchives(ctx context.Context, acct kernel.AccountID, module kernel.ULID) error {
	keys, err := s.store.ArchiveKeys(ctx, acct, module)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	for _, key := range keys {
		if err := s.deleteArchive(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// deleteArchive deletes the archive at key, in the context's
// transaction; nothing when key is empty.
func (s *Service) deleteArchive(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	if s.objects == nil {
		return fmt.Errorf("%w: no module object store is bound", kernel.ErrUnavailable)
	}
	if err := s.objects.Delete(ctx, objectstore.Modules, key); err != nil {
		return fmt.Errorf("registry: delete the archive %s: %w", key, err)
	}
	return nil
}

// Current reads acct's module's most recently created version, of any
// state, yanked or not; ErrNotFound when it has none.
//
// ref: Spacelift as observed, 2026-12-19
func (s *Service) Current(ctx context.Context, acct kernel.AccountID, module kernel.ULID) (Version, error) {
	return s.store.NewestVersion(ctx, acct, module) //nolint:wrapcheck // the store names the read
}

// Latest reads acct's module's ACTIVE version of the highest number,
// yanked or not; ErrNotFound when it has none.
//
// ref: Spacelift as observed, 2026-12-19
func (s *Service) Latest(ctx context.Context, acct kernel.AccountID, module kernel.ULID) (Version, error) {
	return s.store.HighestActiveVersion(ctx, acct, module) //nolint:wrapcheck // the store names the read
}

// CountVersions counts acct's module's versions in state st, ACTIVE when
// st is empty; a yanked version is still ACTIVE.
//
// ref: report 15 § 6.2
func (s *Service) CountVersions(ctx context.Context, acct kernel.AccountID, module kernel.ULID, st State) (int, error) {
	if st == "" {
		st = StateActive
	}
	return s.store.CountVersions(ctx, acct, module, st) //nolint:wrapcheck // the store names the read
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
// the tracked branch's head when nv names none; registryapi.ErrModuleDisabled
// for a disabled module whose file names test cases, before any write: a
// disabled module with none releases, since it creates no run.
//
// ref: Spacelift as observed, 2026-12-19: "couldn't create version: could not create runs: stack is disabled"
// ref: Spacelift as observed, 2026-12-22 (C346): a disabled module with no tests released 0.1.0 ACTIVE, versionCount 0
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
	v, err := s.release(ctx, m, src, commit, releaseInput{Number: nv.Number, TriggeredBy: nv.TriggeredBy, By: nv.By, action: audit.VersionCreate})
	if _, ok := errors.AsType[*InUseError](err); ok {
		// Spacelift names the commit the refused request resolved to, not
		// the holder's.
		return Version{}, invalidAt("/version", kernel.ReasonRule, fmt.Sprintf(
			"version %q already exists for %s (commit: %s)", v.Number.String(), m.Name, short(commit.Hash)))
	} else if err != nil {
		return Version{}, err
	}
	return v, nil
}

// TriggerVersion tests p's account's module's FAILED version id again, by
// p's login: a new PENDING version of its number from its commit, with
// new test runs, leaving the failed one as it is. A version the module
// lacks, or one that is not FAILED, is ErrNotFound, and an *InUseError
// answers while another version holds the number. A disabled module is
// registryapi.ErrModuleDisabled.
//
// ref: decision 0014 § "Module versions"
// ref: Spacelift as observed, 2026-12-19: a NEW version record, same number, PENDING; the old FAILED record stays FAILED
func (s *Service) TriggerVersion(ctx context.Context, p kernel.Principal, module, id kernel.ULID) (Version, error) {
	failed, err := s.store.Version(ctx, p.AccountID, module, id)
	if err != nil {
		return Version{}, err //nolint:wrapcheck // the store names the read
	}
	if failed.State != StateFailed {
		return Version{}, fmt.Errorf("%w: version %s is %s", ErrNotFound, id, failed.State)
	}
	m, err := s.modules.ByID(ctx, p.AccountID, module)
	if err != nil {
		return Version{}, err //nolint:wrapcheck // the store names the read
	}
	if m.Disabled {
		return Version{}, fmt.Errorf("%w: %s", registryapi.ErrModuleDisabled, m.ID)
	}
	src, err := s.source()
	if err != nil {
		return Version{}, err
	}
	return s.release(ctx, m, src, failed.Commit, releaseInput{
		Number: failed.Number.String(), TriggeredBy: p.Login, By: p, action: audit.VersionTrigger, retry: true,
	})
}

// releaseInput is how a version is released: the number asked for, if
// any; the login it is shown as triggered by; who asked, with the action the
// trail records, zero for a push; and whether it retries a FAILED version.
type releaseInput struct {
	Number      string
	TriggeredBy string
	By          kernel.Principal
	action      string
	retry       bool
}

// release records a PENDING version of m at commit, numbered in.Number or,
// when it is empty, by m's configuration file, with the file's test
// cases, and enqueues its archive job. An *InUseError, with the version's
// number, answers while another version holds the number; a retry of a
// FAILED version is held by PENDING and ACTIVE versions alone.
//
// ref: capture C361
func (s *Service) release(ctx context.Context, m port.Module, src registryapi.ModuleSources, commit registryapi.Commit, in releaseInput) (Version, error) {
	number := in.Number
	fileNumber, tests, err := s.readFile(ctx, src, m, commit.Hash, number != "")
	if err != nil {
		return Version{}, err
	}
	if number == "" {
		number = fileNumber
	}
	n, err := Parse(number)
	if err != nil {
		return Version{}, invalidAt("/version", kernel.ReasonFormat, err.Error())
	}
	if len(tests) > 0 {
		if m.Disabled {
			return Version{}, fmt.Errorf("%w: %s", registryapi.ErrModuleDisabled, m.ID)
		}
		d, err := s.testRunDeps()
		if err != nil {
			return Version{}, err
		}
		if err := checkCases(d.Runtime, tests); err != nil {
			return Version{}, err
		}
	}
	v := Version{
		Account: m.Account, Module: m.ID, ID: kernel.NewULID(), Number: n, State: StatePending,
		Commit: commit, TriggeredBy: in.TriggeredBy, CreatedAt: s.now(),
		Tests: tests, TestCount: len(tests), VersionCount: len(tests),
	}
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		held, err := s.store.HeldVersions(ctx, v.Account, v.Module)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if in.retry {
			held = slices.DeleteFunc(held, func(h Held) bool { return h.State == StateFailed })
		}
		if err := Free(held, n); err != nil {
			return err
		}
		if err := s.startParse(ctx, m, &v); err != nil {
			return err
		}
		if err := s.store.CreateVersion(ctx, v); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.enqueueArchive(ctx, v); err != nil {
			return err
		}
		if in.By.AccountID.IsZero() {
			return nil
		}
		return s.record(ctx, in.By, in.action, v)
	})
	if err != nil {
		return Version{Number: n}, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return v, nil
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

// CommitTestRuns reads the test runs of the newest version of each of
// acct's modules whose commit is sha.
func (s *Service) CommitTestRuns(ctx context.Context, acct kernel.AccountID, modules []kernel.ULID, sha string) ([]TestRun, error) {
	return s.store.CommitTestRuns(ctx, acct, modules, sha) //nolint:wrapcheck // the store names the read
}

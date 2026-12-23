package version

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// ArchiveKind is the job that builds a version's archive, enqueued in
// the transaction that creates the version.
var ArchiveKind = queue.Kind{Name: "registry.archive", Queue: queue.Default, Policy: queue.Ignore}

// archiveJob is ArchiveKind's payload: the version whose archive it
// builds, of the job's account.
type archiveJob struct {
	Module  kernel.ULID `json:"module"`
	Version kernel.ULID `json:"version"`
}

// Objects is what the archive job and a version's deletion need of the
// object store: blobs.Objects is one. Delete runs in the transaction
// that deletes the version, so the archive stays live if it rolls back.
type Objects interface {
	Put(ctx context.Context, store objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error)
	Commit(ctx context.Context, store objectstore.Name, key string) error
	Delete(ctx context.Context, store objectstore.Name, key string) error
}

// Jobs enqueues the archive job and fences its writes; queue.Queue is
// one.
type Jobs interface {
	EnqueueTx(ctx context.Context, k queue.Kind, payload any, opts ...queue.Option) (int64, error)
	HoldTx(ctx context.Context, j queue.Job) error
	CompleteTx(ctx context.Context, j queue.Job) error
}

// ArchiveKey is where the modules object store keeps acct's module's
// version id's archive. Its path ends in the version's ID and .tar.gz,
// as the download URL's does, so a client unpacks it by its extension.
//
// ref: decision 0014 § "Module protocol"; Spacelift as observed, 2026-12-19
func ArchiveKey(acct kernel.AccountID, module, id kernel.ULID) string {
	return acct.String() + "/" + module.String() + "/" + id.String() + ".tar.gz"
}

// enqueueArchive enqueues v's archive job in the context's transaction,
// once per version.
func (s *Service) enqueueArchive(ctx context.Context, v Version) error {
	if s.jobs == nil || s.objects == nil {
		return fmt.Errorf("%w: no module object store is bound", kernel.ErrUnavailable)
	}
	if _, err := s.jobs.EnqueueTx(ctx, ArchiveKind, archiveJob{Module: v.Module, Version: v.ID},
		queue.Account(v.Account.ULID), queue.UniqueKey(v.ID.String())); err != nil {
		return fmt.Errorf("registry: enqueue the archive of version %s: %w", v.ID, err)
	}
	return nil
}

// Archive builds a PENDING version's archive from its module's project
// root at its commit, stores it in the modules object store and makes the
// version ACTIVE. A version that is gone, no longer PENDING or already
// archived is left as it is, so a repeated delivery fetches nothing.
func (s *Service) Archive(ctx context.Context, job queue.Job) error {
	var p archiveJob
	if json.Unmarshal(job.Payload, &p) != nil || p.Module.IsZero() || p.Version.IsZero() || job.Account.IsZero() {
		return queue.Permanent(fmt.Errorf("%w: invalid archive job", kernel.ErrUnavailable)) //nolint:wrapcheck // the job is dropped
	}
	acct := kernel.AccountID{ULID: job.Account}
	v, err := s.store.Version(ctx, acct, p.Module, p.Version)
	if errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if v.State != StatePending || v.ArchiveKey != "" {
		return nil
	}
	key, obj, md, err := s.build(ctx, v, v.ParseRun == nil)
	switch {
	case unbuildable(err):
		return s.fail(ctx, job, v, true)
	case err != nil && job.Attempt >= job.MaxAttempts:
		if ferr := s.fail(ctx, job, v, false); ferr != nil {
			return ferr
		}
		return err
	case err != nil:
		return err
	}
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error { //nolint:wrapcheck // each step names itself
		if err := s.jobs.HoldTx(ctx, job); err != nil {
			return fmt.Errorf("registry: hold the archive job: %w", err)
		}
		// The version's row is held before its object goes live, so a
		// version deleted while its archive was built leaves only a pending
		// object, which the reaper removes, and a deletion that follows
		// finds the archive's key to delete.
		err := s.store.SetArchive(ctx, v.Account, v.Module, v.ID, key, hex.EncodeToString(obj.SHA256[:]), obj.Size)
		if errors.Is(err, ErrNotFound) {
			return s.jobs.CompleteTx(ctx, job) //nolint:wrapcheck // the queue names the write
		} else if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.objects.Commit(ctx, objectstore.Modules, key); err != nil {
			return fmt.Errorf("registry: commit the archive of version %s: %w", v.ID, err)
		}
		if v.ParseRun == nil {
			if err := s.store.SetMetadata(ctx, v.Account, v.Module, v.ID, md); err != nil {
				return err //nolint:wrapcheck // as above
			}
		}
		if err := s.archived(ctx, v); err != nil {
			return err
		}
		return s.jobs.CompleteTx(ctx, job) //nolint:wrapcheck // the queue names the write
	})
}

// build fetches v's tree, writes its archive to a temporary file bounded
// by the largest archive and puts it, pending, in the modules store, and,
// when describe is set, describes the same tree, so the source is
// fetched once. A version whose PARSE run describes it is not described.
func (s *Service) build(ctx context.Context, v Version, describe bool) (string, objectstore.Object, modulemetadata.Metadata, error) {
	m, err := s.modules.ByID(ctx, v.Account, v.Module)
	if err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, err //nolint:wrapcheck // the store names the read
	}
	src, err := s.source()
	if err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, err
	}
	root := ""
	if m.ProjectRoot != nil {
		root = *m.ProjectRoot
	}
	t, err := src.Tree(ctx, v.Account, m.ID, v.Commit.Hash, root, s.maxArchive)
	if err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, err //nolint:wrapcheck // the vcs domain names the fetch
	}
	defer t.Close() //nolint:errcheck // removing the fetched tree
	f, err := os.CreateTemp("", "module-archive-*.tar.gz")
	if err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, fmt.Errorf("registry: archive version %s: %w", v.ID, err)
	}
	defer os.Remove(f.Name()) //nolint:errcheck // a temporary file
	defer f.Close()           //nolint:errcheck // as above
	size, err := writeArchive(f, t, s.maxArchive)
	if err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, fmt.Errorf("registry: archive version %s: %w", v.ID, err)
	}
	var md modulemetadata.Metadata
	if describe {
		if md, err = modulemetadata.Describe(t, m.Name); err != nil {
			return "", objectstore.Object{}, modulemetadata.Metadata{}, fmt.Errorf("registry: describe version %s: %w", v.ID, err)
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, fmt.Errorf("registry: archive version %s: %w", v.ID, err)
	}
	key := ArchiveKey(v.Account, m.ID, v.ID)
	obj, err := s.objects.Put(ctx, objectstore.Modules, key, f, size)
	if err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, fmt.Errorf("registry: store the archive of version %s: %w", v.ID, err)
	}
	return key, obj, md, nil
}

// unbuildable reports a failure no retry mends: a tree or an archive past
// the largest, a commit without the project root, a project root with
// no file, or a link out of the project root.
func unbuildable(err error) bool {
	return errors.Is(err, registryapi.ErrTooLarge) || errors.Is(err, registryapi.ErrRefNotFound) ||
		errors.Is(err, fs.ErrNotExist) || errors.Is(err, errArchiveTooLarge) ||
		errors.Is(err, errNoFiles) || errors.Is(err, errLinkLeaves)
}

// fail makes v FAILED, completing the job when complete is set; a job
// on its last attempt is left to the queue, which records its error.
func (s *Service) fail(ctx context.Context, job queue.Job, v Version, complete bool) error {
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error { //nolint:wrapcheck // each step names itself
		if err := s.jobs.HoldTx(ctx, job); err != nil {
			return fmt.Errorf("registry: hold the archive job: %w", err)
		}
		if err := s.store.SetVersionState(ctx, v.Account, v.Module, v.ID, StateFailed); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if !complete {
			return nil
		}
		return s.jobs.CompleteTx(ctx, job) //nolint:wrapcheck // the queue names the write
	})
}

// archived is the step after a version's archive is committed, in its
// transaction: a version with no test case becomes ACTIVE, and one with
// test cases stays PENDING and starts the run of each case that waits
// for no other.
//
// ref: decision 0014 § "Module versions"; report 15 § 4, § 5.1
func (s *Service) archived(ctx context.Context, v Version) error {
	if v.ParseRun != nil {
		// The PARSE run may have recorded the metadata since v was read.
		locked, err := s.store.LockVersion(ctx, v.Account, v.Module, v.ID)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		v = locked
	}
	cases, err := s.store.TestCases(ctx, v.Account, v.Module, v.ID)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if len(cases) == 0 {
		if !parsed(v) {
			return nil
		}
		return s.store.SetVersionState(ctx, v.Account, v.Module, v.ID, StateActive) //nolint:wrapcheck // the store names the write
	}
	var ready []int
	for i, c := range cases {
		if len(c.DependsOn) == 0 {
			ready = append(ready, i)
		}
	}
	return s.startTests(ctx, suite{v: v}, cases, ready)
}

// Failures of an archive that no retry mends.
var (
	errArchiveTooLarge = errors.New("the archive exceeds the largest module archive")
	errNoFiles         = errors.New("the project root holds no file")
	errLinkLeaves      = errors.New("a symbolic link leaves the project root")
)

// leaves reports a link at name whose target, written with slashes, is
// absolute, names a volume or resolves outside the tree's root.
func leaves(name, target string) bool {
	if path.IsAbs(target) || filepath.VolumeName(target) != "" {
		return true
	}
	p := path.Join(path.Dir(name), target)
	return p == ".." || strings.HasPrefix(p, "../")
}

// limited writes to w until more than n bytes are written.
type limited struct {
	w io.Writer
	n int64
}

func (l *limited) Write(p []byte) (int, error) {
	if int64(len(p)) > l.n {
		return 0, errArchiveTooLarge
	}
	l.n -= int64(len(p))
	return l.w.Write(p) //nolint:wrapcheck // the file names the write
}

// epoch is every entry's modification time, so one tree always gives the
// same archive's bytes.
var epoch = time.Unix(0, 0)

// writeArchive writes t as a gzipped tarball to f, at most limit bytes,
// and answers its size. Entries are t's files and symbolic links at the
// archive's root, sorted by path, with modes 0644 or 0755, no owner and
// one time.
func writeArchive(f *os.File, t registryapi.Tree, limit int64) (int64, error) {
	gz := gzip.NewWriter(&limited{w: f, n: limit})
	tw := tar.NewWriter(gz)
	files := 0
	err := fs.WalkDir(t, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return nil
		case d.Type()&fs.ModeSymlink != 0:
			target, err := t.ReadLink(name)
			if err != nil {
				return err //nolint:wrapcheck // the tree names the read
			}
			// Windows answers a link's target with backslashes, which
			// leaves would take for part of a name and a worker could
			// not follow.
			target = filepath.ToSlash(target)
			if leaves(name, target) {
				return fmt.Errorf("%w: %s links to %s", errLinkLeaves, name, target)
			}
			files++
			return tw.WriteHeader(&tar.Header{
				Typeflag: tar.TypeSymlink, Name: name, Linkname: target, Mode: 0o777, ModTime: epoch,
			})
		case !d.Type().IsRegular():
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err //nolint:wrapcheck // the tree names the read
		}
		mode := int64(0o644)
		if info.Mode()&0o111 != 0 {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg, Name: name, Size: info.Size(), Mode: mode, ModTime: epoch,
		}); err != nil {
			return err //nolint:wrapcheck // the archive names the write
		}
		r, err := t.Open(name)
		if err != nil {
			return err //nolint:wrapcheck // the tree names the read
		}
		defer r.Close() //nolint:errcheck // a read
		files++
		_, err = io.Copy(tw, r)
		return err //nolint:wrapcheck // the archive names the write
	})
	if err == nil && files == 0 {
		err = errNoFiles
	}
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = gz.Close()
	}
	if err != nil {
		return 0, err //nolint:wrapcheck // Archive names the version the write failed for
	}
	info, err := f.Stat()
	if err != nil {
		return 0, err //nolint:wrapcheck // the file names the read
	}
	return info.Size(), nil
}

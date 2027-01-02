package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Objects are the objects of the sources store as blob_objects records
// them; blobs.Objects is one. Put inserts outside the caller's
// transaction, Commit and Delete join it.
type Objects interface {
	Live(ctx context.Context, store objectstore.Name, key string) (bool, error)
	Uploaded(ctx context.Context, store objectstore.Name, key string) (bool, error)
	Put(ctx context.Context, store objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error)
	Commit(ctx context.Context, store objectstore.Name, key string) error
	Delete(ctx context.Context, store objectstore.Name, key string) error
}

// errNoArchiver is a run's source asked of a Service built without an
// Archiver or Objects.
var errNoArchiver = errors.New("vcs: no run source archiver is bound")

// archiveKey is the key of acct's run's source archive in
// objectstore.Sources.
func archiveKey(acct kernel.AccountID, run kernel.ULID) string {
	return acct.String() + "/" + run.String()
}

// archive makes key's archive of req's commit of repo, through src, of
// the directory root's tree alone when it is set, live
// in the transaction ctx carries: an archive already live is kept, one a
// rolled-back handover wrote is committed, and otherwise the commit is
// fetched with the integration's own credential, named after owner, and
// packed into a temporary file that Put uploads. A Put that a failed
// earlier build left pending refuses the key until blob.expire removes
// it, a day later, so the run's handover fails meanwhile.
//
// ref: decision 0012 § "Source access for runs"
func (s *Service) archive(ctx context.Context, src port.Source, repo port.Repository, key, owner, root string, req runsapi.SourceRequest) error {
	if s.archiver == nil || s.objects == nil {
		return errNoArchiver
	}
	live, err := s.objects.Live(ctx, objectstore.Sources, key)
	if err != nil || live {
		return err //nolint:wrapcheck // blobs names the read
	}
	uploaded, err := s.objects.Uploaded(ctx, objectstore.Sources, key)
	if err != nil {
		return err //nolint:wrapcheck // blobs names the read
	}
	if !uploaded {
		if err := s.build(ctx, src, repo, key, owner, root, req); err != nil {
			return err
		}
	}
	return s.objects.Commit(ctx, objectstore.Sources, key) //nolint:wrapcheck // blobs names the write
}

// build fetches and packs req's commit of repo, of root's tree alone when
// it is set, and puts it under key.
func (s *Service) build(ctx context.Context, src port.Source, repo port.Repository, key, owner, root string, req runsapi.SourceRequest) error {
	f := port.Fetch{URL: src.SourceURL(repo, req.Commit), Commit: req.Commit, Root: root, Limit: req.MaxSize}
	if wh, ok := src.(port.WholeHistory); ok {
		f.WholeHistory = wh.WholeHistory()
	}
	if repo.Integration != nil {
		ctx = outbound.About(ctx, repo.Integration.Subject())
		cred, err := s.fetchCredential(ctx, src, repo, owner)
		if err != nil {
			return err
		}
		f.Credential = cred
	}
	tmp, err := os.CreateTemp("", "infraweave-run-source-*.tar.gz")
	if err != nil {
		return fmt.Errorf("vcs: the run's source archive: %w", err)
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	err = s.archiver.Archive(ctx, f, req.SparsePaths, tmp)
	if errors.Is(err, port.ErrTooLarge) {
		return fmt.Errorf("%w: %d bytes: %w", runsapi.ErrSourceTooLarge, req.MaxSize, err)
	}
	if err != nil {
		return fmt.Errorf("vcs: archive commit %s of %s: %w", req.Commit, owner, err)
	}
	size, err := tmp.Seek(0, io.SeekCurrent)
	if err == nil {
		_, err = tmp.Seek(0, io.SeekStart)
	}
	if err != nil {
		return fmt.Errorf("vcs: the run's source archive: %w", err)
	}
	_, err = s.objects.Put(ctx, objectstore.Sources, key, tmp, size)
	return err //nolint:wrapcheck // blobs names the write
}

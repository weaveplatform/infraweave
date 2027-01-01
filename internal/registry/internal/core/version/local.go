package version

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// Uploads commits and reads the local workspaces the runs domain's
// upload operation declares; blobs.Objects is one.
type Uploads interface {
	Live(ctx context.Context, store objectstore.Name, key string) (bool, error)
	CommitUpload(ctx context.Context, store objectstore.Name, key string) (objectstore.Object, error)
	Open(ctx context.Context, store objectstore.Name, key string) (io.ReadCloser, error)
}

// Workspace is a proposed local workspace of a module: the upload ID,
// the commit its test runs carry, who proposed it, and the test cases
// its configuration file names.
type Workspace struct {
	Account     kernel.AccountID
	Module      kernel.ULID
	ID          kernel.ULID
	Commit      registryapi.Commit
	TriggeredBy string
	Tests       []testcase.Case
	CreatedAt   time.Time
}

// suite is what w's test runs test.
func (w Workspace) suite() suite {
	return suite{
		v:         Version{Account: w.Account, Module: w.Module, Commit: w.Commit, TriggeredBy: w.TriggeredBy},
		workspace: w.ID,
	}
}

// workspaceKey is the uploads store's key of acct's module's local
// workspace upload id, as the runs domain's upload operation declares it.
func workspaceKey(acct kernel.AccountID, module, id kernel.ULID) string {
	return fmt.Sprintf("%s/%s/%s", acct, module, id)
}

// ProposeWorkspace starts the test cases of acct's module's uploaded
// local workspace upload as TESTING runs by the login by, on the
// module's branch head, in depends_on order, and answers the runs it
// started; it creates no version. testIDs, when not empty, narrows the
// cases to those with one of the IDs, and an ID no case has starts
// nothing. The upload is committed with the runs. A module without local
// preview is registryapi.ErrLocalPreview and a disabled one
// registryapi.ErrModuleDisabled; an upload that is not the module's, was
// never put, or has expired is a *kernel.Invalid at /workspace.
//
// ref: report 15 § 5.1, § 5.2
// ref: capture C354
func (s *Service) ProposeWorkspace(ctx context.Context, p kernel.Principal, module kernel.ULID, upload string, testIDs []string, by string) ([]kernel.ULID, error) {
	acct := p.AccountID
	m, err := s.modules.ByID(ctx, acct, module)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	if !m.LocalPreview {
		return nil, fmt.Errorf("%w: %s", registryapi.ErrLocalPreview, m.Slug)
	}
	if m.Disabled {
		return nil, fmt.Errorf("%w: %s", registryapi.ErrModuleDisabled, m.ID)
	}
	if s.uploads == nil {
		return nil, fmt.Errorf("%w: no object store holds local workspaces", kernel.ErrUnavailable)
	}
	id, err := kernel.ParseULID(upload)
	if err != nil {
		return nil, noUpload(upload)
	}
	src, err := s.source()
	if err != nil {
		return nil, err
	}
	commit, err := src.Resolve(ctx, acct, m.ID, m.Branch)
	if err != nil {
		return nil, err //nolint:wrapcheck // the vcs domain names the read
	}
	w := Workspace{Account: acct, Module: m.ID, ID: id, Commit: commit, TriggeredBy: by, CreatedAt: s.now()}
	var started []kernel.ULID
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		key := workspaceKey(acct, m.ID, id)
		if err := s.commitUpload(ctx, key, upload); err != nil {
			return err
		}
		root := ""
		if m.ProjectRoot != nil {
			root = *m.ProjectRoot
		}
		cases, err := s.workspaceCases(ctx, key, path.Join(root, runsapi.RuntimeFilePath))
		if err != nil {
			return err
		}
		w.Tests = narrowed(cases, testIDs)
		if len(w.Tests) > 0 {
			d, err := s.testRunDeps()
			if err != nil {
				return err
			}
			if err := checkCases(d.Runtime, w.Tests); err != nil {
				return err
			}
		}
		if err := s.store.AddWorkspace(ctx, w); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		u, err := s.tracking(ctx, w.suite())
		if err != nil {
			return err
		}
		for i, c := range w.Tests {
			if len(c.DependsOn) > 0 {
				continue
			}
			run, err := s.startTest(ctx, u, w.Tests, i, "")
			if err != nil {
				return err
			}
			started = append(started, run)
		}
		//nolint:wrapcheck // the trail names the write
		return audit.Change(ctx, p, audit.VersionProposeLocalWorkspace, kernel.AuditResource{ID: id.String()}, audit.Resource("MODULE", m.ID, m.Slug, m.Name))
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return started, nil
}

// narrowed is the cases with one of ids, or every case when ids is
// empty, each dependency on a case left out dropped, so a narrowed case
// never waits on one that never runs.
func narrowed(cases []testcase.Case, ids []string) []testcase.Case {
	if len(ids) == 0 {
		return cases
	}
	var out []testcase.Case
	for _, c := range cases {
		if c.ID != "" && slices.Contains(ids, c.ID) {
			out = append(out, c)
		}
	}
	for i, c := range out {
		var deps []string
		for _, d := range c.DependsOn {
			if slices.Contains(ids, d) {
				deps = append(deps, d)
			}
		}
		out[i].DependsOn = deps
	}
	return out
}

// commitUpload makes the upload at key live, unless a proposal already
// has; an upload with no pending or live object, or whose object is not
// the size it declared, is refused at /workspace.
func (s *Service) commitUpload(ctx context.Context, key, upload string) error {
	live, err := s.uploads.Live(ctx, objectstore.Uploads, key)
	if err != nil || live {
		return err //nolint:wrapcheck // blobs names the object
	}
	_, err = s.uploads.CommitUpload(ctx, objectstore.Uploads, key)
	switch {
	case errors.Is(err, blobs.ErrNotUploaded):
		return noUpload(upload)
	case errors.Is(err, objectstore.ErrSize):
		return invalidAt("/workspace", kernel.ReasonRule, fmt.Sprintf("Upload %s holds other bytes than it declared.", upload))
	}
	return err //nolint:wrapcheck // blobs names the object
}

// noUpload refuses a proposal whose upload the module does not have.
func noUpload(upload string) error {
	return invalidAt("/workspace", kernel.ReasonNotFound,
		fmt.Sprintf("No uploaded local workspace %q on this module; it may have expired.", upload))
}

// workspaceCases reads the test cases of the configuration file at name
// in the tar.gz at key, a tree of the module's repository as a commit's
// archive holds it; none when it holds no file. A file whose cases do
// not hold is a *kernel.Invalid.
func (s *Service) workspaceCases(ctx context.Context, key, name string) ([]testcase.Case, error) {
	r, err := s.uploads.Open(ctx, objectstore.Uploads, key)
	if err != nil {
		return nil, err //nolint:wrapcheck // blobs names the object
	}
	defer func() { _ = r.Close() }()
	data, ok, err := archiveFile(r, name)
	if err != nil || !ok {
		return nil, err
	}
	f, err := testcase.ParseFile(data)
	if err != nil {
		return nil, &kernel.Invalid{Detail: err.Error()}
	}
	return f.Tests, nil
}

// archiveFile reads the file at name in the tar.gz r, at most
// runsapi.SourceFileLimit bytes, and whether r holds it; an archive that
// is not a tar.gz is refused at /workspace.
func archiveFile(r io.Reader, name string) ([]byte, bool, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, false, invalidAt("/workspace", kernel.ReasonFormat, "The local workspace is not a tar.gz archive.")
	}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, false, nil
		} else if err != nil {
			return nil, false, invalidAt("/workspace", kernel.ReasonFormat, "The local workspace is not a tar.gz archive.")
		}
		if h.Typeflag != tar.TypeReg || path.Clean(h.Name) != name {
			continue
		}
		if h.Size > runsapi.SourceFileLimit {
			return nil, false, fmt.Errorf("%w: %s", runsapi.ErrFileTooLarge, name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, runsapi.SourceFileLimit))
		if err != nil {
			return nil, false, fmt.Errorf("registry: read %s of the local workspace: %w", name, err)
		}
		return data, true, nil
	}
}

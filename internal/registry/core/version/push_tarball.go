package version

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// fullSHA is a commit SHA as a pushed version names it: 40 hexadecimal
// digits.
var fullSHA = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// Refusals of a pushed tarball, in Spacelift's words.
const (
	unreadTarball = "could not read repository contents"
	noModuleRoot  = "could not generate repository metadata: no module found in the root directory"
)

// PushVersion releases pv's number from the tarball at pv's URL, fetched
// once within the largest archive and the fetch timeout: its one
// top-level directory is unwrapped, and its files are repacked at the
// archive's top as the version's archive and described as its metadata.
// The version is ACTIVE at once, with no test run whatever the tarball's
// configuration file names, at a commit whose hash is pv's SHA, which
// need name no commit of the module's repository, and whose URL is the
// tarball's. A number another version holds, one that is no version, a
// SHA that is not 40 hexadecimal digits, and a tarball URL that is not
// https or carries user information are refused before the fetch; a
// tarball that cannot be fetched or read in bounds refuses the push with
// no version.
//
// ref: decision 0014 § "Constraints"
// ref: capture C131
func (s *Service) PushVersion(ctx context.Context, pv registryapi.PushedVersion) (Version, error) {
	n, err := s.checkPush(pv)
	if err != nil {
		return Version{}, err
	}
	m, err := s.modules.ByID(ctx, pv.Account, pv.Module)
	if err != nil {
		return Version{}, err //nolint:wrapcheck // the store names the read
	}
	if err := s.free(ctx, m.Account, m.ID, m.Name, n, pv.CommitSHA); err != nil {
		return Version{}, err
	}
	if s.fetch == nil || s.objects == nil {
		return Version{}, fmt.Errorf("%w: no tarball fetch or module object store is bound", kernel.ErrUnavailable)
	}
	t, err := s.fetchTarball(ctx, pv.TarballURL)
	if err != nil {
		return Version{}, err
	}
	defer t.Close() //nolint:errcheck // a temporary tree
	v := Version{
		Account: m.Account, Module: m.ID, ID: kernel.NewULID(), Number: n, State: StatePending,
		Commit:      registryapi.Commit{Hash: pv.CommitSHA, Message: pv.CommitMessage, URL: pv.TarballURL},
		TriggeredBy: pv.TriggeredBy, CreatedAt: s.now(),
	}
	key, obj, md, err := s.pack(ctx, v, m.Name, t)
	if err != nil {
		return Version{}, err
	}
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if err := s.free(ctx, m.Account, m.ID, m.Name, n, pv.CommitSHA); err != nil {
			return err
		}
		if err := s.store.CreateVersion(ctx, v); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.store.SetArchive(ctx, v.Account, v.Module, v.ID, key, hex.EncodeToString(obj.SHA256[:]), obj.Size); err != nil {
			return err //nolint:wrapcheck // as above
		}
		if err := s.objects.Commit(ctx, objectstore.Modules, key); err != nil {
			return fmt.Errorf("registry: commit the archive of version %s: %w", v.ID, err)
		}
		if err := s.store.SetMetadata(ctx, v.Account, v.Module, v.ID, md); err != nil {
			return err //nolint:wrapcheck // as above
		}
		// The version is recorded PENDING, as its archive is set on a
		// pending version alone, and is ACTIVE before the transaction
		// commits, so no reader sees it PENDING.
		if err := s.settled(ctx, v, StateActive); err != nil {
			return err
		}
		return s.record(ctx, pv.By, audit.VersionPush, v)
	})
	if err != nil {
		return Version{}, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return s.store.Version(ctx, v.Account, v.Module, v.ID) //nolint:wrapcheck // the store names the read
}

// checkPush refuses pv's number, SHA and tarball URL as the push's rules
// do, answering the number.
func (s *Service) checkPush(pv registryapi.PushedVersion) (Number, error) {
	n, err := Parse(pv.Number)
	if err != nil {
		return Number{}, invalidAt("/version", kernel.ReasonFormat, err.Error())
	}
	if !fullSHA.MatchString(pv.CommitSHA) {
		return Number{}, invalidAt("/commitSha", kernel.ReasonFormat,
			fmt.Sprintf("Commit SHA must be a valid 40 character commit SHA (%s)", pv.CommitSHA))
	}
	u, err := url.Parse(pv.TarballURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return Number{}, invalidAt("/tarballURL", kernel.ReasonFormat,
			"The tarball URL is an https URL with no user information.")
	}
	return n, nil
}

// free refuses n while another version of acct's module holds it, in
// versionCreate's words, naming sha.
func (s *Service) free(ctx context.Context, acct kernel.AccountID, module kernel.ULID, name string, n Number, sha string) error {
	held, err := s.store.HeldVersions(ctx, acct, module)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if _, ok := errors.AsType[*InUseError](Free(held, n)); ok {
		return invalidAt("/version", kernel.ReasonRule, fmt.Sprintf(
			"version %q already exists for %s (commit: %s)", n.String(), name, short(sha)))
	}
	return nil
}

// unread is a refusal of a tarball that could not be fetched or read.
func unread(reason string) error {
	msg := unreadTarball + ": " + reason
	return invalidAt("/tarballURL", kernel.ReasonRule, msg)
}

// fetchTarball fetches the gzipped tarball at u, at most the largest
// archive and within the fetch timeout, and writes its one top-level
// directory's tree to a new temporary directory, which closing the
// answered tree removes.
//
// ref: Spacelift as observed, 2026-12-23 (C131): "tarball URL must provide Content-Length header"; one top-level directory is stripped
func (s *Service) fetchTarball(ctx context.Context, u string) (*unpacked, error) {
	ctx, cancel := context.WithTimeout(ctx, s.fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, unread(err.Error())
	}
	resp, err := s.fetch.Do(req)
	if err != nil {
		return nil, unread(err.Error())
	}
	defer resp.Body.Close() //nolint:errcheck // a read
	switch {
	case resp.StatusCode != http.StatusOK:
		return nil, unread(fmt.Sprintf("tarball URL answered %d", resp.StatusCode))
	case resp.ContentLength < 0:
		return nil, unread("tarball URL must provide Content-Length header")
	case resp.ContentLength > s.maxArchive:
		return nil, unread(fmt.Sprintf("tarball of %d bytes exceeds the largest module archive of %d bytes", resp.ContentLength, s.maxArchive))
	}
	dir, err := os.MkdirTemp("", "module-tarball-*")
	if err != nil {
		return nil, fmt.Errorf("registry: unpack a tarball: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, fmt.Errorf("registry: unpack a tarball: %w", err)
	}
	rfs, _ := root.FS().(fs.ReadLinkFS) //nolint:errcheck // os.Root's FS implements fs.ReadLinkFS
	t := &unpacked{ReadLinkFS: rfs, root: root}
	if err := unpack(io.LimitReader(resp.Body, s.maxArchive+1), root, s.maxArchive); err != nil {
		_ = t.Close()
		return nil, err
	}
	return t, nil
}

// unpacked is a pushed tarball's tree, which Close removes. It is written
// and read through root, so no link of the tarball, or chain of links,
// reaches the server's own files.
type unpacked struct {
	fs.ReadLinkFS
	root *os.Root
}

func (t *unpacked) Close() error {
	_ = t.root.Close()
	return os.RemoveAll(t.root.Name()) //nolint:wrapcheck // the directory names the removal
}

// unpack writes the entries of the gzipped tarball r below its one
// top-level directory to root, at most limit bytes of files. A tarball
// with a file at its top, or more than one top-level directory, holds no
// module root; an entry that leaves its directory is refused.
func unpack(r io.Reader, root *os.Root, limit int64) error {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return unread("the tarball is not gzipped")
	}
	tr := tar.NewReader(zr)
	top, written := "", int64(0)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return unread("the tarball is not a tarball: " + err.Error())
		}
		name := path.Clean(strings.TrimPrefix(h.Name, "./"))
		if name == "." || name == "pax_global_header" {
			continue
		}
		first, rest, nested := strings.Cut(name, "/")
		if !nested && h.Typeflag != tar.TypeDir || top != "" && first != top || !fs.ValidPath(name) {
			return invalidAt("/tarballURL", kernel.ReasonRule, noModuleRoot)
		}
		top = first
		if !nested {
			continue
		}
		target := filepath.FromSlash(rest)
		switch h.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(target, 0o755)
		case tar.TypeSymlink:
			if err = root.MkdirAll(filepath.Dir(target), 0o755); err == nil {
				err = root.Symlink(filepath.FromSlash(h.Linkname), target)
			}
		case tar.TypeReg:
			if written += h.Size; written > limit {
				return unread(fmt.Sprintf("the tarball's files exceed the largest module archive of %d bytes", limit))
			}
			err = writeFile(root, target, tr, h.FileInfo().Mode())
		}
		if err != nil {
			return unread(err.Error())
		}
	}
	if top == "" {
		return invalidAt("/tarballURL", kernel.ReasonRule, noModuleRoot)
	}
	return nil
}

// writeFile writes r to a new file at name in root with mode's
// permissions.
func writeFile(root *os.Root, name string, r io.Reader, mode fs.FileMode) error {
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err //nolint:wrapcheck // the caller names the tarball
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode.Perm()|0o600)
	if err != nil {
		return err //nolint:wrapcheck // as above
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close()
		return err //nolint:wrapcheck // as above
	}
	return f.Close() //nolint:wrapcheck // as above
}

// pack writes t as v's archive, puts it, pending, in the
// modules store and describes it as module name's metadata.
func (s *Service) pack(ctx context.Context, v Version, name string, t registryapi.Tree) (string, objectstore.Object, modulemetadata.Metadata, error) {
	f, err := os.CreateTemp("", "module-archive-*.tar.gz")
	if err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, fmt.Errorf("registry: archive version %s: %w", v.ID, err)
	}
	defer os.Remove(f.Name()) //nolint:errcheck // a temporary file
	defer f.Close()           //nolint:errcheck // as above
	size, err := writeArchive(f, t, s.maxArchive)
	if errors.Is(err, errNoFiles) {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, invalidAt("/tarballURL", kernel.ReasonRule, noModuleRoot)
	} else if err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, unread(err.Error())
	}
	md, err := modulemetadata.Describe(t, name)
	if err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, invalidAt("/tarballURL", kernel.ReasonRule,
			"could not generate repository metadata: "+err.Error())
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, fmt.Errorf("registry: archive version %s: %w", v.ID, err)
	}
	key := ArchiveKey(v.Account, v.Module, v.ID)
	obj, err := s.objects.Put(ctx, objectstore.Modules, key, f, size)
	if err != nil {
		return "", objectstore.Object{}, modulemetadata.Metadata{}, fmt.Errorf("registry: store the archive of version %s: %w", v.ID, err)
	}
	return key, obj, md, nil
}

// DefaultFetchTimeout bounds a pushed tarball's fetch.
//
// ref: decision 0014 § "Constraints"
const DefaultFetchTimeout = 30 * time.Second

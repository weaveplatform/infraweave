package gitfetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/filesystem"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/rawgit"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Timeout bounds a fetch whose caller sets no sooner deadline, so a host
// that trickles a pack cannot hold a fetch's disk and connection without
// end.
const Timeout = 10 * time.Minute

// Fetcher fetches a commit's tree with Git over rawgit's transport.
type Fetcher struct{ git transport.Transport }

var _ port.Fetcher = (*Fetcher)(nil)

// New returns a Fetcher that reaches repositories as rawgit does: over
// https alone, trusting o's roots, logging each call that fails or is
// slow.
func New(o rawgit.Options) *Fetcher { return &Fetcher{git: rawgit.Client(o)} }

// errOverLimit is a write past a fetch's limit, which Fetch answers as
// port.ErrTooLarge.
var errOverLimit = errors.New("gitfetch: the fetch is over its limit")

// errEntry is a tree entry whose name no checkout writes.
var errEntry = errors.New("gitfetch: the tree holds an entry no checkout writes")

// Fetch implements port.Fetcher. It fetches into a new directory under
// the system's temporary directory, the objects in one part and the
// commit's tree in another, and removes the objects once the tree is
// written, or everything on a failure.
func (s *Fetcher) Fetch(ctx context.Context, f port.Fetch) (port.Tree, error) {
	// A full hash in lower case, the form Git writes.
	if !plumbing.IsHash(f.Commit) || f.Commit != strings.ToLower(f.Commit) {
		return nil, fmt.Errorf("%w: %q is not a full commit hash", port.ErrNotFound, f.Commit)
	}
	ep, err := rawgit.Endpoint(f.URL)
	if err != nil {
		return nil, err //nolint:wrapcheck // rawgit names the URL
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "infraweave-module-source-*")
	if err != nil {
		return nil, fmt.Errorf("gitfetch: fetch directory: %w", err)
	}
	t, err := s.fetchTree(ctx, ep, f, dir, &budget{left: f.Limit})
	if err != nil {
		err = errors.Join(err, os.RemoveAll(dir))
		if cerr := ctx.Err(); cerr != nil && !errors.Is(err, cerr) {
			return nil, fmt.Errorf("gitfetch: fetch %s: %w: %w", f.Commit, cerr, err)
		}
		return nil, err
	}
	return t, nil
}

func (s *Fetcher) fetchTree(ctx context.Context, ep *transport.Endpoint, f port.Fetch, dir string, b *budget) (port.Tree, error) {
	_, c, err := s.fetchCommit(ctx, ep, f, dir, b)
	if err != nil {
		return nil, err
	}
	tree, err := c.Tree()
	if err != nil {
		return nil, fmt.Errorf("gitfetch: tree of %s: %w", f.Commit, err)
	}
	if f.Root != "" {
		if tree, err = tree.Tree(f.Root); err != nil {
			return nil, fmt.Errorf("%w: %s at %s: %w", port.ErrNotFound, f.Root, f.Commit, err)
		}
	}
	out := path.Join(dir, "tree")
	if err := os.Mkdir(out, 0o700); err != nil {
		return nil, fmt.Errorf("gitfetch: tree directory: %w", err)
	}
	root, err := os.OpenRoot(out)
	if err != nil {
		return nil, fmt.Errorf("gitfetch: tree directory: %w", err)
	}
	if err := checkout(root, tree, "", b); err != nil {
		err = errors.Join(err, root.Close())
		if b.over.Load() {
			return nil, fmt.Errorf("%w: %s is over %d bytes", port.ErrTooLarge, f.Commit, f.Limit)
		}
		return nil, err
	}
	if err := os.RemoveAll(path.Join(dir, "git")); err != nil {
		return nil, errors.Join(fmt.Errorf("gitfetch: remove the fetched objects: %w", err), root.Close())
	}
	rfs, _ := root.FS().(fs.ReadLinkFS) //nolint:errcheck // os.Root's FS implements fs.ReadLinkFS
	return fetchedTree{ReadLinkFS: rfs, root: root, dir: dir}, nil
}

// fetchCommit fetches f's commit into an object storage at dir/git,
// counting what it writes against b, and answers the storage and the
// commit.
func (s *Fetcher) fetchCommit(ctx context.Context, ep *transport.Endpoint, f port.Fetch, dir string, b *budget) (*filesystem.Storage, *object.Commit, error) {
	repo := port.Repository{URL: f.URL}
	var auth transport.AuthMethod
	if f.Credential != nil {
		auth = &githttp.BasicAuth{Username: f.Credential.Username, Password: string(f.Credential.Token)}
	}
	sess, err := s.git.NewUploadPackSession(ep, auth)
	if err != nil {
		return nil, nil, classify(repo, err)
	}
	defer sess.Close() //nolint:errcheck // an HTTP session holds nothing open
	ar, err := sess.AdvertisedReferencesContext(ctx)
	if err != nil {
		return nil, nil, classify(repo, err)
	}
	want := plumbing.NewHash(f.Commit)
	req := packp.NewUploadPackRequestFromCapabilities(ar.Capabilities)
	// The pack is read as it arrives, with no side band to demultiplex
	// and nothing held locally for a thin pack to refer to.
	req.Capabilities.Delete(capability.Sideband)
	req.Capabilities.Delete(capability.Sideband64k)
	req.Capabilities.Delete(capability.ThinPack)
	if f.WholeHistory {
		// go-git removes multi_ack from every advertisement it reads, as
		// it cannot negotiate haves under it; a request with no haves
		// needs no negotiation, so it is set on this request alone.
		//
		// ref: ~/go/pkg/mod/github.com/go-git/go-git/v5@v5.19.5/plumbing/transport/common.go:320
		if err := req.Capabilities.Set(capability.MultiACK); err != nil {
			return nil, nil, fmt.Errorf("gitfetch: multi_ack: %w", err)
		}
		req.Wants = heads(ar)
	} else {
		if ar.Capabilities.Supports(capability.Shallow) && req.Capabilities.Set(capability.Shallow) == nil {
			req.Depth = packp.DepthCommits(1)
		}
		req.Wants = []plumbing.Hash{want}
	}
	if len(req.Wants) == 0 {
		return nil, nil, fmt.Errorf("%w: %s on %s: no branch", port.ErrNotFound, f.Commit, f.URL)
	}
	store := filesystem.NewStorage(limitedFS{Filesystem: osfs.New(path.Join(dir, "git"), osfs.WithBoundOS()), b: b},
		cache.NewObjectLRUDefault())
	if err := upload(ctx, sess, req, store); err != nil {
		if b.over.Load() {
			return nil, nil, fmt.Errorf("%w: %s is over %d bytes", port.ErrTooLarge, f.Commit, f.Limit)
		}
		err = classify(repo, err)
		if !errors.Is(err, kernel.ErrUnavailable) && ctx.Err() == nil && !tip(ar, want) {
			return nil, nil, fmt.Errorf("%w: %s on %s: %w", port.ErrNotFound, f.Commit, f.URL, err)
		}
		return nil, nil, err
	}
	c, err := object.GetCommit(store, want)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %s on %s: %w", port.ErrNotFound, f.Commit, f.URL, err)
	}
	return store, c, nil
}

// heads are the tips of every branch ar advertises, once each.
func heads(ar *packp.AdvRefs) []plumbing.Hash {
	var out []plumbing.Hash
	for name, h := range ar.References {
		if strings.HasPrefix(name, "refs/heads/") {
			out = append(out, h)
		}
	}
	slices.SortFunc(out, func(a, b plumbing.Hash) int { return strings.Compare(a.String(), b.String()) })
	return slices.Compact(out)
}

// classify is a failure to reach repo as rawgit maps it to port's errors.
func classify(repo port.Repository, err error) error {
	return fmt.Errorf("gitfetch: %w", rawgit.Classify(repo, err))
}

// upload fetches req's pack from sess into store.
func upload(ctx context.Context, sess transport.UploadPackSession, req *packp.UploadPackRequest, store storer.Storer) error {
	resp, err := sess.UploadPack(ctx, req)
	if err != nil {
		return err //nolint:wrapcheck // classify wraps it
	}
	defer resp.Close()                               //nolint:errcheck // the pack is read in full
	return packfile.UpdateObjectStorage(store, resp) //nolint:wrapcheck // classify wraps it
}

// tip reports whether h is the tip of a ref ar advertises, or a tag's
// peeled commit, which a server serves as a tip; a server that refuses
// a want that is no tip may not hold the commit at all.
func tip(ar *packp.AdvRefs, h plumbing.Hash) bool {
	for _, m := range []map[string]plumbing.Hash{ar.References, ar.Peeled} {
		for _, ref := range m {
			if ref == h {
				return true
			}
		}
	}
	return false
}

// checkout writes tree into root at dir, a symbolic link as one, and
// skips a submodule, which names a commit of another repository the
// fetch does not hold.
func checkout(root *os.Root, tree *object.Tree, dir string, b *budget) error {
	for _, e := range tree.Entries {
		if !entryName(e.Name) {
			return fmt.Errorf("%w: %q", errEntry, e.Name)
		}
		name := path.Join(dir, e.Name)
		switch {
		case e.Mode == filemode.Dir:
			if err := root.Mkdir(name, 0o755); err != nil {
				return fmt.Errorf("gitfetch: write %s: %w", name, err)
			}
			sub, err := tree.Tree(e.Name)
			if err != nil {
				return fmt.Errorf("gitfetch: tree %s: %w", name, err)
			}
			if err := checkout(root, sub, name, b); err != nil {
				return err
			}
		case e.Mode == filemode.Submodule:
		case e.Mode == filemode.Symlink:
			target, err := blob(tree, e, b)
			if err != nil {
				return err
			}
			if err := root.Symlink(string(target), name); err != nil {
				return fmt.Errorf("gitfetch: write %s: %w", name, err)
			}
		case e.Mode.IsFile():
			if err := writeFile(root, tree, e, name, b); err != nil {
				return err
			}
		}
	}
	return nil
}

// entryName reports whether name is one a checkout writes: a single path
// element that is neither the tree itself, its parent nor a Git
// directory, which a hostile repository could name to plant one.
func entryName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`) &&
		!strings.EqualFold(name, ".git")
}

// blob is e's whole content, counted against b; a symbolic link's target.
func blob(tree *object.Tree, e object.TreeEntry, b *budget) ([]byte, error) {
	f, err := tree.TreeEntryFile(&e)
	if err != nil {
		return nil, fmt.Errorf("gitfetch: read %s: %w", e.Name, err)
	}
	if err := b.spend(int(f.Size)); err != nil {
		return nil, err
	}
	content, err := f.Contents()
	if err != nil {
		return nil, fmt.Errorf("gitfetch: read %s: %w", e.Name, err)
	}
	return []byte(content), nil
}

func writeFile(root *os.Root, tree *object.Tree, e object.TreeEntry, name string, b *budget) error {
	f, err := tree.TreeEntryFile(&e)
	if err != nil {
		return fmt.Errorf("gitfetch: read %s: %w", name, err)
	}
	perm := fs.FileMode(0o644)
	if e.Mode == filemode.Executable {
		perm = 0o755
	}
	r, err := f.Reader()
	if err != nil {
		return fmt.Errorf("gitfetch: read %s: %w", name, err)
	}
	defer r.Close() //nolint:errcheck // a blob's reader holds no resource a failed close leaks
	out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("gitfetch: write %s: %w", name, err)
	}
	_, err = io.Copy(budgetWriter{w: out, b: b}, r)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("gitfetch: write %s: %w", name, err)
	}
	return nil
}

// budget is what a fetch may still write; over records that a write
// went past it, which a failure the write causes may not carry.
type budget struct {
	left int64
	used atomic.Int64
	over atomic.Bool
}

func (b *budget) spend(n int) error {
	if b.used.Add(int64(n)) > b.left {
		b.over.Store(true)
		return errOverLimit
	}
	return nil
}

type budgetWriter struct {
	w io.Writer
	b *budget
}

func (w budgetWriter) Write(p []byte) (int, error) {
	if err := w.b.spend(len(p)); err != nil {
		return 0, err
	}
	return w.w.Write(p) //nolint:wrapcheck // the caller names the file
}

// limitedFS is a filesystem whose files count every byte written to them
// against a budget: what the object storage writes, the pack as it
// arrives and its index.
type limitedFS struct {
	billy.Filesystem
	b *budget
}

func (l limitedFS) Create(name string) (billy.File, error) {
	return l.file(l.Filesystem.Create(name))
}

func (l limitedFS) OpenFile(name string, flag int, perm os.FileMode) (billy.File, error) {
	return l.file(l.Filesystem.OpenFile(name, flag, perm))
}

func (l limitedFS) TempFile(dir, prefix string) (billy.File, error) {
	return l.file(l.Filesystem.TempFile(dir, prefix))
}

func (l limitedFS) Chroot(p string) (billy.Filesystem, error) {
	sub, err := l.Filesystem.Chroot(p)
	if err != nil {
		return nil, err //nolint:wrapcheck // billy names the path
	}
	return limitedFS{Filesystem: sub, b: l.b}, nil
}

func (l limitedFS) file(f billy.File, err error) (billy.File, error) {
	if err != nil {
		return nil, err
	}
	return limitedFile{File: f, b: l.b}, nil
}

type limitedFile struct {
	billy.File
	b *budget
}

func (f limitedFile) Write(p []byte) (int, error) {
	if err := f.b.spend(len(p)); err != nil {
		return 0, err
	}
	return f.File.Write(p) //nolint:wrapcheck // the storage names the file
}

// fetchedTree is a fetch's tree, read through an os.Root so no symbolic
// link leads out of it.
type fetchedTree struct {
	fs.ReadLinkFS
	root *os.Root
	dir  string
}

func (t fetchedTree) Close() error {
	return errors.Join(t.root.Close(), os.RemoveAll(t.dir))
}

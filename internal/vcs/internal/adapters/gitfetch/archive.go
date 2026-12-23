package gitfetch

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-billy/v5/osfs"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/cache"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/storage/filesystem"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/rawgit"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

var _ port.Archiver = (*Fetcher)(nil)

// Archive implements port.Archiver. It fetches f's commit as Fetch does,
// under a new directory of the system's temporary directory that it
// removes once the archive is written, and writes to w a gzipped tar of
// the commit's tree with sparse applied, then a .git that holds the
// commit's objects alone, as one pack, the commit as a detached HEAD and
// as the shallow boundary, an index of the commit's tree, which marks
// each file sparse leaves out skip-worktree, and a configuration with no
// remote. f.Limit bounds both what the fetch writes and the tar's bytes
// before compression, so the archive never extracts to more than it.
// With f.Root set, the archive holds that directory's tree alone, at
// its top and with no .git, as a module's run receives its module's
// tree; sparse paths stay relative to the repository's root. A root the
// commit lacks is port.ErrNotFound.
//
// ref: decision 0012 § "Source access for runs"
func (s *Fetcher) Archive(ctx context.Context, f port.Fetch, sparse []string, w io.Writer) error {
	if !plumbing.IsHash(f.Commit) || f.Commit != strings.ToLower(f.Commit) {
		return fmt.Errorf("%w: %q is not a full commit hash", port.ErrNotFound, f.Commit)
	}
	ep, err := rawgit.Endpoint(f.URL)
	if err != nil {
		return err //nolint:wrapcheck // rawgit names the URL
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	dir, err := os.MkdirTemp("", "infraweave-run-source-*")
	if err != nil {
		return fmt.Errorf("gitfetch: fetch directory: %w", err)
	}
	err = s.archive(ctx, ep, f, sparse, dir, w)
	err = errors.Join(err, os.RemoveAll(dir))
	if cerr := ctx.Err(); err != nil && cerr != nil && !errors.Is(err, cerr) {
		return fmt.Errorf("gitfetch: archive %s: %w: %w", f.Commit, cerr, err)
	}
	return err
}

func (s *Fetcher) archive(ctx context.Context, ep *transport.Endpoint, f port.Fetch, sparse []string, dir string, w io.Writer) error {
	store, c, err := s.fetchCommit(ctx, ep, f, dir, &budget{left: f.Limit})
	if err != nil {
		return err
	}
	out := &budget{left: f.Limit}
	err = pack(store, c, f.Root, sparse, path.Join(dir, "dotgit"), w, out)
	if out.over.Load() {
		return fmt.Errorf("%w: the source of %s is over %d bytes", port.ErrTooLarge, f.Commit, f.Limit)
	}
	return err
}

// pack writes the gzipped tar of c's tree and its .git, building the .git
// at dir first, or of the tree of c's directory root alone, with no
// .git, when root is set, and counts the tar's bytes before compression
// against b.
func pack(store *filesystem.Storage, c *object.Commit, root string, sparse []string, dir string, w io.Writer, b *budget) error {
	tree, err := c.Tree()
	if err != nil {
		return fmt.Errorf("gitfetch: tree of %s: %w", c.Hash, err)
	}
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(budgetWriter{w: gz, b: b})
	root = strings.Trim(path.Clean("/"+root), "/")
	if root != "" {
		if tree, err = tree.Tree(root); err != nil {
			return fmt.Errorf("%w: %s at %s: %w", port.ErrNotFound, root, c.Hash, err)
		}
	}
	a := &archiver{tw: tw, sparse: sparse, prefix: root, when: c.Committer.When, objects: []plumbing.Hash{c.Hash, tree.Hash}}
	if err := a.tree(tree, ""); err != nil {
		return err
	}
	if root == "" {
		if err := dotGit(store, c, a.objects, a.index, dir); err != nil {
			return err
		}
		if err := a.dir(dir, ".git"); err != nil {
			return err
		}
	}
	// The tar's end goes through gzip, so gzip closes after it.
	err = tw.Close()
	if err = errors.Join(err, gz.Close()); err != nil {
		return fmt.Errorf("gitfetch: write the archive: %w", err)
	}
	return nil
}

// archiver writes a commit's tree into a tar and gathers the objects
// and the index entries its .git holds.
type archiver struct {
	tw     *tar.Writer
	sparse []string
	// prefix is the directory of the repository the tree is, empty for
	// its root, which sparse paths are matched beneath.
	prefix  string
	when    time.Time
	objects []plumbing.Hash
	index   []*index.Entry
}

// tree writes t, at dir, into the tar: a symbolic link as one, a
// submodule as an index entry alone, since the fetch holds no commit of
// another repository, and a file sparse leaves out as a skip-worktree
// index entry alone.
func (a *archiver) tree(t *object.Tree, dir string) error {
	for _, e := range t.Entries {
		if !entryName(e.Name) {
			return fmt.Errorf("%w: %q", errEntry, e.Name)
		}
		name := path.Join(dir, e.Name)
		a.objects = append(a.objects, e.Hash)
		switch {
		case e.Mode == filemode.Dir:
			sub, err := t.Tree(e.Name)
			if err != nil {
				return fmt.Errorf("gitfetch: tree %s: %w", name, err)
			}
			if err := a.tree(sub, name); err != nil {
				return err
			}
		case e.Mode == filemode.Submodule:
			a.objects = a.objects[:len(a.objects)-1]
			a.index = append(a.index, &index.Entry{Name: name, Hash: e.Hash, Mode: e.Mode, SkipWorktree: true})
		case e.Mode == filemode.Symlink || e.Mode.IsFile():
			if err := a.file(t, e, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// file writes e, at name, into the tar where sparse includes it, and
// adds its index entry.
func (a *archiver) file(t *object.Tree, e object.TreeEntry, name string) error {
	f, err := t.TreeEntryFile(&e)
	if err != nil {
		return fmt.Errorf("gitfetch: read %s: %w", name, err)
	}
	in := included(a.sparse, path.Join(a.prefix, name))
	a.index = append(a.index, &index.Entry{
		Name: name, Hash: e.Hash, Mode: e.Mode, Size: uint32(f.Size), SkipWorktree: !in, //nolint:gosec // the index's size field is 32 bits, as Git's
	})
	if !in {
		return nil
	}
	h := &tar.Header{Name: name, ModTime: a.when, Typeflag: tar.TypeReg, Mode: 0o644, Size: f.Size}
	if e.Mode == filemode.Executable {
		h.Mode = 0o755
	}
	r, err := f.Reader()
	if err != nil {
		return fmt.Errorf("gitfetch: read %s: %w", name, err)
	}
	defer r.Close() //nolint:errcheck // a blob's reader holds no resource a failed close leaks
	if e.Mode == filemode.Symlink {
		target, err := io.ReadAll(io.LimitReader(r, f.Size))
		if err != nil {
			return fmt.Errorf("gitfetch: read %s: %w", name, err)
		}
		h.Typeflag, h.Linkname, h.Size, h.Mode = tar.TypeSymlink, string(target), 0, 0o777
		return a.header(h)
	}
	if err := a.header(h); err != nil {
		return err
	}
	if _, err := io.Copy(a.tw, r); err != nil {
		return fmt.Errorf("gitfetch: write %s: %w", name, err)
	}
	return nil
}

func (a *archiver) header(h *tar.Header) error {
	if err := a.tw.WriteHeader(h); err != nil {
		return fmt.Errorf("gitfetch: write %s: %w", h.Name, err)
	}
	return nil
}

// dir writes the directory src into the tar under name.
func (a *archiver) dir(src, name string) error {
	root, err := os.OpenRoot(src)
	if err != nil {
		return fmt.Errorf("gitfetch: read the archive's .git: %w", err)
	}
	defer root.Close()                                                                 //nolint:errcheck // a directory opened to read
	return fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error { //nolint:wrapcheck // names the path
		entry := path.Join(name, p)
		switch {
		case err != nil:
			return err
		case d.IsDir():
			return a.header(&tar.Header{Name: entry + "/", Typeflag: tar.TypeDir, Mode: 0o755, ModTime: a.when})
		}
		f, err := root.Open(p)
		if err != nil {
			return fmt.Errorf("gitfetch: read the archive's %s: %w", entry, err)
		}
		defer f.Close() //nolint:errcheck // a file opened to read
		info, err := f.Stat()
		if err == nil {
			err = a.header(&tar.Header{Name: entry, Typeflag: tar.TypeReg, Mode: 0o644, Size: info.Size(), ModTime: a.when})
		}
		if err == nil {
			_, err = io.Copy(a.tw, f)
		}
		if err != nil {
			return fmt.Errorf("gitfetch: write the archive's %s: %w", entry, err)
		}
		return nil
	})
}

// included reports whether sparse checks name out: every name when
// sparse is empty, otherwise a name that starts with one of its paths, as
// go-git's sparse checkout matches them.
//
// ref: ~/go/pkg/mod/github.com/go-git/go-git/v5@v5.19.5/plumbing/format/index/index.go:220-233
func included(sparse []string, name string) bool {
	if len(sparse) == 0 {
		return true
	}
	return slices.ContainsFunc(sparse, func(p string) bool { return strings.HasPrefix(name, p) })
}

// dotGit writes at dir a repository that holds objects, read from store,
// as one pack, c as a detached HEAD and, when it has parents, as the
// shallow boundary, entries as its index, and a configuration with no
// remote.
func dotGit(store *filesystem.Storage, c *object.Commit, objects []plumbing.Hash, entries []*index.Entry, dir string) error {
	out := filesystem.NewStorage(osfs.New(dir, osfs.WithBoundOS()), cache.NewObjectLRUDefault())
	slices.SortFunc(objects, func(a, b plumbing.Hash) int { return strings.Compare(a.String(), b.String()) })
	slices.SortFunc(entries, func(a, b *index.Entry) int { return strings.Compare(a.Name, b.Name) })
	idx := &index.Index{Version: 2, Entries: entries}
	if slices.ContainsFunc(entries, func(e *index.Entry) bool { return e.SkipWorktree }) {
		// Git reads the skip-worktree flag from version 3 on.
		idx.Version = 3
	}
	var shallow []plumbing.Hash
	if c.NumParents() > 0 {
		shallow = []plumbing.Hash{c.Hash}
	}
	for _, write := range []func() error{
		func() error { return writePack(out, store, slices.Compact(objects)) },
		func() error { return out.SetShallow(shallow) },
		func() error { return out.SetReference(plumbing.NewHashReference(plumbing.HEAD, c.Hash)) },
		func() error { return out.SetConfig(config.NewConfig()) },
		func() error { return out.SetIndex(idx) },
		// git takes a directory for a repository only when it holds refs,
		// which a detached HEAD leaves empty and go-git so never makes;
		// without it git looks further up and finds no repository.
		func() error { return os.MkdirAll(filepath.Join(dir, "refs", "heads"), 0o750) },
		func() error { return os.MkdirAll(filepath.Join(dir, "refs", "tags"), 0o750) },
	} {
		if err := write(); err != nil {
			return fmt.Errorf("gitfetch: write the archive's .git: %w", err)
		}
	}
	return nil
}

// writePack writes objects, read from store, to out as one pack, with no
// deltas, which would cost a search over every object for a pack the
// archive's gzip compresses again.
func writePack(out *filesystem.Storage, store *filesystem.Storage, objects []plumbing.Hash) error {
	pw, err := out.PackfileWriter()
	if err != nil {
		return err //nolint:wrapcheck // dotGit names the write
	}
	_, err = packfile.NewEncoder(pw, store, false).Encode(objects, 0)
	return errors.Join(err, pw.Close())
}

package gitfetch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

var errWrite = errors.New("the writer fails")

// failing is a writer that refuses every write.
type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errWrite }

// untar writes the gzipped tar in b under a new directory and lists its
// regular files and links outside .git.
func untar(t *testing.T, b []byte) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	var files []string
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(dir, filepath.FromSlash(h.Name))
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(name, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		case tar.TypeSymlink:
			if err := os.Symlink(h.Linkname, name); err != nil {
				t.Fatal(err)
			}
		case tar.TypeReg:
			body, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(name, body, os.FileMode(h.Mode)&0o777); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("entry %s of type %c", h.Name, h.Typeflag)
		}
		if h.Name != ".git" && !strings.HasPrefix(h.Name, ".git/") {
			files = append(files, h.Name)
		}
	}
	slices.Sort(files)
	return dir, files
}

// TestUnitArchive checks a run's source archive: the commit's files,
// a .git whose HEAD is the commit, one commit deep, with no remote and a
// clean status, sparse paths applied, the credential sent to the host
// alone and nothing left on disk.
func TestUnitArchive(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	r := newRepository(t)
	auth := &basicAuth{next: gitServer{repos: map[string]*memory.Storage{"infra": r.store}}.routes()}
	srv, src := serve(t, auth)
	url := srv.URL + "/infra.git"
	cred := &port.Credential{Username: "oauth2", Token: []byte("secret")}

	var b bytes.Buffer
	if err := src.Archive(t.Context(), port.Fetch{URL: url, Credential: cred, Commit: r.head, Limit: 1 << 20}, nil, &b); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b.Bytes(), []byte("secret")) {
		t.Error("the archive holds the credential")
	}
	dir, files := untar(t, b.Bytes())
	if want := []string{".infraweave/config.yml", "main.tf"}; !slices.Equal(files, want) {
		t.Errorf("the archive lists %q, want %q", files, want)
	}
	// git takes a directory for a repository only when it holds HEAD,
	// objects and refs, whatever go-git opens.
	for _, d := range []string{"objects", "refs/heads", "refs/tags"} {
		if fi, err := os.Stat(filepath.Join(dir, ".git", d)); err != nil || !fi.IsDir() {
			t.Errorf("the archive's .git/%s is %v, %v; want a directory", d, fi, err)
		}
	}
	repo, err := git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	head, err := repo.Head()
	if err != nil || head.Hash().String() != r.head {
		t.Errorf("HEAD = %v, %v, want %s", head, err, r.head)
	}
	if remotes, err := repo.Remotes(); err != nil || len(remotes) != 0 {
		t.Errorf("remotes = %v, %v, want none", remotes, err)
	}
	shallow, err := repo.Storer.Shallow()
	if err != nil || len(shallow) != 1 || shallow[0].String() != r.head {
		t.Errorf("shallow = %v, %v, want %s", shallow, err, r.head)
	}
	if _, err := repo.CommitObject(head.Hash()); err != nil {
		t.Errorf("the commit: %v", err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if st, err := wt.Status(); err != nil || !st.IsClean() {
		t.Errorf("status = %v, %v, want clean", st, err)
	}
	for _, c := range auth.seen {
		if c != "oauth2:secret" {
			t.Errorf("the fetch sent %q, want oauth2:secret", c)
		}
	}

	sparse := crafted(t, r.store, "sparse",
		object.TreeEntry{Name: "infra", Mode: filemode.Dir, Hash: put(t, r.store, &object.Tree{Entries: []object.TreeEntry{
			{Name: "net.tf", Mode: filemode.Regular, Hash: blobOf(t, r.store, "net\n")},
		}})},
		object.TreeEntry{Name: "link", Mode: filemode.Symlink, Hash: blobOf(t, r.store, "infra")},
		object.TreeEntry{Name: "main.tf", Mode: filemode.Regular, Hash: blobOf(t, r.store, "# main\n")},
		object.TreeEntry{Name: "vendor", Mode: filemode.Submodule, Hash: blobOf(t, r.store, "x")},
	)
	b.Reset()
	if err := src.Archive(t.Context(), port.Fetch{URL: url, Commit: sparse, Limit: 1 << 20}, []string{"infra"}, &b); err != nil {
		t.Fatal(err)
	}
	dir, files = untar(t, b.Bytes())
	if want := []string{"infra/net.tf"}; !slices.Equal(files, want) {
		t.Errorf("the sparse archive lists %q, want %q", files, want)
	}
	repo, err = git.PlainOpen(dir)
	if err != nil {
		t.Fatal(err)
	}
	if wt, err = repo.Worktree(); err != nil {
		t.Fatal(err)
	}
	if st, err := wt.Status(); err != nil || !st.IsClean() {
		t.Errorf("sparse status = %v, %v, want clean", st, err)
	}

	b.Reset()
	if err := src.Archive(t.Context(), port.Fetch{URL: url, Commit: sparse, Limit: 1 << 20}, nil, &b); err != nil {
		t.Fatal(err)
	}
	if _, files = untar(t, b.Bytes()); !slices.Equal(files, []string{"infra/net.tf", "link", "main.tf"}) {
		t.Errorf("the whole archive lists %q, want no submodule", files)
	}

	if got := left(t, tmp); len(got) != 0 {
		t.Errorf("the archives left %q", got)
	}
}

// TestUnitArchiveFromARoot checks a module run's source archive: the
// files under the root alone, at the archive's top, with no .git and no
// file from above the root, sparse paths still relative to the
// repository, and a root the commit lacks refused as port.ErrNotFound.
func TestUnitArchiveFromARoot(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	r := newRepository(t)
	nested := crafted(t, r.store, "nested",
		object.TreeEntry{Name: "network", Mode: filemode.Dir, Hash: put(t, r.store, &object.Tree{Entries: []object.TreeEntry{
			{Name: "examples", Mode: filemode.Dir, Hash: put(t, r.store, &object.Tree{Entries: []object.TreeEntry{
				{Name: "default", Mode: filemode.Dir, Hash: put(t, r.store, &object.Tree{Entries: []object.TreeEntry{
					{Name: "main.tf", Mode: filemode.Regular, Hash: blobOf(t, r.store, "# example\n")},
				}})},
			}})},
			{Name: "main.tf", Mode: filemode.Regular, Hash: blobOf(t, r.store, "# module\n")},
		}})},
		object.TreeEntry{Name: "outside.txt", Mode: filemode.Regular, Hash: blobOf(t, r.store, "outside\n")},
	)
	srv, src := serve(t, gitServer{repos: map[string]*memory.Storage{"infra": r.store}}.routes())
	url := srv.URL + "/infra.git"
	for _, tc := range []struct {
		name   string
		root   string
		sparse []string
		want   []string
	}{
		{name: "the root", root: "network", want: []string{"examples/default/main.tf", "main.tf"}},
		{name: "the root with a slash", root: "network/", want: []string{"examples/default/main.tf", "main.tf"}},
		{name: "sparse under the root", root: "network", sparse: []string{"network/examples"}, want: []string{"examples/default/main.tf"}},
		{name: "a deeper root", root: "network/examples", want: []string{"default/main.tf"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			if err := src.Archive(t.Context(), port.Fetch{URL: url, Commit: nested, Root: tc.root, Limit: 1 << 20}, tc.sparse, &b); err != nil {
				t.Fatal(err)
			}
			dir, files := untar(t, b.Bytes())
			if !slices.Equal(files, tc.want) {
				t.Errorf("the archive lists %q, want %q", files, tc.want)
			}
			if _, err := os.Lstat(filepath.Join(dir, ".git")); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the archive holds a .git: %v", err)
			}
		})
	}
	if err := src.Archive(t.Context(), port.Fetch{URL: url, Commit: nested, Root: "absent", Limit: 1 << 20}, nil, io.Discard); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("Archive of a root the commit lacks = %v, want port.ErrNotFound", err)
	}
	if got := left(t, tmp); len(got) != 0 {
		t.Errorf("the archives left %q", got)
	}
}

// TestUnitArchiveRefused checks that an archive over its limit is
// port.ErrTooLarge, as is a fetch over it, and that a refused archive
// leaves nothing on disk.
func TestUnitArchiveRefused(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	r := newRepository(t)
	hostile := crafted(t, r.store, "hostile",
		object.TreeEntry{Name: ".git", Mode: filemode.Dir, Hash: put(t, r.store, &object.Tree{})})
	srv, src := serve(t, gitServer{repos: map[string]*memory.Storage{"infra": r.store}}.routes())
	url := srv.URL + "/infra.git"
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for name, c := range map[string]struct {
		ctx context.Context
		f   port.Fetch
		w   io.Writer
		is  error
	}{
		"a pack over the limit":     {t.Context(), port.Fetch{URL: url, Commit: r.head, Limit: 8}, io.Discard, port.ErrTooLarge},
		"an archive over the limit": {t.Context(), port.Fetch{URL: url, Commit: r.huge, Limit: 512 << 10}, io.Discard, port.ErrTooLarge},
		"an absent commit":          {t.Context(), port.Fetch{URL: url, Commit: strings.Repeat("a", 40), Limit: 1 << 20}, io.Discard, port.ErrNotFound},
		"a short hash":              {t.Context(), port.Fetch{URL: url, Commit: r.head[:7], Limit: 1 << 20}, io.Discard, port.ErrNotFound},
		"http":                      {t.Context(), port.Fetch{URL: "http://git.example/infra.git", Commit: r.head, Limit: 1 << 20}, io.Discard, port.ErrRepositoryURL},
		"a .git entry":              {t.Context(), port.Fetch{URL: url, Commit: hostile, Limit: 1 << 20}, io.Discard, errEntry},
		"an ended context":          {ended, port.Fetch{URL: url, Commit: r.head, Limit: 1 << 20}, io.Discard, context.Canceled},
		"a writer that fails":       {t.Context(), port.Fetch{URL: url, Commit: r.head, Limit: 1 << 20}, failing{}, errWrite},
	} {
		t.Run(name, func(t *testing.T) {
			err := src.Archive(c.ctx, c.f, nil, c.w)
			if !errors.Is(err, c.is) {
				t.Errorf("Archive = %v, want %v", err, c.is)
			}
			if got := left(t, tmp); len(got) != 0 {
				t.Errorf("the refused archive left %q", got)
			}
		})
	}
}

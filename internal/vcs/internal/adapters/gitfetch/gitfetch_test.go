package gitfetch

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// put stores o in st and returns its hash.
func put(t *testing.T, st *memory.Storage, o interface {
	Encode(plumbing.EncodedObject) error
},
) plumbing.Hash {
	t.Helper()
	enc := st.NewEncodedObject()
	if err := o.Encode(enc); err != nil {
		t.Fatal(err)
	}
	h, err := st.SetEncodedObject(enc)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func blobOf(t *testing.T, st *memory.Storage, content string) plumbing.Hash {
	t.Helper()
	enc := st.NewEncodedObject()
	enc.SetType(plumbing.BlobObject)
	w, err := enc.Writer()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	h, err := st.SetEncodedObject(enc)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// crafted commits a tree of entries to st on branch, as a repository
// whose history Git's own commands would not write may hold, and
// returns the commit's hash.
func crafted(t *testing.T, st *memory.Storage, branch string, entries ...object.TreeEntry) string {
	t.Helper()
	sig := object.Signature{Name: "Ada", Email: "ada@example.com", When: time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)}
	c := put(t, st, &object.Commit{
		Author: sig, Committer: sig, Message: "crafted",
		TreeHash: put(t, st, &object.Tree{Entries: entries}),
	})
	if err := st.SetReference(plumbing.NewHashReference(plumbing.NewBranchReferenceName(branch), c)); err != nil {
		t.Fatal(err)
	}
	return c.String()
}

// paths lists every path of tree but its root, in fs.WalkDir's order.
func paths(t *testing.T, tree fs.FS) []string {
	t.Helper()
	var out []string
	if err := fs.WalkDir(tree, ".", func(p string, _ fs.DirEntry, err error) error {
		if p != "." {
			out = append(out, p)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// left lists what fetches left in dir.
func left(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// multiACK serves next as Azure Repos serves a fetch: one that does not
// ask for multi_ack is refused with 400, and the requests' haves and
// depths are kept. go-git's server implements no multi_ack, so the
// capability is taken off the request it serves.
type multiACK struct {
	next   http.Handler
	mu     sync.Mutex
	haves  int
	depths []packp.Depth
}

func (m *multiACK) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/git-upload-pack") {
		m.next.ServeHTTP(w, r)
		return
	}
	req := packp.NewUploadPackRequest()
	if err := req.Decode(r.Body); err != nil || !req.Capabilities.Supports(capability.MultiACK) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	m.mu.Lock()
	m.haves += len(req.Haves)
	m.depths = append(m.depths, req.Depth)
	m.mu.Unlock()
	req.Capabilities.Delete(capability.MultiACK)
	var body bytes.Buffer
	if err := errors.Join(req.UploadRequest.Encode(&body), req.UploadHaves.Encode(&body, false),
		pktline.NewEncoder(&body).EncodeString("done\n")); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	r.Body = io.NopCloser(&body)
	m.next.ServeHTTP(w, r)
}

// basicAuth records each request's basic credential, "" for none.
type basicAuth struct {
	next http.Handler
	mu   sync.Mutex
	seen []string
}

func (b *basicAuth) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	user, pass, _ := r.BasicAuth()
	b.mu.Lock()
	b.seen = append(b.seen, user+":"+pass)
	b.mu.Unlock()
	b.next.ServeHTTP(w, r)
}

// TestUnitFetchTree checks that Fetch writes a commit's tree, or the
// tree under a root, with a file's mode, a symbolic link as one and a
// submodule left out, sends its credential as basic authentication, and
// that closing the tree removes everything the fetch wrote.
func TestUnitFetchTree(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	r := newRepository(t)
	linked := crafted(t, r.store, "linked",
		object.TreeEntry{Name: "link", Mode: filemode.Symlink, Hash: blobOf(t, r.store, "main.tf")},
		object.TreeEntry{Name: "main.tf", Mode: filemode.Regular, Hash: blobOf(t, r.store, "# main\n")},
		object.TreeEntry{Name: "run.sh", Mode: filemode.Executable, Hash: blobOf(t, r.store, "#!/bin/sh\n")},
		object.TreeEntry{Name: "vendor", Mode: filemode.Submodule, Hash: plumbing.NewHash(r.first)},
	)
	auth := &basicAuth{next: gitServer{repos: map[string]*memory.Storage{"infra": r.store}}.routes()}
	srv, src := serve(t, auth)
	url := srv.URL + "/infra.git"
	cred := &port.Credential{Username: "oauth2", Token: []byte("secret")}

	whole, err := src.Fetch(t.Context(), port.Fetch{URL: url, Credential: cred, Commit: r.head, Limit: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := paths(t, whole), []string{".infraweave", ".infraweave/config.yml", "main.tf"}; !slices.Equal(got, want) {
		t.Errorf("the tree of head lists %q, want %q", got, want)
	}
	if b, err := fs.ReadFile(whole, "main.tf"); err != nil || string(b) != "# three\n" {
		t.Errorf("head's main.tf = %q, %v", b, err)
	}
	for _, c := range auth.seen {
		if c != "oauth2:secret" {
			t.Errorf("the fetch sent %q, want oauth2:secret", c)
		}
	}

	sub, err := src.Fetch(t.Context(), port.Fetch{URL: url, Commit: r.head, Root: ".infraweave", Limit: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(t, sub); !slices.Equal(got, []string{"config.yml"}) {
		t.Errorf("the tree of head under .infraweave lists %q", got)
	}

	link, err := src.Fetch(t.Context(), port.Fetch{URL: url, Commit: linked, Limit: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if got := paths(t, link); !slices.Equal(got, []string{"link", "main.tf", "run.sh"}) {
		t.Errorf("the crafted tree lists %q, want no submodule", got)
	}
	if target, err := fs.ReadLink(link, "link"); err != nil || target != "main.tf" {
		t.Errorf("link points at %q, %v", target, err)
	}
	// Windows keeps no permission bits: a file's mode there reports only
	// its read-only attribute, 0666 for a writable file, so the
	// executable bit is not observable.
	//
	// ref: $GOROOT/src/os/types_windows.go:177-181
	exec, plain := fs.FileMode(0o755), fs.FileMode(0o644)
	if runtime.GOOS == "windows" {
		exec, plain = 0o666, 0o666
	}
	if info, err := fs.Stat(link, "run.sh"); err != nil || info.Mode().Perm() != exec {
		t.Errorf("run.sh = %v, %v, want mode %v", info, err, exec)
	}
	if info, err := fs.Stat(link, "main.tf"); err != nil || info.Mode().Perm() != plain {
		t.Errorf("main.tf = %v, %v, want mode %v", info, err, plain)
	}

	for _, tr := range []port.Tree{whole, sub, link} {
		if err := tr.Close(); err != nil {
			t.Error(err)
		}
	}
	if got := left(t, tmp); len(got) != 0 {
		t.Errorf("closing the trees left %q", got)
	}
}

// TestUnitFetchWholeHistory checks that a whole-history fetch asks for
// every branch with multi_ack and no haves or depth, and so writes a
// commit no branch's tip is.
func TestUnitFetchWholeHistory(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	r := newRepository(t)
	azure := &multiACK{next: gitServer{repos: map[string]*memory.Storage{"infra": r.store}}.routes()}
	srv, src := serve(t, azure)
	tree, err := src.Fetch(t.Context(), port.Fetch{
		URL: srv.URL + "/infra.git", Commit: r.first, Limit: 4 << 20, WholeHistory: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Close() //nolint:errcheck // the test's directory is removed
	if got := paths(t, tree); !slices.Equal(got, []string{"README.md", "main.tf"}) {
		t.Errorf("the tree of first lists %q", got)
	}
	if azure.haves != 0 || !slices.Equal(azure.depths, []packp.Depth{packp.DepthCommits(0)}) {
		t.Errorf("the fetch sent %d haves and depths %v", azure.haves, azure.depths)
	}
}

// TestUnitFetchRefused checks what Fetch refuses, each leaving nothing on
// disk: a commit that is not a full hash or that the repository lacks, a
// root it lacks, an http URL, a fetch over its limit while it receives
// the pack or while it writes the tree, a tree entry no checkout writes,
// a host that does not answer and a fetch whose context ends.
func TestUnitFetchRefused(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	r := newRepository(t)
	hostile := crafted(t, r.store, "hostile",
		object.TreeEntry{Name: ".git", Mode: filemode.Dir, Hash: put(t, r.store, &object.Tree{})})
	long := crafted(t, r.store, "long",
		object.TreeEntry{Name: "link", Mode: filemode.Symlink, Hash: blobOf(t, r.store, strings.Repeat("x", 256<<10))})
	srv, src := serve(t, gitServer{repos: map[string]*memory.Storage{"infra": r.store}}.routes())
	url := srv.URL + "/infra.git"
	gone, _ := serve(t, http.NotFoundHandler())
	gone.Close()
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for _, c := range []struct {
		name string
		ctx  context.Context
		f    port.Fetch
		is   error
	}{
		{"a short hash", t.Context(), port.Fetch{URL: url, Commit: r.head[:7], Limit: 1 << 20}, port.ErrNotFound},
		{"an absent commit", t.Context(), port.Fetch{URL: url, Commit: strings.Repeat("a", 40), Limit: 1 << 20}, port.ErrNotFound},
		{"an absent root", t.Context(), port.Fetch{URL: url, Commit: r.head, Root: "gone", Limit: 1 << 20}, port.ErrNotFound},
		{"http", t.Context(), port.Fetch{URL: "http://git.example/infra.git", Commit: r.head, Limit: 1 << 20}, port.ErrRepositoryURL},
		{"a pack over the limit", t.Context(), port.Fetch{URL: url, Commit: r.head, Limit: 8}, port.ErrTooLarge},
		{"a tree over the limit", t.Context(), port.Fetch{URL: url, Commit: r.huge, Limit: 256 << 10}, port.ErrTooLarge},
		{"a link over the limit", t.Context(), port.Fetch{URL: url, Commit: long, Limit: 128 << 10}, port.ErrTooLarge},
		{"a .git entry", t.Context(), port.Fetch{URL: url, Commit: hostile, Limit: 1 << 20}, nil},
		{"a host that does not answer", t.Context(), port.Fetch{URL: gone.URL + "/infra.git", Commit: r.head, Limit: 1 << 20}, kernel.ErrUnavailable},
		{"an ended context", ended, port.Fetch{URL: url, Commit: r.head, Limit: 1 << 20}, context.Canceled},
	} {
		t.Run(c.name, func(t *testing.T) {
			tree, err := src.Fetch(c.ctx, c.f)
			if tree != nil || err == nil || (c.is != nil && !errors.Is(err, c.is)) {
				t.Errorf("Fetch = %v, %v, want %v", tree, err, c.is)
			}
			if got := left(t, tmp); len(got) != 0 {
				t.Errorf("the refused fetch left %q", got)
			}
		})
	}
}

// TestUnitFetchHostFailures checks a whole-history fetch of a repository
// with no branch and of a commit its branches lack, both port.ErrNotFound;
// a host that fails the upload after advertising its refs,
// kernel.ErrUnavailable; a host that refuses a want that is a branch's
// tip, which is no missing commit; and a temporary directory that cannot
// be written.
func TestUnitFetchHostFailures(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	r := newRepository(t)
	tagged := memory.NewStorage()
	sig := object.Signature{Name: "Ada", Email: "ada@example.com", When: time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)}
	only := put(t, tagged, &object.Commit{
		Author: sig, Committer: sig, Message: "tagged",
		TreeHash: put(t, tagged, &object.Tree{}),
	})
	if err := tagged.SetReference(plumbing.NewHashReference("refs/tags/v1", only)); err != nil {
		t.Fatal(err)
	}
	repos := gitServer{repos: map[string]*memory.Storage{"infra": r.store, "tagged": tagged}}.routes()
	srv, src := serve(t, &multiACK{next: repos})
	broken, brokenSrc := serve(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		repos.ServeHTTP(w, req)
	}))
	refusing, refusingSrc := serve(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
			_ = pktline.NewEncoder(w).EncodeString("ERR upload-pack: refused\n")
			return
		}
		repos.ServeHTTP(w, req)
	}))
	for _, c := range []struct {
		name string
		src  *Fetcher
		f    port.Fetch
		is   error
	}{
		{"no branch", src, port.Fetch{URL: srv.URL + "/tagged.git", Commit: only.String(), Limit: 1 << 20, WholeHistory: true}, port.ErrNotFound},
		{"a commit no branch holds", src, port.Fetch{URL: srv.URL + "/infra.git", Commit: strings.Repeat("b", 40), Limit: 1 << 20, WholeHistory: true}, port.ErrNotFound},
		{"a failed upload", brokenSrc, port.Fetch{URL: broken.URL + "/infra.git", Commit: r.first, Limit: 1 << 20}, kernel.ErrUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			if tree, err := c.src.Fetch(t.Context(), c.f); tree != nil || !errors.Is(err, c.is) {
				t.Errorf("Fetch = %v, %v, want %v", tree, err, c.is)
			}
		})
	}
	tree, err := refusingSrc.Fetch(t.Context(), port.Fetch{URL: refusing.URL + "/infra.git", Commit: r.head, Limit: 1 << 20})
	if tree != nil || err == nil || errors.Is(err, port.ErrNotFound) {
		t.Errorf("a refused tip = %v, %v, want a failure that is no missing commit", tree, err)
	}
	if got := left(t, tmp); len(got) != 0 {
		t.Errorf("the failed fetches left %q", got)
	}
	t.Setenv("TMPDIR", tmp+"/absent")
	if _, err := src.Fetch(t.Context(), port.Fetch{URL: srv.URL + "/infra.git", Commit: r.head, Limit: 1 << 20}); err == nil {
		t.Error("a fetch with no temporary directory succeeded")
	}
}

// TestUnitCheckout checks that a checkout fails on an entry whose object
// the fetch lacks, and on a path it has already written, rather than
// write over it.
func TestUnitCheckout(t *testing.T) {
	st := memory.NewStorage()
	treeOf := func(entries ...object.TreeEntry) *object.Tree {
		t.Helper()
		tr, err := object.GetTree(st, put(t, st, &object.Tree{Entries: entries}))
		if err != nil {
			t.Fatal(err)
		}
		return tr
	}
	absent := plumbing.NewHash(strings.Repeat("c", 40))
	written := treeOf(
		object.TreeEntry{Name: "dir", Mode: filemode.Dir, Hash: put(t, st, &object.Tree{})},
		object.TreeEntry{Name: "link", Mode: filemode.Symlink, Hash: blobOf(t, st, "main.tf")},
		object.TreeEntry{Name: "main.tf", Mode: filemode.Regular, Hash: blobOf(t, st, "#\n")},
	)
	for name, tree := range map[string]*object.Tree{
		"a file":      treeOf(object.TreeEntry{Name: "main.tf", Mode: filemode.Regular, Hash: absent}),
		"a link":      treeOf(object.TreeEntry{Name: "link", Mode: filemode.Symlink, Hash: absent}),
		"a directory": treeOf(object.TreeEntry{Name: "dir", Mode: filemode.Dir, Hash: absent}),
	} {
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := checkout(root, tree, "", &budget{left: 1 << 20}); err == nil {
			t.Errorf("a checkout of %s the fetch lacks succeeded", name)
		}
		_ = root.Close()
	}
	for _, entry := range written.Entries {
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := checkout(root, written, "", &budget{left: 1 << 20}); err != nil {
			t.Fatal(err)
		}
		if err := checkout(root, treeOf(entry), "", &budget{left: 1 << 20}); err == nil {
			t.Errorf("a second checkout of %s succeeded", entry.Name)
		}
		_ = root.Close()
	}
}

// TestUnitLimitedFS checks that every file a limitedFS opens or creates,
// under a chroot too, counts its writes against one budget, and that a
// file it fails to open is the filesystem's error.
func TestUnitLimitedFS(t *testing.T) {
	b := &budget{left: 6}
	l := limitedFS{Filesystem: memfs.New(), b: b}
	if _, err := l.OpenFile("absent", os.O_RDONLY, 0); err == nil {
		t.Error("OpenFile of an absent file succeeded")
	}
	f, err := l.OpenFile("a", os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("abcd")); err != nil {
		t.Fatal(err)
	}
	sub, err := l.Chroot("dir")
	if err != nil {
		t.Fatal(err)
	}
	g, err := sub.Create("b")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Write([]byte("efg")); !errors.Is(err, errOverLimit) || !b.over.Load() {
		t.Errorf("a write past the budget = %v, over %v", err, b.over.Load())
	}
}

// TestUnitEntryName checks the tree entry names a checkout refuses.
func TestUnitEntryName(t *testing.T) {
	for name, want := range map[string]bool{
		"main.tf": true, ".infraweave": true, "": false, ".": false, "..": false,
		"a/b": false, `a\b`: false, ".git": false, ".GIT": false,
	} {
		if got := entryName(name); got != want {
			t.Errorf("entryName(%q) = %v, want %v", name, got, want)
		}
	}
}

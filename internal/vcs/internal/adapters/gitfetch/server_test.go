package gitfetch

import (
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-billy/v5/util"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/server"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/rawgit"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// gitServer serves repositories over Git's smart HTTP protocol, as git
// http-backend does, with go-git's server, which fetches whole histories:
// it advertises no shallow capability, and refuses a want it cannot serve
// with an error line, as Git does.
type gitServer struct{ repos map[string]*memory.Storage }

func (g gitServer) routes() http.Handler {
	r := chi.NewRouter()
	r.Get("/{repo}.git/info/refs", g.refs)
	r.Post("/{repo}.git/git-upload-pack", g.upload)
	return r
}

func (g gitServer) session(w http.ResponseWriter, r *http.Request) transport.UploadPackSession {
	st, ok := g.repos[chi.URLParam(r, "repo")]
	if !ok {
		http.NotFound(w, r)
		return nil
	}
	ep, err := transport.NewEndpoint("https://git.test/repo.git")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return nil
	}
	sess, err := server.NewServer(server.MapLoader{ep.String(): st}).NewUploadPackSession(ep, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return nil
	}
	return sess
}

func (g gitServer) refs(w http.ResponseWriter, r *http.Request) {
	sess := g.session(w, r)
	if sess == nil {
		return
	}
	ar, err := sess.AdvertisedReferencesContext(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ar.Prefix = [][]byte{[]byte("# service=git-upload-pack"), pktline.Flush}
	w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
	_ = ar.Encode(w)
}

func (g gitServer) upload(w http.ResponseWriter, r *http.Request) {
	sess := g.session(w, r)
	if sess == nil {
		return
	}
	req := packp.NewUploadPackRequest()
	if err := req.Decode(r.Body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
	resp, err := sess.UploadPack(r.Context(), req)
	if err != nil {
		_ = pktline.NewEncoder(w).EncodeString("ERR upload-pack: not our ref\n")
		return
	}
	defer resp.Close()
	_ = resp.Encode(w)
}

// repository is a repository whose main moves from first, holding
// README.md and main.tf, to head, holding .infraweave/config.yml and a
// changed main.tf; huge, on the branch big, adds a file of
// port.MaxFileSize+1 bytes.
type repository struct {
	store             *memory.Storage
	first, head, huge string
}

func newRepository(t *testing.T) repository {
	t.Helper()
	store := memory.NewStorage()
	fs := memfs.New()
	repo, err := git.InitWithOptions(store, fs, git.InitOptions{DefaultBranch: plumbing.Main})
	if err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	commit := func(message string, files map[string]string, removed ...string) string {
		t.Helper()
		for p, content := range files {
			if err := util.WriteFile(fs, p, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := wt.Add(p); err != nil {
				t.Fatal(err)
			}
		}
		for _, p := range removed {
			if _, err := wt.Remove(p); err != nil {
				t.Fatal(err)
			}
		}
		at = at.Add(time.Minute)
		h, err := wt.Commit(message, &git.CommitOptions{
			Author: &object.Signature{Name: "Ada", Email: "ada@example.com", When: at},
		})
		if err != nil {
			t.Fatal(err)
		}
		return h.String()
	}
	r := repository{store: store}
	r.first = commit("Add the stack", map[string]string{"README.md": "# infra\n", "main.tf": "# one\n"})
	r.head = commit("Configure the stack", map[string]string{
		".infraweave/config.yml": "version: 1\n", "main.tf": "# three\n",
	}, "README.md")
	if err := wt.Checkout(&git.CheckoutOptions{Branch: "refs/heads/big", Create: true}); err != nil {
		t.Fatal(err)
	}
	r.huge = commit("Add a large file", map[string]string{"big.bin": strings.Repeat("x", port.MaxFileSize+1)})
	return r
}

// serve serves h under a TLS listener and returns a Fetcher trusting it.
func serve(t *testing.T, h http.Handler) (*httptest.Server, *Fetcher) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	return srv, New(rawgit.Options{RootCAs: roots})
}

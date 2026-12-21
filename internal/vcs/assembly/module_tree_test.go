package assembly

import (
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/vcs/gitlabfake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// gitAuth records the Authorization each Git request a host received
// carried: the user and password of HTTP basic authentication, or none.
type gitAuth struct {
	mu    sync.Mutex
	basic []string // user:password, "" for a request without basic auth
}

func (a *gitAuth) record(r *http.Request) (string, bool) {
	user, pass, ok := r.BasicAuth()
	a.mu.Lock()
	defer a.mu.Unlock()
	if ok {
		a.basic = append(a.basic, user+":"+pass)
	} else {
		a.basic = append(a.basic, "")
	}
	return user + ":" + pass, ok
}

func (a *gitAuth) all() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.basic)
}

// treeHost serves one gitmem repository three ways over TLS: as a GitLab
// project behind the GitLab fake, whose API mints and revokes tokens, as
// an Azure DevOps repository under /org/Platform/_git/, and as a public
// raw Git repository under /raw/. Its own handler records each Git
// request's credential and refuses one without basic authentication
// where the provider needs one, since gitmem does not authenticate.
type treeHost struct {
	gl    *gitlabfake.Fake
	srv   *httptest.Server
	repo  *gitlabfake.Repo
	token string
	auth  *gitAuth
}

func newTreeHost(t *testing.T) *treeHost {
	t.Helper()
	gl := gitlabfake.New()
	h := &treeHost{
		gl: gl, token: gl.AddToken("dev", "api"), repo: gl.Repo("acme", "terraform-aws-vpc"),
		auth: &gitAuth{},
	}
	gl.AddMember("acme", "terraform-aws-vpc", "dev", gitlabfake.Maintainer)
	api := gl.Handler()
	git := func(p string) bool {
		return strings.HasSuffix(p, "/info/refs") || strings.HasSuffix(p, "/git-upload-pack")
	}
	h.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !git(r.URL.Path):
			api.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/raw/"):
			h.auth.record(r)
			h.repo.ServeUploadPack(w, r)
		default:
			if _, ok := h.auth.record(r); !ok {
				w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
				http.Error(w, "401 Unauthorized", http.StatusUnauthorized)
				return
			}
			if strings.Contains(r.URL.Path, "/_git/") {
				h.azure(t, w, r)
				return
			}
			api.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(h.srv.Close)
	return h
}

// azure serves r as Azure Repos does: a fetch that does not ask for
// multi_ack is refused with 400, and one that negotiates haves or a depth
// is a test failure. gitmem's server implements no multi_ack, so the
// capability is taken off the request it serves.
func (h *treeHost) azure(t *testing.T, w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/git-upload-pack") {
		h.repo.ServeUploadPack(w, r)
		return
	}
	req := packp.NewUploadPackRequest()
	if err := req.Decode(r.Body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !req.Capabilities.Supports(capability.MultiACK) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if len(req.Haves) != 0 || req.Depth != packp.DepthCommits(0) {
		t.Error("the Azure DevOps fetch negotiated haves or a depth")
	}
	req.Capabilities.Delete(capability.MultiACK)
	// The request as go-git's HTTP client encodes one.
	//
	// ref: ~/go/pkg/mod/github.com/go-git/go-git/v5@v5.19.5/plumbing/transport/http/upload_pack.go:109
	var body bytes.Buffer
	if err := errors.Join(req.UploadRequest.Encode(&body), req.UploadHaves.Encode(&body, false),
		pktline.NewEncoder(&body).EncodeString("done\n")); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	r.Body = io.NopCloser(&body)
	r.ContentLength = int64(body.Len())
	h.repo.ServeUploadPack(w, r)
}

func (h *treeHost) ca() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: h.srv.Certificate().Raw})
}

// listing is every path of tree, in fs.WalkDir's order, without its root.
func listing(t *testing.T, tree fs.FS) []string {
	t.Helper()
	var out []string
	if err := fs.WalkDir(tree, ".", func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != "." {
			out = append(out, p)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// fetches lists what the fetches left in dir.
func fetches(t *testing.T, dir string) []string {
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

// TestAccModuleSourcesTree fetches the tree of one commit of a module's
// repository with Git: authenticated with a token minted for the fetch
// and revoked once it ends, under a root, with a symbolic link kept as
// one, within a size limit that counts every byte the fetch writes, and
// within the caller's deadline; and for a raw Git module with no
// credential, an Azure DevOps module through a full clone, and a commit
// no branch the module tracks contains.
//
// ref: decision 0012 § "Source access for runs"
// ref: https://docs.gitlab.com/user/project/settings/project_access_tokens/ "The token expires at midnight UTC on that date."
func TestAccModuleSourcesTree(t *testing.T) {
	tmp := t.TempDir()
	w := newWorld(t)
	h := newTreeHost(t)
	w.cas = append(w.cas, h.ca())
	r := h.repo
	c0 := r.Commit("main", "first", map[string]string{
		"main.tf": "terraform {}\n", "modules/net/main.tf": "# net\n",
	})
	r.Commit("main", "change", map[string]string{"main.tf": "# changed\n"})
	c1 := r.CommitLink("main", "link", "link", "main.tf")
	c2 := r.Commit("side", "side", map[string]string{"side.tf": "# side\n"})

	gitlab, azure, raw, plain := kernel.NewULID(), kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	w.modules = moduleBook{sources: map[kernel.ULID]registryapi.ModuleSource{
		gitlab: {
			Provider: integration.GitLab, Namespace: "acme", Repository: "terraform-aws-vpc",
			Branch: "main", Space: w.acct.ULID,
		},
		azure: {
			Provider: integration.AzureDevOps, Namespace: "Platform", Repository: "terraform-aws-vpc",
			Branch: "main", Space: w.acct.ULID,
		},
		raw: {
			Provider: integration.Git, Repository: "terraform-aws-vpc", Branch: "main",
			URL: h.srv.URL + "/raw/terraform-aws-vpc.git", Space: w.acct.ULID,
		},
		plain: {
			Provider: integration.Git, Repository: "terraform-aws-vpc", Branch: "main",
			URL:   strings.Replace(h.srv.URL, "https://", "http://", 1) + "/raw/terraform-aws-vpc.git",
			Space: w.acct.ULID,
		},
	}}
	w.keepDefault(integration.GitLab, port.Settings{APIHost: h.srv.URL}, h.token)
	pat := "azure-pat"
	w.keepDefault(integration.AzureDevOps, port.Settings{
		OrganizationURL: h.srv.URL + "/org", UserFacingHost: h.srv.URL + "/org",
	}, pat)
	w.start("")
	t.Setenv("TMPDIR", tmp)
	sources := w.domain.ModuleSources()

	// A deadline later today, as a caller's fetch has.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	errs := make([]error, 0, 3)
	tree := func(module kernel.ULID, commit, root string, limit int64) registryapi.Tree {
		t.Helper()
		got, err := sources.Tree(ctx, w.acct, module, commit, root, limit)
		if err != nil {
			t.Fatalf("Tree(%s, %s) = %v", commit, root, err)
		}
		return got
	}

	whole := tree(gitlab, c0, "", 1<<20)
	want := []string{"main.tf", "modules", "modules/net", "modules/net/main.tf"}
	if got := listing(t, whole); !slices.Equal(got, want) {
		t.Errorf("the tree of C0 lists %q, want %q", got, want)
	}
	if b, err := fs.ReadFile(whole, "main.tf"); err != nil || string(b) != "terraform {}\n" {
		t.Errorf("C0's main.tf = %q, %v", b, err)
	}
	minted := h.gl.Minted()
	today := time.Now().UTC().Format(time.DateOnly)
	if len(minted) != 1 || minted[0].Project != "acme/terraform-aws-vpc" ||
		!slices.Equal(minted[0].Scopes, []string{"read_repository"}) ||
		minted[0].ExpiresAt <= today || !minted[0].Revoked {
		t.Errorf("GitLab minted %+v, want one read_repository token expiring after %s, revoked", minted, today)
	}
	creds := h.auth.all()
	if len(creds) == 0 || slices.Contains(creds, "") ||
		slices.ContainsFunc(creds, func(c string) bool { return !strings.HasPrefix(c, "oauth2:") || strings.HasSuffix(c, ":"+h.token) }) {
		t.Errorf("the GitLab fetch sent %q, want the minted token alone", creds)
	}

	sub := tree(gitlab, c0, "modules/net", 1<<20)
	if got := listing(t, sub); !slices.Equal(got, []string{"main.tf"}) {
		t.Errorf("the tree of C0 under modules/net lists %q", got)
	}

	linked := tree(gitlab, c1, "", 1<<20)
	if info, err := fs.Lstat(linked, "link"); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("C1's link = %v, %v, want a symbolic link", info, err)
	}
	if target, err := fs.ReadLink(linked, "link"); err != nil || target != "main.tf" {
		t.Errorf("C1's link points at %q, %v, want main.tf", target, err)
	}

	side := tree(gitlab, c2, "", 1<<20)
	if got := listing(t, side); !slices.Contains(got, "side.tf") {
		t.Errorf("the tree of C2 on side lists %q", got)
	}

	before := len(h.auth.all())
	rawTree := tree(raw, c0, "", 1<<20)
	if got := listing(t, rawTree); !slices.Equal(got, want) {
		t.Errorf("the raw Git tree of C0 lists %q", got)
	}
	for _, c := range h.auth.all()[before:] {
		if c != "" {
			t.Errorf("the raw Git fetch sent the credential %q", c)
		}
	}

	before = len(h.auth.all())
	azureTree := tree(azure, c0, "", 1<<20)
	if got := listing(t, azureTree); !slices.Equal(got, want) {
		t.Errorf("the Azure DevOps tree of C0 lists %q", got)
	}
	for _, c := range h.auth.all()[before:] {
		if !strings.HasSuffix(c, ":"+pat) {
			t.Errorf("the Azure DevOps fetch sent %q, want its integration's token", c)
		}
	}

	for _, tr := range []registryapi.Tree{whole, sub, linked, side, rawTree, azureTree} {
		if err := tr.Close(); err != nil {
			t.Error(err)
		}
	}
	if left := fetches(t, tmp); len(left) != 0 {
		t.Errorf("closing the trees left %q", left)
	}

	_, err := sources.Tree(ctx, w.acct, gitlab, c0, "", 8)
	errs = append(errs, err)
	if !errors.Is(err, registryapi.ErrTooLarge) {
		t.Errorf("Tree within 8 bytes = %v, want ErrTooLarge", err)
	}
	if left := fetches(t, tmp); len(left) != 0 {
		t.Errorf("a fetch over its limit left %q", left)
	}

	_, err = sources.Tree(ctx, w.acct, plain, c0, "", 1<<20)
	errs = append(errs, err)
	if _, ok := errors.AsType[*kernel.Invalid](err); !ok {
		t.Errorf("Tree over http = %v, want a *kernel.Invalid", err)
	}

	r.HoldUploadPacks()
	short, stop := context.WithTimeout(t.Context(), 500*time.Millisecond)
	_, err = sources.Tree(short, w.acct, gitlab, c0, "", 1<<20)
	stop()
	r.ReleaseUploadPacks()
	errs = append(errs, err)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Tree past its deadline = %v, want context.DeadlineExceeded", err)
	}
	if left := fetches(t, tmp); len(left) != 0 {
		t.Errorf("a fetch past its deadline left %q", left)
	}

	secrets := []string{h.token, pat}
	for _, c := range h.auth.all() {
		if _, pass, ok := strings.Cut(c, ":"); ok && pass != "" {
			secrets = append(secrets, pass)
		}
	}
	for _, err := range errs {
		for _, s := range secrets {
			if err != nil && strings.Contains(err.Error(), s) {
				t.Errorf("the error %q carries a credential", err)
			}
		}
	}
}

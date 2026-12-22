package source

import (
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitAzureCloneBoundary(t *testing.T) {
	badRequest := plumbing.NewUnexpectedError(&githttp.Err{Response: &http.Response{StatusCode: http.StatusBadRequest}})
	for _, host := range []string{"dev.azure.com", "organization.visualstudio.com", "DEV.AZURE.COM"} {
		if !azureCloneRequired("https://"+host+"/project/_git/repo", badRequest) {
			t.Fatal("Azure HTTP 400 did not select the full clone", host)
		}
	}
	for _, host := range []string{"gitlab.com", "dev.azure.com.attacker.example", "visualstudio.com.attacker.example", "%"} {
		if azureCloneRequired("https://"+host+"/repo", badRequest) {
			t.Fatal("selected an unrelated host", host)
		}
	}
	for _, err := range []error{
		nil, errors.New("status code: 400"), transport.ErrAuthenticationRequired,
		&githttp.Err{}, &githttp.Err{Response: &http.Response{StatusCode: http.StatusInternalServerError}},
	} {
		if azureCloneRequired("https://dev.azure.com/org/repo", err) {
			t.Fatal("selected an unrelated error", err)
		}
	}
}

// holdsNo checks that no file under dir holds secret.
func holdsNo(t *testing.T, dir, secret string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
			return err
		}
		b, err := repofiles.Read(t, path)
		if err == nil && strings.Contains(string(b), secret) {
			t.Errorf("%s holds %q", path, secret)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestUnitCloneAzure(t *testing.T) {
	r := newRepo(t)
	g := newGitServerWithAzure(t, r.s, true, true)
	url := g.srv.URL + "/repo.git"
	dir := t.TempDir()
	repo, err := git.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	opts := &git.FetchOptions{
		Auth:     &githttp.BasicAuth{Username: user, Password: token},
		RefSpecs: []config.RefSpec{"+refs/heads/*:refs/remotes/origin/*"},
	}
	remote := git.NewRemote(repo.Storer, &config.RemoteConfig{Name: "origin", URLs: []string{url}})
	if err := remote.FetchContext(t.Context(), opts); !azureCloneRequired("https://dev.azure.com/org/repo", err) {
		t.Fatal("ordinary negotiation did not reproduce Azure's HTTP 400", err)
	}
	before := slices.Clone(transport.UnsupportedCapabilities)
	if err := cloneAzure(t.Context(), repo, url, opts); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(before, transport.UnsupportedCapabilities) {
		t.Fatal("clone changed global capabilities")
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if err := wt.Checkout(&git.CheckoutOptions{Hash: plumbing.NewHash(r.first)}); err != nil {
		t.Fatal("the pack omitted the requested ancestor", err)
	}
	if data, err := repofiles.Read(t, filepath.Join(dir, "main.tf")); err != nil || string(data) != "one\n" {
		t.Fatal("the requested commit was not checked out", err)
	}
	holdsNo(t, dir, token)
	holdsNo(t, dir, url)
	wrong := &git.FetchOptions{Auth: &githttp.BasicAuth{Username: user, Password: "wrong"}}
	if err := cloneAzure(t.Context(), repo, url, wrong); !errors.Is(err, transport.ErrAuthenticationRequired) {
		t.Fatal("invalid credentials were accepted", err)
	}
}

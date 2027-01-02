package vcslive

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// gitSession is one branch operation's credential, carried as the HTTP
// Authorization header go-git sends and never in the remote URL, and the
// CA bundle the origin's chain ends in.
type gitSession struct {
	auth *githttp.BasicAuth
	ca   []byte
}

func (n *Native) session(tb testing.TB, branch string, credential GitCredentials) (gitSession, error) {
	if credential.User == "" || credential.Token == "" || plumbing.NewBranchReferenceName(branch).Validate() != nil {
		return gitSession{}, ErrNative
	}
	s := gitSession{auth: &githttp.BasicAuth{Username: credential.User, Password: credential.Token}}
	if credential.CAFile != "" {
		ca, err := repofiles.Read(tb, credential.CAFile)
		if err != nil {
			return gitSession{}, ErrNative
		}
		s.ca = ca
	}
	return s, nil
}

// PushBranch pushes files to branch in one genuine commit and returns
// it. An orphan push starts branch with a commit of files alone, so a
// branch holds only what its scenario wrote; otherwise the commit
// follows branch's head with files written over its tree.
func (n *Native) PushBranch(ctx context.Context, tb testing.TB, parent, branch string, files map[string]string, orphan bool, credential GitCredentials) (string, error) {
	s, err := n.session(tb, branch, credential)
	if err != nil || len(files) == 0 {
		return "", ErrNative
	}
	dir, err := os.MkdirTemp(parent, "native-branch-")
	if err != nil {
		return "", ErrNative
	}
	defer func() { _ = os.RemoveAll(dir) }()
	ref := plumbing.NewBranchReferenceName(branch)
	var repo *git.Repository
	if orphan {
		repo, err = git.PlainInit(dir, false)
		if err == nil {
			_, err = repo.CreateRemote(&config.RemoteConfig{Name: git.DefaultRemoteName, URLs: []string{n.cloneURL()}})
		}
		if err == nil {
			err = repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, ref))
		}
		if err != nil {
			return "", ErrNative
		}
	} else {
		repo, err = git.PlainCloneContext(ctx, dir, false, &git.CloneOptions{
			URL: n.cloneURL(), ReferenceName: ref, SingleBranch: true, Auth: s.auth, CABundle: s.ca,
		})
		if err != nil {
			return "", nativeGitFailure("clone", err)
		}
	}
	work, err := repo.Worktree()
	if err != nil {
		return "", ErrNative
	}
	hash, err := commitFiles(dir, work, files)
	if err != nil {
		return "", err
	}
	if err := repo.PushContext(ctx, &git.PushOptions{
		Auth: s.auth, CABundle: s.ca, RefSpecs: []config.RefSpec{config.RefSpec(ref.String() + ":" + ref.String())},
	}); err != nil {
		return "", nativeGitFailure("push", err)
	}
	return hash.String(), nil
}

// ErrNoBranch reports a branch the origin does not advertise.
var ErrNoBranch = fmt.Errorf("%w: no such branch", ErrNative)

// BranchHead is branch's head as the origin advertises it.
func (n *Native) BranchHead(ctx context.Context, tb testing.TB, branch string, credential GitCredentials) (string, error) {
	s, err := n.session(tb, branch, credential)
	if err != nil {
		return "", err
	}
	remote := git.NewRemote(memory.NewStorage(), &config.RemoteConfig{Name: git.DefaultRemoteName, URLs: []string{n.cloneURL()}})
	refs, err := remote.ListContext(ctx, &git.ListOptions{Auth: s.auth, CABundle: s.ca})
	if err != nil {
		return "", nativeGitFailure("list", err)
	}
	for _, r := range refs {
		if r.Name() == plumbing.NewBranchReferenceName(branch) {
			return r.Hash().String(), nil
		}
	}
	return "", ErrNoBranch
}

// DeleteBranch deletes branch on the origin; a branch the origin no
// longer holds is already deleted.
func (n *Native) DeleteBranch(ctx context.Context, tb testing.TB, branch string, credential GitCredentials) error {
	s, err := n.session(tb, branch, credential)
	if err != nil {
		return err
	}
	if _, err := n.BranchHead(ctx, tb, branch, credential); errors.Is(err, ErrNoBranch) {
		return nil
	} else if err != nil {
		return err
	}
	remote := git.NewRemote(memory.NewStorage(), &config.RemoteConfig{Name: git.DefaultRemoteName, URLs: []string{n.cloneURL()}})
	err = remote.PushContext(ctx, &git.PushOptions{
		Auth: s.auth, CABundle: s.ca, RefSpecs: []config.RefSpec{config.RefSpec(":" + plumbing.NewBranchReferenceName(branch).String())},
	})
	if err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		return nativeGitFailure("push", err)
	}
	return nil
}

// commitFiles writes each of files below dir, in sorted order, and
// commits them.
func commitFiles(dir string, work *git.Worktree, files map[string]string) (plumbing.Hash, error) {
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		clean := filepath.Clean(filepath.FromSlash(p))
		if !filepath.IsLocal(clean) || strings.HasPrefix(filepath.ToSlash(clean), ".git/") || clean == ".git" {
			return plumbing.ZeroHash, ErrNative
		}
		file := filepath.Join(dir, clean)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return plumbing.ZeroHash, ErrNative
		}
		if err := os.WriteFile(file, []byte(files[p]), 0o600); err != nil {
			return plumbing.ZeroHash, ErrNative
		}
		if _, err := work.Add(filepath.ToSlash(clean)); err != nil {
			return plumbing.ZeroHash, ErrNative
		}
	}
	hash, err := work.Commit("VCS lab sources", &git.CommitOptions{
		Author: &object.Signature{Name: "infraweave lab", Email: "lab@example.com", When: time.Now().UTC()}, AllowEmptyCommits: true,
	})
	if err != nil {
		return plumbing.ZeroHash, ErrNative
	}
	return hash, nil
}

package vcslive

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// GitCredentials are the run's already-existing seed credentials; they are
// deliberately separate from the integration's narrower provider credential.
type GitCredentials struct{ User, Token, CAFile string }

func (GitCredentials) String() string             { return "[lab Git credential]" }
func (GitCredentials) Format(s fmt.State, _ rune) { _, _ = s.Write([]byte("[lab Git credential]")) }

func (n *Native) cloneURL() string {
	ns, repo := url.PathEscape(n.Namespace), url.PathEscape(n.Repository)
	switch n.Provider {
	case "github":
		origin := "https://github.com"
		if n.GitOrigin != "" {
			origin = n.GitOrigin
		}
		return origin + "/" + ns + "/" + repo + ".git"
	case "bitbucket-cloud":
		return "https://bitbucket.org/" + ns + "/" + repo + ".git"
	case "bitbucket-data-center":
		return n.Host + "/scm/" + strings.ToLower(ns) + "/" + repo + ".git"
	case "azure-devops":
		return n.Host + "/" + ns + "/_git/" + repo
	default:
		return n.Host + "/" + n.Namespace + "/" + repo + ".git"
	}
}

// Push creates a genuine Git commit and push, letting the provider generate and
// sign its delivery. Source tests run before these mutations; Terraform destroys
// the disposable repository afterwards. No synthetic webhook replaces this path.
func (n *Native) Push(ctx context.Context, tb testing.TB, parent, branch, marker string, credential GitCredentials) (string, error) {
	return n.push(ctx, tb, parent, branch, credential, func(dir string, _ *git.Repository, work *git.Worktree) (plumbing.Hash, error) {
		body := []byte("resource \"terraform_data\" \"lab\" {\n  input = \"" + marker + "\"\n}\n")
		return commitNativeFile(dir, work, body)
	})
}

// NativeRange records the two-commit push's endpoints without retaining its
// repository URL, credential or provider response.
type NativeRange struct{ Before, After string }

// PushRoundTrip edits and restores main.tf in one genuine push. Equal endpoint
// trees cannot stand in for the paths touched by its newly reachable commits.
func (n *Native) PushRoundTrip(ctx context.Context, tb testing.TB, parent, branch, marker string, credential GitCredentials) (NativeRange, error) {
	var before string
	after, err := n.push(ctx, tb, parent, branch, credential, func(dir string, repo *git.Repository, work *git.Worktree) (plumbing.Hash, error) {
		head, err := repo.Head()
		if err != nil {
			return plumbing.ZeroHash, ErrNative
		}
		before = head.Hash().String()
		body, err := repofiles.Read(tb, filepath.Join(dir, "main.tf"))
		if err != nil {
			return plumbing.ZeroHash, ErrNative
		}
		if _, err := commitNativeFile(dir, work, append(slices.Clone(body), []byte("\n# native-range-"+marker+"\n")...)); err != nil {
			return plumbing.ZeroHash, err
		}
		return commitNativeFile(dir, work, body)
	})
	if err != nil {
		return NativeRange{}, err
	}
	return NativeRange{Before: before, After: after}, nil
}

func (n *Native) push(
	ctx context.Context,
	tb testing.TB,
	parent, branch string,
	credential GitCredentials,
	edit func(string, *git.Repository, *git.Worktree) (plumbing.Hash, error),
) (string, error) {
	if credential.User == "" || credential.Token == "" || plumbing.NewBranchReferenceName(branch).Validate() != nil {
		return "", ErrNative
	}
	dir, err := os.MkdirTemp(parent, "native-push-")
	if err != nil {
		return "", ErrNative
	}
	defer func() { _ = os.RemoveAll(dir) }()
	var ca []byte
	if credential.CAFile != "" {
		ca, err = repofiles.Read(tb, credential.CAFile)
		if err != nil {
			return "", ErrNative
		}
	}
	auth := &githttp.BasicAuth{Username: credential.User, Password: credential.Token}
	repo, err := git.PlainCloneContext(ctx, dir, false, &git.CloneOptions{URL: n.cloneURL(), ReferenceName: plumbing.NewBranchReferenceName("main"), Auth: auth, CABundle: ca})
	if err != nil && n.Provider == "azure-devops" && strings.HasSuffix(nativeGitFailure("clone", err).Error(), "category=http status=400") {
		repo, err = cloneAzureWithGit(ctx, dir, n.cloneURL(), credential)
	}
	if err != nil {
		return "", nativeGitFailure("clone", err)
	}
	work, err := repo.Worktree()
	if err != nil {
		return "", ErrNative
	}
	if branch != "main" {
		head, err := repo.Head()
		if err != nil {
			return "", ErrNative
		}
		hash := head.Hash()
		if remote, err := repo.Reference(plumbing.NewRemoteReferenceName("origin", branch), true); err == nil {
			hash = remote.Hash()
		}
		if err := work.Checkout(&git.CheckoutOptions{Branch: plumbing.NewBranchReferenceName(branch), Create: true, Hash: hash}); err != nil {
			return "", ErrNative
		}
	}
	hash, err := edit(dir, repo, work)
	if err != nil {
		return "", ErrNative
	}
	ref := plumbing.NewBranchReferenceName(branch).String()
	if err := repo.PushContext(ctx, &git.PushOptions{Auth: auth, CABundle: ca, RefSpecs: []config.RefSpec{config.RefSpec(ref + ":" + ref)}}); err != nil {
		return "", nativeGitFailure("push", err)
	}
	return hash.String(), nil
}

func commitNativeFile(dir string, work *git.Worktree, body []byte) (plumbing.Hash, error) {
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), body, 0o600); err != nil {
		return plumbing.ZeroHash, ErrNative
	}
	if _, err := work.Add("main.tf"); err != nil {
		return plumbing.ZeroHash, ErrNative
	}
	hash, err := work.Commit("VCS lab verification", &git.CommitOptions{Author: &object.Signature{Name: "infraweave lab", Email: "lab@example.com", When: time.Now().UTC()}})
	if err != nil {
		return plumbing.ZeroHash, ErrNative
	}
	return hash, nil
}

// Native Git failures may contain credentials, repository URLs and server text.
// Keep only closed-set facts, including the HTTP client's three status sentinels.
// go-git's UnexpectedError/PermanentError expose Err without implementing Unwrap.
//
//nolint:errorlint // Inspect one node at a time to keep traversal bounded, including go-git's nonstandard wrappers.
func nativeGitFailure(operation string, cause error) error {
	category, status := "other", 0
	for range 16 {
		switch cause {
		case context.Canceled:
			category = "canceled"
		case context.DeadlineExceeded:
			category = "timeout"
		case transport.ErrAuthenticationRequired:
			category, status = "authentication", 401
		case transport.ErrAuthorizationFailed:
			category, status = "authorization", 403
		case transport.ErrRepositoryNotFound:
			category, status = "not_found", 404
		case plumbing.ErrReferenceNotFound, git.ErrBranchNotFound, transport.ErrEmptyRemoteRepository:
			category = "reference"
		case pktline.ErrInvalidPktLen, pktline.ErrInvalidErrorLine:
			category = "protocol"
		default:
			switch e := cause.(type) {
			case *plumbing.UnexpectedError:
				cause = e.Err
				continue
			case *plumbing.PermanentError:
				cause = e.Err
				continue
			case *githttp.Err:
				if e.Response != nil && e.Response.StatusCode >= 100 && e.Response.StatusCode <= 599 {
					category, status = "http", e.Response.StatusCode
				}
			case *tls.CertificateVerificationError, tls.RecordHeaderError,
				x509.UnknownAuthorityError, x509.HostnameError, x509.CertificateInvalidError:
				category = "tls"
			case git.NoMatchingRefSpecError, *git.NoMatchingRefSpecError:
				category = "reference"
			case *pktline.ErrorLine:
				category = "protocol"
			case net.Error:
				if e.Timeout() {
					category = "timeout"
					break
				}
				category = "transport"
				if wrapped, ok := cause.(interface{ Unwrap() error }); ok {
					cause = wrapped.Unwrap()
					continue
				}
			default:
				if wrapped, ok := cause.(interface{ Unwrap() error }); ok {
					cause = wrapped.Unwrap()
					continue
				}
			}
		}
		break
	}
	return fmt.Errorf("%w: Git operation=%s category=%s status=%d", ErrNative, operation, category, status)
}

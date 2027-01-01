package github

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

var _ port.TagResolver = (*Provider)(nil)

// maxTagDepth bounds the tag objects followed from a delivered head to its
// commit: a tag may name another tag.
const maxTagDepth = 16

// ResolveTag resolves the head a tag push delivers. For an annotated tag that
// is the tag object's ID, which GitHub's commit route refuses with a 422, so
// the object is read first. Following object IDs alone keeps a tag moved since
// the push out of the answer. A lightweight tag's head is its commit.
//
// ref: https://docs.github.com/en/rest/git/tags#get-a-tag
func (p *Provider) ResolveTag(ctx context.Context, repo port.Repository, head string) (vcsapi.Commit, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	if !port.ValidCommit(head) {
		return vcsapi.Commit{}, fmt.Errorf("%w: github: invalid tag head", kernel.ErrUnavailable)
	}
	c, _, err := p.repo(ctx, repo)
	if err != nil {
		return vcsapi.Commit{}, err
	}
	for range maxTagDepth {
		tag, _, err := c.Git.GetTag(ctx, repo.Namespace, repo.Name, head)
		if err != nil {
			if err = classify(err, "tag object "+head); errors.Is(err, port.ErrNotFound) {
				return p.ResolveRef(ctx, repo, head)
			}
			return vcsapi.Commit{}, err
		}
		target := tag.GetObject()
		if tag.GetSHA() != head || !port.ValidCommit(target.GetSHA()) {
			return vcsapi.Commit{}, fmt.Errorf("%w: github: invalid tag object", kernel.ErrUnavailable)
		}
		head = target.GetSHA()
		switch target.GetType() {
		case "commit":
			return p.ResolveRef(ctx, repo, head)
		case "tag":
		default:
			return vcsapi.Commit{}, fmt.Errorf("%w: github: the tag names no commit", kernel.ErrUnavailable)
		}
	}
	return vcsapi.Commit{}, fmt.Errorf("%w: github: the tag names too many tags", kernel.ErrUnavailable)
}

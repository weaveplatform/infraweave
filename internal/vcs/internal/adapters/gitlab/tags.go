package gitlab

import (
	"context"

	gitlab "gitlab.com/gitlab-org/api/client-go"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Tags implements port.Tagger, by the date GitLab holds a tag was updated.
//
// ref: https://docs.gitlab.com/api/tags/#list-all-project-repository-tags
func (p *Provider) Tags(ctx context.Context, repo port.Repository, limit int) ([]port.Tag, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	c, _, pid, err := p.repo(repo)
	if err != nil {
		return nil, err
	}
	listed, resp, err := c.Tags.ListTags(pid, &gitlab.ListTagsOptions{
		ListOptions: gitlab.ListOptions{PerPage: int64(limit)}, OrderBy: gitlab.Ptr("updated"), Sort: gitlab.Ptr("desc"),
	}, gitlab.WithContext(ctx))
	if err != nil {
		return nil, classify(resp, err, "tags")
	}
	out := make([]port.Tag, 0, len(listed))
	for _, t := range listed {
		tag := port.Tag{Name: t.Name}
		if t.Commit != nil {
			tag.Commit = t.Commit.ID
		}
		out = append(out, tag)
	}
	return out, nil
}

var _ port.Tagger = (*Provider)(nil)

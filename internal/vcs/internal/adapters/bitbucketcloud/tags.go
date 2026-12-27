package bitbucketcloud

import (
	"context"
	"net/url"
	"strconv"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Tags implements port.Tagger, by the date of each tag's commit.
//
// ref: https://developer.atlassian.com/cloud/bitbucket/rest/api-group-refs/#api-repositories-workspace-repo-slug-refs-tags-get
func (p *Provider) Tags(ctx context.Context, repo port.Repository, limit int) ([]port.Tag, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	rp, err := repoPath(repo)
	if err != nil {
		return nil, err
	}
	q := url.Values{"sort": {"-target.date"}, "pagelen": {strconv.Itoa(limit)}}
	var pg page[ref]
	if err := p.decode(ctx, *repo.Integration, p.api+rp+"/refs/tags?"+q.Encode(), "tags", &pg); err != nil {
		return nil, err
	}
	out := make([]port.Tag, 0, len(pg.Values))
	for _, t := range pg.Values {
		out = append(out, port.Tag{Name: t.Name, Commit: t.Target.Hash})
	}
	return out, nil
}

var _ port.Tagger = (*Provider)(nil)

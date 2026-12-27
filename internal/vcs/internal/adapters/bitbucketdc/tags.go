package bitbucketdc

import (
	"context"
	"net/url"
	"strconv"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Tags implements port.Tagger, by each tag's last modification.
//
// ref: https://developer.atlassian.com/server/bitbucket/rest/v1000/api-group-repository/#api-api-latest-projects-projectkey-repos-repositoryslug-tags-get
func (p *Provider) Tags(ctx context.Context, repo port.Repository, limit int) ([]port.Tag, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	rp, err := repoPath(repo)
	if err != nil {
		return nil, err
	}
	var pg page[ref]
	q := url.Values{"orderBy": {"MODIFICATION"}, "limit": {strconv.Itoa(limit)}}
	if err := p.decode(ctx, *repo.Integration, rp+"/tags", q, "tags", &pg); err != nil {
		return nil, err
	}
	out := make([]port.Tag, 0, len(pg.Values))
	for _, t := range pg.Values {
		out = append(out, port.Tag{Name: t.DisplayID, Commit: t.LatestCommit})
	}
	return out, nil
}

var _ port.Tagger = (*Provider)(nil)

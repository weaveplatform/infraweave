package azuredevops

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Tags implements port.Tagger. Azure DevOps lists refs by name and dates
// none of them, so it reads them all and takes the highest version for the
// newest.
//
// ref: https://learn.microsoft.com/en-us/rest/api/azure/devops/git/refs/list
func (p *Provider) Tags(ctx context.Context, repo port.Repository, limit int) ([]port.Tag, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	rp, err := repoPath(repo)
	if err != nil {
		return nil, err
	}
	refs, err := all[ref](ctx, p, *repo.Integration, rp+"/refs", url.Values{"filter": {"tags/"}, "peelTags": {"true"}}, "tags")
	if err != nil {
		return nil, err
	}
	out := make([]port.Tag, 0, len(refs))
	for _, r := range refs {
		name, ok := strings.CutPrefix(r.Name, "refs/tags/")
		if !ok {
			continue
		}
		tag := port.Tag{Name: name, Commit: r.ObjectID}
		if r.PeeledObjectID != "" {
			tag.Commit = r.PeeledObjectID
		}
		out = append(out, tag)
	}
	slices.SortFunc(out, func(a, b port.Tag) int { return port.CompareVersions(b.Name, a.Name) })
	return out[:min(len(out), limit)], nil
}

var _ port.Tagger = (*Provider)(nil)

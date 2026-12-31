package changed

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// StatusWindow is how many of Branch's newest commits are searched for a
// status context's last pass, StatusPage of them to a query.
const (
	StatusWindow = 300
	StatusPage   = 100
)

// name is what the decision is reported under: the job, or the status
// context that stands in for one.
func (s Settings) name() string {
	if s.StatusContext != "" {
		return s.StatusContext
	}
	return s.Job
}

// statusQuery pages Branch's history: each commit's oid, its URL and the
// contexts of its combined status. GitHub's history of a branch that takes
// squash merges only is its first-parent history. The repository comes in
// variables because gh fills in {owner} and {repo} only in a -F field: in
// the query's own text GitHub would take them as a repository's name.
const statusQuery = `query($owner: String!, $name: String!, $after: String) {
  repository(owner: $owner, name: $name) {
    ref(qualifiedName: "refs/heads/` + Branch + `") {
      target {
        ... on Commit {
          history(first: 100, after: $after) {
            pageInfo { hasNextPage endCursor }
            nodes { oid url status { contexts { context state } } }
          }
        }
      }
    }
  }
}`

// statusPage is one page of statusQuery's answer.
type statusPage struct {
	Data struct {
		Repository struct {
			Ref *struct {
				Target struct {
					History struct {
						PageInfo struct {
							HasNextPage bool   `json:"hasNextPage"`
							EndCursor   string `json:"endCursor"`
						} `json:"pageInfo"`
						Nodes []struct {
							OID    string `json:"oid"`
							URL    string `json:"url"`
							Status *struct {
								Contexts []struct {
									Context string `json:"context"`
									State   string `json:"state"`
								} `json:"contexts"`
							} `json:"status"`
						} `json:"nodes"`
					} `json:"history"`
				} `json:"target"`
			} `json:"ref"`
		} `json:"repository"`
	} `json:"data"`
}

// LastPassByStatus returns the newest of Branch's newest StatusWindow
// commits whose combined status holds statusContext in state success, and
// nil when none does. It reads StatusPage commits to a query.
func LastPassByStatus(ctx context.Context, gh GH, statusContext string) (*Pass, error) {
	after := ""
	for read := 0; read < StatusWindow; read += StatusPage {
		args := []string{"api", "graphql", "-f", "query=" + statusQuery, "-F", "owner={owner}", "-F", "name={repo}"}
		if after != "" {
			args = append(args, "-f", "after="+after)
		}
		out, err := gh(ctx, args...)
		if err != nil {
			return nil, fmt.Errorf("read the statuses of %s: %w", Branch, err)
		}
		var page statusPage
		if err := json.Unmarshal(out, &page); err != nil {
			return nil, fmt.Errorf("the statuses of %s: %w", Branch, err)
		}
		ref := page.Data.Repository.Ref
		if ref == nil {
			return nil, fmt.Errorf("%w: the statuses of %s: no such branch", ErrSettings, Branch)
		}
		history := ref.Target.History
		for _, n := range history.Nodes {
			if n.Status == nil {
				continue
			}
			for _, c := range n.Status.Contexts {
				if c.Context == statusContext && strings.EqualFold(c.State, "success") {
					return &Pass{Commit: n.OID, URL: n.URL}, nil
				}
			}
		}
		if !history.PageInfo.HasNextPage {
			break
		}
		after = history.PageInfo.EndCursor
	}
	return nil, nil //nolint:nilnil // no pass is no error
}

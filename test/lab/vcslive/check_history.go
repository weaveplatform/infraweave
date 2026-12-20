//nolint:tagliatelle // The providers' check APIs define their wire field names.
package vcslive

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"
)

// PendingStates are the native states of a check whose run has not yet
// reached its outcome, across the providers.
var PendingStates = []string{"queued", "in_progress", "pending", "running", "INPROGRESS"}

// WasPending reports whether the provider's own record shows check, the
// current resource for name on sha, pending before it reached its current
// state: a check that is pending now; a GitHub check run started before
// it completed; a GitLab or Azure DevOps status history holding a pending
// status for the same run; a Bitbucket Cloud build status created before
// its last update. Bitbucket Data Center keeps one build status with no
// history, so it has no such record.
func (n *Native) WasPending(ctx context.Context, sha, name string, check NativeCheck) (bool, error) {
	if slices.Contains(PendingStates, check.State) {
		return true, nil
	}
	path := n.repoPath()
	switch n.Provider {
	case "github":
		var run struct {
			Status    string    `json:"status"`
			Started   time.Time `json:"started_at"`
			Completed time.Time `json:"completed_at"`
		}
		if err := n.send(ctx, http.MethodGet, path+"/check-runs/"+url.PathEscape(check.ID), nil, &run); err != nil {
			return false, err
		}
		return run.Status != "completed" || !run.Started.IsZero() && run.Started.Before(run.Completed), nil
	case "gitlab":
		for page := 1; ; page++ {
			var statuses []struct {
				ID    int64  `json:"id"`
				Name  string `json:"name"`
				State string `json:"status"`
				URL   string `json:"target_url"`
			}
			query := url.Values{"name": {name}, "all": {"true"}, "per_page": {"100"}, "page": {strconv.Itoa(page)}}
			if err := n.send(ctx, http.MethodGet, path+"/repository/commits/"+url.PathEscape(sha)+"/statuses?"+query.Encode(), nil, &statuses); err != nil {
				return false, err
			}
			for _, v := range statuses {
				if v.Name == name && v.URL == check.URL && strconv.FormatInt(v.ID, 10) != check.ID && slices.Contains(PendingStates, v.State) {
					return true, nil
				}
			}
			if len(statuses) < 100 {
				return false, nil
			}
		}
	case "azure-devops":
		for skip := 0; ; skip += 100 {
			var response struct {
				Items []struct {
					ID      int64  `json:"id"`
					State   string `json:"state"`
					URL     string `json:"targetUrl"`
					Context struct {
						Name  string `json:"name"`
						Genre string `json:"genre"`
					} `json:"context"`
				} `json:"value"`
			}
			query := url.Values{"api-version": {"7.1"}, "latestOnly": {"false"}, "top": {"100"}, "skip": {strconv.Itoa(skip)}}
			if err := n.send(ctx, http.MethodGet, path+"/commits/"+url.PathEscape(sha)+"/statuses?"+query.Encode(), nil, &response); err != nil {
				return false, err
			}
			for _, v := range response.Items {
				if v.Context.Name == name && v.Context.Genre == "infraweave" && v.URL == check.URL &&
					strconv.FormatInt(v.ID, 10) != check.ID && slices.Contains(PendingStates, v.State) {
					return true, nil
				}
			}
			if len(response.Items) < 100 {
				return false, nil
			}
		}
	case "bitbucket-cloud":
		var status struct {
			Created time.Time `json:"created_on"`
			Updated time.Time `json:"updated_on"`
		}
		if err := n.send(ctx, http.MethodGet, path+"/commit/"+url.PathEscape(sha)+"/statuses/build/"+url.PathEscape(name), nil, &status); err != nil {
			return false, err
		}
		return !status.Created.IsZero() && status.Created.Before(status.Updated), nil
	default:
		return false, fmt.Errorf("%w: %s keeps no history of a check's earlier states", ErrNative, n.Provider)
	}
}

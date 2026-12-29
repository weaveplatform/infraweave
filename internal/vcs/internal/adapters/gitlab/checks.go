package gitlab

import (
	"context"
	"strconv"

	gitlab "gitlab.com/gitlab-org/api/client-go"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Set uses GitLab's external status context. It never creates a CI pipeline;
// GitLab itself chooses the native history for repeated terminal statuses.
// It refuses to move a live status to its own state or back to pending, and
// has no way to change its description or link alone, so such a report keeps
// the live status: the next state it can enter brings both up to date.
func (p *Provider) Set(ctx context.Context, repo port.Repository, sha string, r port.CheckReport) (string, error) {
	state, ok := nativeCheckState(r.State)
	if !ok || !port.ValidCommit(sha) || r.Name == "" || r.URL == "" {
		return "", port.ErrCheckInput
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	c, _, project, err := p.repo(repo)
	if err != nil {
		return "", err
	}
	desc := port.CheckText(r.Summary, 255)
	opts := &gitlab.GetCommitStatusesOptions{Name: new(r.Name), ListOptions: gitlab.ListOptions{PerPage: 100}}
	var live *gitlab.CommitStatus
	for {
		list, resp, err := c.Commits.GetCommitStatuses(project, sha, opts, gitlab.WithContext(ctx))
		if err != nil {
			return "", classify(resp, err, "recover commit status")
		}
		for _, v := range list {
			if v != nil && v.ID > 0 && v.SHA == sha && v.Name == r.Name && v.Status == string(state) && v.TargetURL == r.URL && v.Description == desc {
				return strconv.FormatInt(v.ID, 10), nil
			}
			if v != nil && v.SHA == sha && v.Name == r.Name && (live == nil || v.ID > live.ID) {
				live = v
			}
		}
		if resp.NextPage == 0 {
			break
		}
		opts.Page = resp.NextPage
	}
	if live != nil && keepsStatus(live.Status, string(state)) {
		return strconv.FormatInt(live.ID, 10), nil
	}
	v, resp, err := c.Commits.SetCommitStatus(
		project,
		sha,
		&gitlab.SetCommitStatusOptions{State: state, Name: new(r.Name), TargetURL: new(r.URL), Description: new(desc)},
		gitlab.WithContext(ctx),
	)
	if err != nil {
		return "", classify(resp, err, "set commit status")
	}
	if v == nil || v.ID <= 0 || v.SHA != sha || v.Name != r.Name {
		return "", port.ErrCheckInput
	}
	return strconv.FormatInt(v.ID, 10), nil
}

// keepsStatus reports whether a status in state current stays as it is when
// a report asks for state wanted, which GitLab would refuse to move it to.
//
// ref: https://gitlab.com/gitlab-org/gitlab/-/blob/master/app/models/commit_status.rb
func keepsStatus(current, wanted string) bool {
	switch current {
	case "pending":
		return wanted == "pending"
	case "running":
		return wanted == "pending" || wanted == "running"
	}
	return false
}

func nativeCheckState(state port.CheckState) (gitlab.BuildStateValue, bool) {
	switch state {
	case port.CheckQueued:
		return gitlab.BuildStateValue("pending"), true
	case port.CheckInProgress:
		return gitlab.BuildStateValue("running"), true
	case port.CheckFailure:
		return gitlab.BuildStateValue("failed"), true
	case port.CheckCanceled:
		return gitlab.BuildStateValue("canceled"), true
	case port.CheckSkipped:
		return gitlab.BuildStateValue("skipped"), true
	case port.CheckSuccess, port.CheckNeutral:
		return gitlab.BuildStateValue("success"), true
	}
	return "", false
}

var _ port.Checks = (*Provider)(nil)

package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	gitlab "gitlab.com/gitlab-org/api/client-go"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// freePlan is the plan GitLab.com names a namespace with no paid
// subscription.
const freePlan = "free"

// freeTier reports whether namespace, a project's namespace, lies under a
// top-level namespace on GitLab.com's Free plan, where no project access
// token is granted. The instance's metadata names a plan where the
// subscription is the instance's, as on every self-managed instance, which
// mints on any licence; it names none on GitLab.com, where the
// subscription is the top-level namespace's, whose plan the namespace
// reads. Only a plan read as free answers true: a lookup GitLab refuses or
// does not find leaves the mint to answer for itself, so a token the
// lookup cannot reach is judged by GitLab's refusal, as on a paid tier.
//
// ref: https://docs.gitlab.com/api/metadata/ "plan ... null where subscriptions are scoped for each namespace rather than for an instance, such as GitLab.com"
// ref: https://docs.gitlab.com/api/namespaces/ "plan: Subscription plan of the namespace"
func freeTier(ctx context.Context, c *gitlab.Client, namespace string) (bool, error) {
	var meta struct {
		Plan *string `json:"plan"`
	}
	if found, err := get(ctx, c, "metadata", &meta); err != nil || !found || meta.Plan != nil {
		return false, err
	}
	top, _, _ := strings.Cut(namespace, "/")
	var ns struct {
		Plan string `json:"plan"`
	}
	found, err := get(ctx, c, "namespaces/"+gitlab.PathEscape(top), &ns)
	return found && ns.Plan == freePlan, err
}

// get decodes the answer to a GET of u into v, reporting false for a
// route GitLab refuses or does not find; a rate limit, or a host that
// fails or does not answer, is an error.
func get(ctx context.Context, c *gitlab.Client, u string, v any) (bool, error) {
	req, err := c.NewRequest(http.MethodGet, u, nil, []gitlab.RequestOptionFunc{gitlab.WithContext(ctx)})
	if err != nil {
		return false, fmt.Errorf("gitlab: %s: %w", u, err)
	}
	resp, err := c.Do(req, v)
	if err == nil {
		return true, nil
	}
	err = classify(resp, err, u)
	var limited *port.RateLimited
	if errors.Is(err, kernel.ErrUnavailable) || errors.As(err, &limited) {
		return false, err
	}
	return false, nil
}

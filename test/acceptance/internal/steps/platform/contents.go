package platform

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/pkg/client/operator"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// contentsSteps are the steps of an organization's contents on the
// operator API: the listing, which keeps each item's ID as {<kind>:<name>}
// for later steps, and the deletion of what it listed.
type contentsSteps struct {
	w *harness.World
	// org and listed are the organization the last listing read and
	// every item it named, in its order.
	org    string
	listed []listedItem
}

// listedItem is one stack or integration a listing named.
type listedItem struct{ kind, id, name string }

func (c *contentsSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the contents of "([a-z-]+)" listed one account a page through ([AB]) with token "(\w+)" are "([^"]*)"$`,
		c.list)
	sc.Step(`^token "(\w+)" deletes the listed (integrations|stacks) through ([AB]), each answering 204 and then a 404 problem "not-found"$`,
		c.deleteListed)
}

// list reads every page of the organization's contents, one account a
// page, and checks them against want: each account as
// "<slug>: <kind> <name>, ...", the accounts joined by "; ", with each
// {name} resolved.
func (c *contentsSteps) list(ctx context.Context, org, replica, token, want string) error {
	cl, err := c.w.Client(replica, c.w.Tokens[token])
	if err != nil {
		return err
	}
	one := int32(1)
	params := &operator.OrganizationContentsParams{Limit: &one}
	var accounts []string
	c.org, c.listed = org, nil
	for {
		resp, err := cl.Operator.OrganizationContentsWithResponse(ctx, org, params)
		if err != nil {
			return fmt.Errorf("list the contents of %s: %w", org, err)
		}
		if resp.JSON200 == nil || len(resp.JSON200.Items) > 1 {
			return fmt.Errorf("%w: the contents of %s answered %d %s", harness.ErrStep, org, resp.StatusCode(), resp.Body)
		}
		for _, a := range resp.JSON200.Items {
			var items []string
			for _, i := range append(a.Stacks, a.Integrations...) {
				items = append(items, string(i.Kind)+" "+i.Name)
				c.listed = append(c.listed, listedItem{kind: string(i.Kind), id: i.Id, name: i.Name})
				c.w.IDs[string(i.Kind)+":"+i.Name] = i.Id
			}
			accounts = append(accounts, a.Slug+": "+strings.Join(items, ", "))
		}
		if resp.JSON200.NextCursor == nil {
			break
		}
		params.Cursor = resp.JSON200.NextCursor
	}
	if got, want := strings.Join(accounts, "; "), c.w.Resolve(want); got != want {
		return fmt.Errorf("%w: the contents of %s are %q, want %q", harness.ErrStep, org, got, want)
	}
	return nil
}

// deleteListed deletes each listed integration, or each listed stack,
// through the operator API of the organization the listing read, and
// reads each deletion back as a 404 by deleting it again.
func (c *contentsSteps) deleteListed(ctx context.Context, token, what, replica string) error {
	cl, err := c.w.Client(replica, c.w.Tokens[token])
	if err != nil {
		return err
	}
	org := c.org
	for _, i := range c.listed {
		if (i.kind == "stack") != (what == "stacks") {
			continue
		}
		for _, status := range []int{http.StatusNoContent, http.StatusNotFound} {
			var r *http.Response
			var body []byte
			if i.kind == "stack" {
				resp, err := cl.Operator.OrganizationStackDeleteWithResponse(ctx, org, i.id)
				if err != nil {
					return fmt.Errorf("delete the stack %s: %w", i.name, err)
				}
				r, body = resp.HTTPResponse, resp.Body
			} else {
				resp, err := cl.Operator.OrganizationIntegrationDeleteWithResponse(ctx, org,
					operator.OrganizationIntegrationDeleteParamsKind(i.kind), i.id)
				if err != nil {
					return fmt.Errorf("delete the %s integration %s: %w", i.kind, i.name, err)
				}
				r, body = resp.HTTPResponse, resp.Body
			}
			act := fmt.Sprintf("deleting the %s %s", i.kind, i.name)
			if status == http.StatusNotFound {
				if err := operatorProblem(r, body, act+" again", "404", "not-found", ""); err != nil {
					return err
				}
			} else if r.StatusCode != status {
				return fmt.Errorf("%w: %s answered %d %s", harness.ErrStep, act, r.StatusCode, body)
			}
		}
	}
	return nil
}

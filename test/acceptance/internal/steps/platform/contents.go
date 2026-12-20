package platform

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/pkg/sdk"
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
	page := cl.OrganizationContents(org, 1)
	var accounts []string
	var cursor *string
	c.org, c.listed = org, nil
	for {
		items, next, err := page(ctx, cursor)
		if err != nil {
			return fmt.Errorf("%w: list the contents of %s: %w", harness.ErrStep, org, err)
		}
		if len(items) > 1 {
			return fmt.Errorf("%w: a page of the contents of %s held %d accounts, want 1", harness.ErrStep, org, len(items))
		}
		for _, a := range items {
			var items []string
			for _, i := range append(a.Stacks, a.Integrations...) {
				items = append(items, string(i.Kind)+" "+i.Name)
				c.listed = append(c.listed, listedItem{kind: string(i.Kind), id: i.Id, name: i.Name})
				c.w.IDs[string(i.Kind)+":"+i.Name] = i.Id
			}
			accounts = append(accounts, a.Slug+": "+strings.Join(items, ", "))
		}
		if next == nil || *next == "" {
			break
		}
		cursor = next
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
		act := fmt.Sprintf("deleting the %s %s", i.kind, i.name)
		if err := cl.DeleteOrganizationItem(ctx, org, i.kind, i.id); err != nil {
			return fmt.Errorf("%w: %s: %w", harness.ErrStep, act, err)
		}
		err := cl.DeleteOrganizationItem(ctx, org, i.kind, i.id)
		if err == nil {
			return fmt.Errorf("%w: %s again answered 204, want a 404 problem %q", harness.ErrStep, act, "not-found")
		}
		if p, ok := sdk.AsProblem(err); !ok || p.Status != http.StatusNotFound || p.Slug() != "not-found" {
			return fmt.Errorf("%w: %s again answered %w, want a 404 problem %q", harness.ErrStep, act, err, "not-found")
		}
	}
	return nil
}

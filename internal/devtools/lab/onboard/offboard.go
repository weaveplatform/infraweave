package onboard

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/pkg/client/api"
)

// readyInterval is the wait between readiness probes.
const readyInterval = 5 * time.Second

// Offboarded is what offboarding read back as absent, each as its kind
// and ID or slug.
type Offboarded struct {
	Absent []string `json:"absent"`
	// Revoked are the limit grants removed before their organization was
	// deleted, each as the limit and the organization's slug.
	Revoked []string `json:"revoked,omitempty"`
	// Leftovers are the stacks, contexts and integrations whose names carry
	// ScenarioPrefix that offboarding found and deleted, each as its kind,
	// its name and the account it was in.
	Leftovers []string `json:"leftovers,omitempty"`
}

// ErrLeftovers fails an offboarding that found stacks, contexts or
// integrations a gherkin feature scenario's cleanup left behind. Offboarding deletes
// them first and fails only once everything else is gone too, so the
// teardown is complete and the leak is still reported.
var ErrLeftovers = errors.New("gherkin feature scenarios left stacks, contexts or integrations behind")

// Offboard removes what record says onboarding created, and reads each
// removal back as 404. For each organization whose provider was enabled
// it signs the test user in, and in each account lists the stacks, the
// contexts and the Azure and AWS integrations whose names carry
// ScenarioPrefix, hands everything found so far to
// Config.RecordLeftovers, then deletes those stacks, then those contexts,
// then those integrations, then the run space and every key the record
// names. Then the operator deletes each organization, after
// revoking the limit the record says onboarding granted it. Anything the
// record lacks, onboarding never created; whatever is already absent
// counts as done, so a repeated offboarding passes. Any other answer
// fails: a stack that refuses its deletion, such as one with an active
// run, fails naming the stack, a run space that still holds what a run
// created refuses its deletion, and the caller keeps the journal. A
// refused deletion's error carries the platform's reason. An
// offboarding that deleted any leftover fails with ErrLeftovers, naming
// each, after the organizations are gone.
func Offboard(ctx context.Context, c Config, record Record) (Offboarded, error) {
	var done Offboarded
	ob := c.browser()
	token, err := operatorToken(ctx, ob, c.Secrets)
	if err != nil {
		return done, err
	}
	for i := range record.Organizations {
		org := &record.Organizations[i]
		a, err := ob.call("organization read", func() (*http.Response, error) {
			return ob.operator.Organization(ctx, org.Slug, bearer(token))
		}, http.StatusOK, http.StatusNotFound)
		if err != nil {
			return done, err
		}
		if a.status == http.StatusNotFound || !org.Enabled || org.Provider == "" {
			continue
		}
		runSpace := ""
		if i == 0 {
			runSpace = record.RunSpaceID
		}
		if err := c.offboardMembers(ctx, org, runSpace, &done); err != nil {
			return done, err
		}
	}
	for _, org := range record.Organizations {
		if e := org.Entitlement; e != nil && e.Limit != "" {
			a, err := ob.call(e.Limit+" revoke", func() (*http.Response, error) {
				return ob.operator.OrganizationLimitRevoke(ctx, org.Slug, e.Limit, bearer(token))
			}, http.StatusOK, http.StatusNotFound)
			if err != nil {
				return done, err
			}
			if a.status == http.StatusOK {
				done.Revoked = append(done.Revoked, e.Limit+" "+org.Slug)
			}
		}
		if _, err := ob.call("organization delete", func() (*http.Response, error) {
			return ob.operator.OrganizationDelete(ctx, org.Slug, bearer(token))
		}, http.StatusOK, http.StatusNoContent, http.StatusNotFound); err != nil {
			return done, err
		}
		if _, err := ob.call("organization readback", func() (*http.Response, error) {
			return ob.operator.Organization(ctx, org.Slug, bearer(token))
		}, http.StatusNotFound); err != nil {
			return done, err
		}
		done.Absent = append(done.Absent, "organization "+org.Slug)
	}
	if len(done.Leftovers) > 0 {
		return done, fmt.Errorf("%w: %s", ErrLeftovers, strings.Join(done.Leftovers, ", "))
	}
	return done, nil
}

// offboardMembers signs the test user in to org and, in each account the
// record names, removes what gherkin feature scenarios left, then the run
// space and the keys, adding each to done. An account without keys or the
// run space is skipped: no tenant could create anything in it.
func (c *Config) offboardMembers(ctx context.Context, org *Organization, runSpace string, done *Offboarded) error {
	b := c.browser()
	if err := b.signIn(ctx, signInURL(b, org, ""), c.Secrets.UserEmail, c.Secrets.UserPassword); err != nil {
		return err
	}
	for i, account := range org.Accounts {
		if account.ID == "" || (len(account.Keys) == 0 && (i != 0 || runSpace == "")) {
			continue
		}
		if _, err := switchAccount(ctx, b, account.Slug); err != nil {
			return err
		}
		if err := c.removeLeftovers(ctx, b, account.Slug, done); err != nil {
			return err
		}
		if i == 0 && runSpace != "" {
			if err := remove(b, "run space", func() (*http.Response, error) {
				return b.api.SpaceDelete(ctx, runSpace, nil)
			}, func() (*http.Response, error) { return b.api.Space(ctx, runSpace) }); err != nil {
				return err
			}
			done.Absent = append(done.Absent, "space "+runSpace)
		}
		names := make([]string, 0, len(account.Keys))
		for name := range account.Keys {
			names = append(names, name)
		}
		sort.Strings(names)
		// The controller's key goes first: it is the one a still-running
		// pool would use.
		if i := slices.Index(names, WorkerPoolController); i > 0 {
			names = append([]string{WorkerPoolController}, slices.Delete(names, i, i+1)...)
		}
		for _, name := range names {
			id := account.Keys[name]
			if err := remove(b, name+" key", func() (*http.Response, error) {
				return b.api.ApiKeyDelete(ctx, id, nil)
			}, func() (*http.Response, error) { return b.api.ApiKey(ctx, id) }); err != nil {
				return err
			}
			done.Absent = append(done.Absent, "key "+id)
		}
	}
	return nil
}

// leftoverKind is a kind a gherkin feature scenario creates that
// offboarding deletes before the run space: its name in steps and
// records, and its list, delete and read routes in an account session.
type leftoverKind struct {
	name      string
	list      func(ctx context.Context, b *browser, cursor *string) (*http.Response, error)
	del, read func(ctx context.Context, b *browser, id string) (*http.Response, error)
}

// leftoverKinds are in the order offboarding deletes them. Stacks go
// first: a stack's deletion also deletes its AWS and Azure attachments
// and its Google Cloud integration with that integration's service
// account, which belongs to the stack and has no name or list of its own,
// so no integration is attached when its own deletion comes. Contexts
// follow the stacks, since the platform refuses to delete a context a
// stack is attached to, and precede the run space, which refuses its
// deletion while it holds one.
var leftoverKinds = []leftoverKind{
	{
		name: "stack",
		list: func(ctx context.Context, b *browser, cursor *string) (*http.Response, error) {
			return b.api.Stacks(ctx, &api.StacksParams{Cursor: cursor})
		},
		del: func(ctx context.Context, b *browser, id string) (*http.Response, error) {
			return b.api.StackDelete(ctx, id, nil)
		},
		read: func(ctx context.Context, b *browser, id string) (*http.Response, error) { return b.api.Stack(ctx, id) },
	},
	{
		name: "context",
		list: func(ctx context.Context, b *browser, cursor *string) (*http.Response, error) {
			return b.api.Contexts(ctx, &api.ContextsParams{Cursor: cursor})
		},
		del: func(ctx context.Context, b *browser, id string) (*http.Response, error) {
			return b.api.ContextDelete(ctx, id, nil)
		},
		read: func(ctx context.Context, b *browser, id string) (*http.Response, error) {
			return b.api.Context(ctx, id)
		},
	},
	{
		name: "azure integration",
		list: func(ctx context.Context, b *browser, cursor *string) (*http.Response, error) {
			return b.api.AzureIntegrations(ctx, &api.AzureIntegrationsParams{Cursor: cursor})
		},
		del: func(ctx context.Context, b *browser, id string) (*http.Response, error) {
			return b.api.AzureIntegrationDelete(ctx, id, nil)
		},
		read: func(ctx context.Context, b *browser, id string) (*http.Response, error) {
			return b.api.AzureIntegration(ctx, id)
		},
	},
	{
		name: "aws integration",
		list: func(ctx context.Context, b *browser, cursor *string) (*http.Response, error) {
			return b.api.AwsIntegrations(ctx, &api.AwsIntegrationsParams{Cursor: cursor})
		},
		del: func(ctx context.Context, b *browser, id string) (*http.Response, error) {
			return b.api.AwsIntegrationDelete(ctx, id, nil)
		},
		read: func(ctx context.Context, b *browser, id string) (*http.Response, error) {
			return b.api.AwsIntegration(ctx, id)
		},
	},
}

// named is the part of a listed stack, context or integration offboarding
// and the leftover check read; Space is the space of a stack or a
// context.
type named struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Space string `json:"space"`
}

// removeLeftovers lists every leftover kind in b's account session, adds
// what it found to done.Leftovers and hands the whole list to
// RecordLeftovers before it deletes anything, so a cleanup never removes
// a leak no record names. Then it deletes each, kind by kind, reading it
// back as 404; one already gone counts as done.
func (c *Config) removeLeftovers(ctx context.Context, b *browser, account string, done *Offboarded) error {
	found := make([][]named, len(leftoverKinds))
	for i, k := range leftoverKinds {
		items, err := listLeftovers(ctx, b, k)
		if err != nil {
			return err
		}
		found[i] = items
		for _, item := range items {
			done.Leftovers = append(done.Leftovers, k.name+" "+item.Name+" in "+account)
		}
	}
	if c.RecordLeftovers != nil {
		if err := c.RecordLeftovers(append([]string{}, done.Leftovers...)); err != nil {
			return fmt.Errorf("record the leftovers: %w", err)
		}
	}
	for i, k := range leftoverKinds {
		for _, item := range found[i] {
			if err := remove(b, k.name, func() (*http.Response, error) { return k.del(ctx, b, item.ID) },
				func() (*http.Response, error) { return k.read(ctx, b, item.ID) }); err != nil {
				return fmt.Errorf("%s %s in %s: %w", k.name, item.Name, account, err)
			}
			done.Absent = append(done.Absent, k.name+" "+item.ID)
		}
	}
	return nil
}

// listLeftovers reads every page of k in b's account session and returns
// those whose names carry ScenarioPrefix.
func listLeftovers(ctx context.Context, b *browser, k leftoverKind) ([]named, error) {
	all, err := listNamed(b, k.name+" list", func(cursor *string) (*http.Response, error) { return k.list(ctx, b, cursor) })
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(item named) bool { return !strings.HasPrefix(item.Name, ScenarioPrefix) }), nil
}

// listNamed reads every page list answers for step.
func listNamed(b *browser, step string, list func(cursor *string) (*http.Response, error)) ([]named, error) {
	var all []named
	var cursor *string
	for {
		a, err := b.call(step, func() (*http.Response, error) { return list(cursor) }, http.StatusOK)
		if err != nil {
			return nil, err
		}
		var page struct {
			Items      []named `json:"items"`
			NextCursor *string `json:"nextCursor"`
		}
		if err := a.decode(step, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == nil || *page.NextCursor == "" {
			return all, nil
		}
		cursor = page.NextCursor
	}
}

// remove deletes what step names, accepting one already gone, and reads
// it back as 404. A refused deletion keeps the platform's reason.
func remove(b *browser, step string, del, read func() (*http.Response, error)) error {
	if _, err := b.explained(step+" delete", del, http.StatusOK, http.StatusNoContent, http.StatusNotFound); err != nil {
		return err
	}
	_, err := b.call(step+" readback", read, http.StatusNotFound)
	return err
}

// WaitReady waits until the platform's public listener and its identity
// provider answer their discovery documents through verified TLS, so a
// certificate the cloud is still issuing reads as not yet ready, or
// refuses once deadline passes.
func WaitReady(ctx context.Context, c Config, deadline time.Time) error {
	c.unsent = -1 // readiness waits out an unresolved hostname to its own deadline
	b := c.browser()
	for _, u := range []string{
		b.origin + "/.well-known/openid-configuration",
		strings.TrimRight(c.Platform.Issuer, "/") + "/.well-known/openid-configuration",
	} {
		for {
			if _, err := b.get(ctx, "platform readiness", u, http.StatusOK); err == nil {
				break
			}
			if !b.clock.now().Before(deadline) {
				return refused("platform readiness")
			}
			if err := b.clock.sleep(ctx, readyInterval); err != nil {
				return refused("platform readiness")
			}
		}
	}
	return nil
}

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
	// Leftovers are what gherkin feature scenarios left that offboarding
	// found and deleted, each as its kind, its name and the account it was
	// in.
	Leftovers []string `json:"leftovers,omitempty"`
}

// ErrLeftovers fails an offboarding that found resources a gherkin
// feature scenario's cleanup left behind. Offboarding deletes
// them first and fails only once everything else is gone too, so the
// teardown is complete and the leak is still reported.
var ErrLeftovers = errors.New("gherkin feature scenarios left resources behind")

// Offboard removes what record says onboarding created, and reads each
// removal back as 404. For each organization whose provider was enabled
// it signs the test user in, and in each account lists every kind
// that keeps a space from being deleted, taking the members in the run
// space or below it and those elsewhere whose names carry ScenarioPrefix
// or RelyingPartyPrefix, and the spaces likewise, hands everything found
// so far to Config.RecordLeftovers, then deletes them, those that use
// others first, then the run space and every key the record names.
// Then the operator deletes each organization, after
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
		inAccount := ""
		if i == 0 {
			inAccount = runSpace
		}
		if err := c.removeLeftovers(ctx, b, account.Slug, inAccount, done); err != nil {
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

// removeLeftovers lists every leftover kind in b's account session, adds
// what it found to done.Leftovers and hands the whole list to
// RecordLeftovers before it deletes anything, so a cleanup never removes
// a leak no record names. Then it deletes each, kind by kind, reading it
// back as 404; one already gone counts as done.
func (c *Config) removeLeftovers(ctx context.Context, b *browser, account, runSpace string, done *Offboarded) error {
	spaces, err := listSpaces(ctx, b)
	if err != nil {
		return err
	}
	tree := newSpaceTree(spaces, runSpace)
	found := make([][]named, len(leftoverKinds))
	for i, k := range leftoverKinds {
		items, err := listLeftovers(ctx, b, k, tree)
		if err != nil {
			return err
		}
		found[i] = items
		for _, item := range items {
			done.Leftovers = append(done.Leftovers, k.name+" "+item.called()+" in "+account)
		}
	}
	left := tree.left()
	for _, s := range left {
		done.Leftovers = append(done.Leftovers, "space "+s.Name+" in "+account)
	}
	if c.RecordLeftovers != nil {
		if err := c.RecordLeftovers(append([]string{}, done.Leftovers...)); err != nil {
			return fmt.Errorf("record the leftovers: %w", err)
		}
	}
	for i, k := range leftoverKinds {
		for _, item := range found[i] {
			if err := remove(b, k.name, func() (*http.Response, error) { return k.del(ctx, b, item) },
				func() (*http.Response, error) { return k.read(ctx, b, item) }); err != nil {
				return fmt.Errorf("%s %s in %s: %w", k.name, item.called(), account, err)
			}
			done.Absent = append(done.Absent, k.name+" "+item.ID)
		}
	}
	for _, s := range left {
		if err := remove(b, "space", func() (*http.Response, error) { return b.api.SpaceDelete(ctx, s.Id, nil) },
			func() (*http.Response, error) { return b.api.Space(ctx, s.Id) }); err != nil {
			return fmt.Errorf("space %s in %s: %w", s.Name, account, err)
		}
		done.Absent = append(done.Absent, "space "+s.Id)
	}
	return nil
}

// listLeftovers reads every page of k in b's account session and returns
// those a gherkin feature scenario left: the ones it named, and the ones in
// the run space or below it.
func listLeftovers(ctx context.Context, b *browser, k leftoverKind, tree spaceTree) ([]named, error) {
	all, err := k.members(ctx, b, k.name+" list")
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(item named) bool {
		return !scenarios(item.called()) && !tree.holds(k, item)
	}), nil
}

// members reads every page of k's list, and each member the list only names.
func (k leftoverKind) members(ctx context.Context, b *browser, step string, as ...api.RequestEditorFn) ([]named, error) {
	all, err := listNamed(b, step, func(cursor *string) (*http.Response, error) { return k.list(ctx, b, cursor, as...) })
	if err != nil || k.whole == nil {
		return all, err
	}
	for i, item := range all {
		a, err := b.call(step, func() (*http.Response, error) { return k.whole(ctx, b, item.ID, as...) }, http.StatusOK)
		if err != nil {
			return nil, err
		}
		if err := a.decode(step, &all[i]); err != nil {
			return nil, err
		}
	}
	return all, nil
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
			// A search answers these in their place.
			Edges []struct {
				Node named `json:"node"`
			} `json:"edges"`
			PageInfo struct {
				EndCursor   string `json:"endCursor"`
				HasNextPage bool   `json:"hasNextPage"`
			} `json:"pageInfo"`
		}
		if err := a.decode(step, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		for _, e := range page.Edges {
			all = append(all, e.Node)
		}
		if page.PageInfo.HasNextPage {
			page.NextCursor = &page.PageInfo.EndCursor
		}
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
// refuses once deadline passes. They must answer for the whole of c.Steady,
// each time on a new connection, since a load balancer that has just taken up
// its certificate can answer one connection and drop the next.
func WaitReady(ctx context.Context, c Config, deadline time.Time) error {
	c.unsent = -1 // every failure counts, and the wait is bounded by its own deadline
	c.fresh = true
	b := c.browser()
	answered := func() bool {
		for _, origin := range []string{b.origin, strings.TrimRight(c.Platform.Issuer, "/")} {
			if _, err := b.get(ctx, "platform readiness", origin+"/.well-known/openid-configuration", http.StatusOK); err != nil {
				return false
			}
		}
		return true
	}
	var since time.Time
	for {
		ok, now := answered(), b.clock.now()
		switch {
		case !ok:
			since = time.Time{}
		case since.IsZero():
			since = now
		}
		if ok && now.Sub(since) >= c.Steady {
			return nil
		}
		if !now.Before(deadline) || b.clock.sleep(ctx, readyInterval) != nil {
			return refused("platform readiness")
		}
	}
}

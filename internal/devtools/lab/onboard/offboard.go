package onboard

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/pkg/client/operator"
)

// readyInterval is the wait between readiness probes.
const readyInterval = 5 * time.Second

// Offboarded is what offboarding read back as absent, each as its kind
// and ID or slug.
type Offboarded struct {
	Absent []string `json:"absent"`
}

// Offboard removes what record says onboarding created, and reads each
// removal back as 404. For each organization whose provider was enabled
// it signs the test user in, and in each account deletes the run space and
// then every key the record names. Then the operator deletes each
// organization. Anything the record lacks, onboarding never created; an
// organization already absent is skipped, so a repeated offboarding
// passes. Any other answer fails: a run space that still holds what a
// suite created refuses its deletion, and the caller keeps the journal.
func Offboard(ctx context.Context, c Config, record Record) (Offboarded, error) {
	var done Offboarded
	ob := c.browser()
	token, err := operatorToken(ctx, ob, c.Secrets)
	if err != nil {
		return done, err
	}
	existing, done, err := readOwnedOrganizations(ctx, ob, token, "organization read", record.Organizations)
	if err != nil {
		return done, err
	}
	for i := range existing {
		org := &existing[i]
		if !org.Enabled || org.Provider == "" {
			continue
		}
		runSpace := ""
		if org.Slug == record.Organizations[0].Slug {
			runSpace = record.RunSpaceID
		}
		absent, err := c.offboardMembers(ctx, org, runSpace)
		done.Absent = append(done.Absent, absent...)
		if err != nil {
			return done, err
		}
	}
	absent, err := deleteOrganizations(ctx, ob, token, existing)
	done.Absent = append(done.Absent, absent...)
	return done, err
}

// RecoverOffboard verifies the run organizations through the dedicated
// platform's operator API, then deletes them and reads back absence. The
// platform schedules their accounts for purging as part of organization
// deletion. Recovery can run after the original runner's Dex has stopped.
func RecoverOffboard(ctx context.Context, c Config, owner string, record Record) (Offboarded, error) {
	var done Offboarded
	if journal.CheckOwner(owner) != nil || len(record.Organizations) == 0 || len(record.Organizations) > 2 ||
		record.Organizations[0].Slug != OrganizationSlug(owner) ||
		len(record.Organizations) == 2 && record.Organizations[1].Slug != OtherOrganizationSlug(owner) {
		return done, refused("verify the recovery organizations")
	}
	ob := c.browser()
	token, err := operatorToken(ctx, ob, c.Secrets)
	if err != nil {
		return done, err
	}
	existing, done, err := readOwnedOrganizations(ctx, ob, token, "recovery organization read", record.Organizations)
	if err != nil {
		return done, err
	}
	absent, err := deleteOrganizations(ctx, ob, token, existing)
	done.Absent = append(done.Absent, absent...)
	return done, err
}

func readOwnedOrganizations(ctx context.Context, ob *browser, token, step string, orgs []Organization) ([]Organization, Offboarded, error) {
	var done Offboarded
	var existing []Organization
	for _, org := range orgs {
		answer, err := ob.call(step, func() (*http.Response, error) {
			return ob.operator.Organization(ctx, org.Slug, bearer(token))
		}, http.StatusOK, http.StatusNotFound)
		if err != nil {
			return nil, done, err
		}
		if answer.status == http.StatusNotFound {
			done.Absent = append(done.Absent, "organization "+org.Slug)
			continue
		}
		var remote operator.Organization
		if err := answer.decode(step, &remote); err != nil {
			return nil, done, err
		}
		if remote.Slug != org.Slug || !ulid.MatchString(remote.Id) ||
			org.ID != "" && remote.Id != org.ID || org.ID == "" && remote.Name != "infraweave lab "+org.Slug {
			return nil, done, refused("verify the recorded organization identity")
		}
		existing = append(existing, org)
	}
	return existing, done, nil
}

func deleteOrganizations(ctx context.Context, ob *browser, token string, orgs []Organization) ([]string, error) {
	var absent []string
	for _, org := range orgs {
		if _, err := ob.call("organization delete", func() (*http.Response, error) {
			return ob.operator.OrganizationDelete(ctx, org.Slug, bearer(token))
		}, http.StatusOK, http.StatusNoContent, http.StatusNotFound); err != nil {
			return absent, err
		}
		if _, err := ob.call("organization readback", func() (*http.Response, error) {
			return ob.operator.Organization(ctx, org.Slug, bearer(token))
		}, http.StatusNotFound); err != nil {
			return absent, err
		}
		absent = append(absent, "organization "+org.Slug)
	}
	return absent, nil
}

// offboardMembers signs the test user in to org and removes the run space
// and the keys of each account the record names.
func (c *Config) offboardMembers(ctx context.Context, org *Organization, runSpace string) ([]string, error) {
	b := c.browser()
	if err := b.signIn(ctx, signInURL(b, org, ""), c.Secrets.UserEmail, c.Secrets.UserPassword); err != nil {
		return nil, err
	}
	var absent []string
	for i, account := range org.Accounts {
		if account.ID == "" || (len(account.Keys) == 0 && (i != 0 || runSpace == "")) {
			continue
		}
		if _, err := switchAccount(ctx, b, account.Slug); err != nil {
			return absent, err
		}
		if i == 0 && runSpace != "" {
			if err := remove(b, "run space", func() (*http.Response, error) {
				return b.api.SpaceDelete(ctx, runSpace, nil)
			}, func() (*http.Response, error) { return b.api.Space(ctx, runSpace) }); err != nil {
				return absent, err
			}
			absent = append(absent, "space "+runSpace)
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
				return absent, err
			}
			absent = append(absent, "key "+id)
		}
	}
	return absent, nil
}

// remove deletes what step names, accepting one already gone, and reads
// it back as 404.
func remove(b *browser, step string, del, read func() (*http.Response, error)) error {
	if _, err := b.call(step+" delete", del, http.StatusOK, http.StatusNoContent, http.StatusNotFound); err != nil {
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

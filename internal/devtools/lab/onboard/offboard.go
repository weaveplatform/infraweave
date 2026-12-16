package onboard

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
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
}

// Offboard removes what record says onboarding created, and reads each
// removal back as 404. For each organization whose provider was enabled
// it signs the test user in, and in each account deletes the run space and
// then every key the record names. Then the operator deletes each
// organization, after revoking the limit the record says onboarding
// granted it. Anything the record lacks, onboarding never created; an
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
		absent, err := c.offboardMembers(ctx, org, runSpace)
		done.Absent = append(done.Absent, absent...)
		if err != nil {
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
	return done, nil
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

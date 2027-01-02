package integration

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// LegacyInput is what a stack's legacy AWS role sets.
type LegacyInput struct {
	RoleARN    string
	Region     *string
	Duration   *int32
	Worker     bool
	ExternalID string
}

// legacyName is the name of the legacy integration bound to stack, unique
// to the stack's ULID, since an integration's name is unique in its
// account.
func legacyName(stack kernel.ULID) string { return "legacy-aws-role-" + stack.String() }

// Legacy reads the legacy integration bound to p's account's stack slug,
// with the stack; found is false when it has none.
func (s *Service) Legacy(ctx context.Context, p kernel.Principal, slug string) (Integration, stacksapi.Stack, bool, error) {
	st, err := s.stack(ctx, p.AccountID, slug)
	if err != nil {
		return Integration{}, st, false, err
	}
	i, err := s.store.Legacy(ctx, p.AccountID, st.ID)
	if errors.Is(err, ErrNotFound) {
		return Integration{}, st, false, nil
	}
	return i, st, err == nil, err //nolint:wrapcheck // the store names the read
}

// SetLegacy sets the stack slug's legacy AWS role from in: an integration
// bound to that stack, in its space, attached for read and write, which
// it creates the first time and changes after. The role's trust policy is
// tested with the legacy external ID when the server assumes it. The
// route has decided STACK_AWS_INTEGRATION_ATTACH in the stack's space; its
// refusals point into stackIntegrationAwsCreate's body.
func (s *Service) SetLegacy(ctx context.Context, p kernel.Principal, slug string, in LegacyInput) (Integration, stacksapi.Stack, error) {
	st, err := s.stack(ctx, p.AccountID, slug)
	if err != nil {
		return Integration{}, st, err
	}
	full := Input{
		Name: legacyName(st.ID), RoleARN: in.RoleARN, Region: in.Region, Duration: in.Duration,
		Worker: in.Worker, ExternalID: in.ExternalID,
	}
	duration, err := check("", full)
	if err != nil {
		return Integration{}, st, err
	}
	probe := Integration{
		Account: p.AccountID, ID: kernel.NewULID(), Legacy: true, RoleARN: in.RoleARN,
		Region: in.Region, Worker: in.Worker,
	}
	if err := s.trust(ctx, probe, st, true, true, "/roleArn"); err != nil {
		return Integration{}, st, err
	}
	var i Integration
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if err := s.holdStack(ctx, st); err != nil {
			return err
		}
		now := s.now()
		old, err := s.store.Legacy(ctx, p.AccountID, st.ID)
		switch {
		case errors.Is(err, ErrNotFound):
			i = Integration{
				Account: p.AccountID, ID: kernel.NewULID(), Legacy: true, CreatedAt: now,
				UpdatedAt: now, Version: 1,
			}
			apply(&i, st.Space, duration, full)
			if err := s.store.Create(ctx, i); err != nil {
				return err //nolint:wrapcheck // the store names the write
			}
			if err := s.store.Attach(ctx, Attachment{
				Account: p.AccountID, ID: kernel.NewULID(), Integration: i.ID, Stack: st.ID,
				Read: true, Write: true, CreatedAt: now,
			}); err != nil {
				return err //nolint:wrapcheck // as above
			}
			return s.audit(ctx, p, ActionCreate, "CREATE", i, &st, in)
		case err != nil:
			return err //nolint:wrapcheck // the store names the read
		}
		if i, err = s.store.Get(ctx, p.AccountID, old.ID, Update); err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		apply(&i, i.Space, duration, full)
		i.Version++
		i.UpdatedAt = now
		if err := s.store.Write(ctx, i); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.audit(ctx, p, ActionUpdate, "UPDATE", i, &st, in)
	})
	return i, st, err //nolint:wrapcheck // each step in the transaction names itself
}

// DeleteLegacy deletes the stack slug's legacy AWS role and answers it as
// it was; found is false when the stack has none, which deletes nothing.
// The route has decided STACK_AWS_INTEGRATION_DETACH in the stack's space.
func (s *Service) DeleteLegacy(ctx context.Context, p kernel.Principal, slug string) (Integration, bool, error) {
	st, err := s.stack(ctx, p.AccountID, slug)
	if err != nil {
		return Integration{}, false, err
	}
	var i Integration
	var found bool
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		old, err := s.store.Legacy(ctx, p.AccountID, st.ID)
		if errors.Is(err, ErrNotFound) {
			return nil
		} else if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if i, err = s.store.Get(ctx, p.AccountID, old.ID, Update); err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		found = true
		if err := s.store.Delete(ctx, p.AccountID, i.ID); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.audit(ctx, p, ActionDelete, "DELETE", i, &st, nil)
	})
	return i, found, err //nolint:wrapcheck // each step in the transaction names itself
}

// LegacyPolicy is the trust policy statement of the stack st's legacy AWS
// role, and the AWS console's link to create such a role, both naming the
// installation's AWS account and the legacy external ID; both are empty
// when the installation holds no AWS credentials.
func (s *Service) LegacyPolicy(ctx context.Context, st stacksapi.Stack) (string, string, error) {
	installation, err := s.roles.CallerAccount(ctx)
	if errors.Is(err, ErrUnsupported) {
		return "", "", nil
	} else if err != nil {
		return "", "", err //nolint:wrapcheck // the adapter's errors are the answers
	}
	account, err := s.accounts.Slug(ctx, st.Account)
	if err != nil {
		return "", "", err //nolint:wrapcheck // the access domain names the read
	}
	statement, link := legacyPolicy(installation, account, st.Slug)
	return statement, link, nil
}

// legacyPolicy is the trust policy statement of the legacy AWS role of the
// stack whose slug is stack, in the account whose slug is account, and the
// AWS console's link to create it, both naming the AWS account
// installation.
func legacyPolicy(installation, account, stack string) (string, string) {
	ext := LegacyExternalID(account, stack)
	link := "https://console.aws.amazon.com/iam/home#/roles$new?step=type&roleType=crossAccount" +
		"&accountID=" + url.QueryEscape(installation) + "&externalID=" + url.QueryEscape(ext)
	return PolicyStatement(installation, ext), link
}

// LegacyAws are the legacy AWS roles of acct's stacks, an entry for each,
// with the trust policy statement and link of a role a stack does not yet
// have.
func (s *Service) LegacyAws(ctx context.Context, acct kernel.AccountID, stacks []stacksapi.Stack) (map[kernel.ULID]stacksapi.LegacyAws, error) {
	out := make(map[kernel.ULID]stacksapi.LegacyAws, len(stacks))
	if len(stacks) == 0 {
		return out, nil
	}
	ids := make([]kernel.ULID, len(stacks))
	for n, st := range stacks {
		ids[n] = st.ID
	}
	attached, err := s.store.Attachments(ctx, acct, ids, true)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	integrations := map[kernel.ULID]Integration{}
	if named := attachedIntegrations(attached); len(named) > 0 {
		if integrations, err = s.store.ByIDs(ctx, acct, named); err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
	}
	installation, account := s.installation(ctx), ""
	if installation != "" {
		if account, err = s.accounts.Slug(ctx, acct); err != nil {
			return nil, err //nolint:wrapcheck // the access domain names the read
		}
	}
	for _, st := range stacks {
		var v stacksapi.LegacyAws
		for _, a := range attached[st.ID] {
			if i := integrations[a.Integration]; i.Legacy {
				v = stacksapi.LegacyAws{
					RoleARN: i.RoleARN, Region: i.Region, Duration: i.Duration, Worker: i.Worker, ExternalID: i.ExternalID,
				}
			}
		}
		if installation != "" {
			v.Statement, v.Link = legacyPolicy(installation, account, st.Slug)
		}
		out[st.ID] = v
	}
	return out, nil
}

// A stack's read waits installationTimeout for STS to name the
// installation's AWS account, and asks again installationRetry after STS
// failed to.
const (
	installationTimeout = 2 * time.Second
	installationRetry   = time.Minute
)

// installationAccount is the installation's AWS account once STS has named
// it, and when to ask again until then.
type installationAccount struct {
	mu    sync.Mutex
	id    string
	retry time.Time
}

// installation is the installation's AWS account, empty while STS does not
// name it, which it logs: a stack's read shows the account but needs no
// AWS, so an STS outage neither fails nor holds up every read. The call
// outlives the request that made it, whose end says nothing about STS.
func (s *Service) installation(ctx context.Context) string {
	s.own.mu.Lock()
	defer s.own.mu.Unlock()
	now := s.now()
	if s.own.id != "" || now.Before(s.own.retry) {
		return s.own.id
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), installationTimeout)
	defer cancel()
	id, err := s.roles.CallerAccount(ctx)
	if err != nil {
		s.own.retry = now.Add(installationRetry)
		if !errors.Is(err, ErrUnsupported) {
			s.log.WarnContext(ctx, "the installation's AWS account is unknown; stacks show no trust policy statement", "error", err)
		}
		return ""
	}
	s.own.id = id
	return id
}

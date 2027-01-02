package integration

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Contents is everything an account holds that the operator removes
// before its organization: its stacks, by slug, its AWS integrations,
// the legacy ones included, and its Azure integrations, each by name, and
// its stacks' Google Cloud integrations, by stack slug, each with its
// stack.
type Contents struct {
	Stacks []stacksapi.Stack
	AWS    []Integration
	Azure  []AzureIntegration
	GCP    []StackGCP
}

// StackGCP is a stack's Google Cloud integration with the stack.
type StackGCP struct {
	Stack       stacksapi.Stack
	Integration GCPIntegration
}

// contentsPage is how many integrations each read of a list takes.
const contentsPage = 100

// Contents reads everything acct holds in every space, whatever any
// principal may read, for the operator.
func (s *Service) Contents(ctx context.Context, acct kernel.AccountID) (Contents, error) {
	slugs, err := s.spaces.Slugs(ctx, acct)
	if err != nil {
		return Contents{}, err //nolint:wrapcheck // the access domain names the read
	}
	spaces := make([]kernel.ULID, 0, len(slugs))
	for id := range slugs {
		spaces = append(spaces, id)
	}
	var c Contents
	if c.Stacks, err = s.stacks.InSpaces(ctx, acct, spaces); err != nil {
		return Contents{}, err //nolint:wrapcheck // the stacks domain names the read
	}
	if c.AWS, err = all(func(p Page) ([]Integration, bool, error) {
		return s.store.List(ctx, acct, spaces, true, p)
	}, func(i Integration) string { return i.Name }); err != nil {
		return Contents{}, err
	}
	if c.Azure, err = all(func(p Page) ([]AzureIntegration, bool, error) {
		return s.azure.List(ctx, acct, spaces, p)
	}, func(i AzureIntegration) string { return i.Name }); err != nil {
		return Contents{}, err
	}
	ids := make([]kernel.ULID, 0, len(c.Stacks))
	for _, st := range c.Stacks {
		ids = append(ids, st.ID)
	}
	gcp, err := s.gcpStore.GCPOf(ctx, acct, ids)
	if err != nil {
		return Contents{}, err //nolint:wrapcheck // the store names the read
	}
	for _, st := range c.Stacks {
		if i, ok := gcp[st.ID]; ok {
			c.GCP = append(c.GCP, StackGCP{Stack: st, Integration: i})
		}
	}
	return c, nil
}

// all reads every page of a list ordered by name, each after the last
// name of the one before.
func all[T any](list func(Page) ([]T, bool, error), name func(T) string) ([]T, error) {
	var out []T
	p := Page{Limit: contentsPage}
	for {
		got, more, err := list(p)
		if err != nil {
			return nil, err //nolint:wrapcheck // the store names the read
		}
		out = append(out, got...)
		if !more || len(got) == 0 {
			return out, nil
		}
		p.After = name(got[len(got)-1])
	}
}

// The kinds of integration the operator deletes, as its API names them.
const (
	KindAWS   = "aws"
	KindAzure = "azure"
	KindGCP   = "gcp"
)

// DeleteIntegration deletes p's account's integration of kind id as the
// API's delete of that kind does: an AWS or an Azure integration by its
// ID, the Azure one with its Entra application first; a Google Cloud
// integration by its stack's ID, with its service account first. The
// operator names no version, so any is accepted. Every kind but these,
// an ID that is no ULID and an integration p's account lacks are
// ErrNotFound.
func (s *Service) DeleteIntegration(ctx context.Context, p kernel.Principal, kind, id string) error {
	switch kind {
	case KindAWS:
		_, err := s.Delete(ctx, p, id, kernel.Expect{})
		return err
	case KindAzure:
		_, err := s.DeleteAzure(ctx, p, id, kernel.Expect{})
		return err
	case KindGCP:
		uid, err := kernel.ParseULID(id)
		if err != nil {
			return ErrNotFound
		}
		st, err := s.stacks.Get(ctx, p.AccountID, uid)
		if errors.Is(err, stacksapi.ErrNotFound) {
			return ErrNotFound
		} else if err != nil {
			return err //nolint:wrapcheck // the stacks domain names the read
		}
		_, found, err := s.DeleteGCP(ctx, p, st.Slug)
		if err == nil && !found {
			return ErrNotFound
		}
		return err
	}
	return ErrNotFound
}

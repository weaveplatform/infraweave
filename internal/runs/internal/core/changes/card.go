package changes

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/iac/plan"
	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

// Card is account's run as a message about it names it.
func (s *Service) Card(ctx context.Context, account kernel.AccountID, id kernel.ULID) (runsapi.RunCard, error) {
	run, err := s.carded(ctx, account, id)
	if err != nil {
		return runsapi.RunCard{}, err
	}
	return runsapi.RunCard{
		ID: run.ID, Stack: run.Owner(), IsModule: run.Module != nil, Type: run.Type, DriftDetection: run.DriftDetection, State: run.State, Sequence: run.Version,
		Title: run.Title, CommitMessage: run.Commit.Message, CommitAuthor: run.Commit.AuthorName, TriggeredBy: run.TriggeredBy, Delta: run.Delta,
	}, nil
}

// ChangedResources is at most limit of the resources account's run changes.
// What a plan only reads or leaves alone is not among them.
func (s *Service) ChangedResources(ctx context.Context, account kernel.AccountID, id kernel.ULID, limit int) (runsapi.ChangedResources, error) {
	run, err := s.carded(ctx, account, id)
	if err != nil {
		return runsapi.ChangedResources{}, err
	}
	all, _, err := s.document(ctx, run)
	if errors.Is(err, ErrExpired) {
		return runsapi.ChangedResources{}, nil
	}
	if err != nil {
		return runsapi.ChangedResources{}, err
	}
	var out runsapi.ChangedResources
	for _, c := range all {
		if c.Metadata.Type == plan.TypeNoop || c.Metadata.Type == plan.TypeRead {
			continue
		}
		if out.Total++; len(out.Changes) < limit {
			out.Changes = append(out.Changes, runsapi.ResourceChange{Address: c.Address, Action: string(c.Metadata.Type)})
		}
	}
	return out, nil
}

func (s *Service) carded(ctx context.Context, account kernel.AccountID, id kernel.ULID) (lifecycle.Run, error) {
	run, err := s.d.Store.Get(ctx, account, id)
	if errors.Is(err, read.ErrNotFound) {
		return lifecycle.Run{}, runsapi.ErrCheckRunNotFound
	}
	return run, err //nolint:wrapcheck // the store names the read
}

var _ runsapi.RunCards = (*Service)(nil)

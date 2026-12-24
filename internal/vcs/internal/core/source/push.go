package source

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// PreparePush reads the immutable head and every touched path once for all
// affected stacks, before the dispatcher acquires any creation lock.
func (s *Service) PreparePush(ctx context.Context, acct kernel.AccountID, id kernel.ULID, provider string, event vcsapi.Event) (port.PreparedPush, error) {
	source := s.providers[provider]
	if source == nil {
		return port.PreparedPush{}, fmt.Errorf("%w: event source provider", kernel.ErrUnavailable)
	}
	in, found, err := s.integrations.Use(ctx, acct, provider, &id)
	if err != nil {
		return port.PreparedPush{}, fmt.Errorf("vcs: prepare push integration: %w", err)
	}
	if !found {
		return port.PreparedPush{}, port.ErrNoIntegration
	}
	if s.identities != nil {
		if err := s.identities.Check(ctx, acct, in.ID, event.Repository.Namespace, event.Repository.Name); err != nil {
			return port.PreparedPush{}, err //nolint:wrapcheck // the called boundary names the failed operation
		}
	}
	repository := port.Repository{Namespace: event.Repository.Namespace, Name: event.Repository.Name, Integration: &in}
	_, nativeComplete := port.NativeCommitFiles(event.Commits)
	var commit vcsapi.Commit
	if nativeComplete {
		commit, err = source.ResolveRef(ctx, repository, event.Head)
	} else {
		commit, repository, err = recoveryHead(ctx, source, repository, event)
	}
	if err != nil {
		return port.PreparedPush{}, fmt.Errorf("vcs: prepare push head: %w", err)
	}
	base := event.Before
	var recovered *vcsapi.CommitCollection
	if !nativeComplete {
		history, ok := source.(port.PushHistory)
		if !ok {
			return port.PreparedPush{}, fmt.Errorf("%w: event source has no push history", kernel.ErrUnavailable)
		}
		rangeFacts, err := history.RecoverPush(ctx, repository, base, event.Head)
		if err != nil {
			return port.PreparedPush{}, fmt.Errorf("vcs: prepare push history: %w", err)
		}
		if _, complete := port.NativeCommitFiles(rangeFacts.Commits); !port.ValidCommit(rangeFacts.Base) || !complete {
			return port.PreparedPush{}, fmt.Errorf("%w: incomplete push history", kernel.ErrUnavailable)
		}
		base, recovered = rangeFacts.Base, rangeFacts.Commits
	}
	files, err := source.AffectedFiles(ctx, repository, base, event.Head, port.PushDiff)
	if err != nil {
		return port.PreparedPush{}, fmt.Errorf("vcs: prepare push diff: %w", err)
	}
	out := stackCommit(commit)
	out.Branch = event.Branch
	collection := event.Commits
	if recovered != nil {
		collection = recovered
	}
	if touched, complete := port.NativeCommitFiles(collection); complete {
		files = append(files, touched...)
		slices.Sort(files)
		files = slices.Compact(files)
	}
	prepared := port.PreparedPush{Commit: out, Files: files, RecoveredCommits: recovered}
	if in.Settings.TriggerRunPerCommit {
		if err := perCommit(ctx, source, repository, collection, &prepared); err != nil {
			return port.PreparedPush{}, err
		}
	}
	return prepared, nil
}

// perCommit splits push into the commits before its head, each resolved
// at its own hash, and the head with the paths no earlier commit alone
// lists. The provider's list names every commit the push made reachable, a
// merge's side included.
func perCommit(ctx context.Context, source port.Source, repo port.Repository, commits *vcsapi.CommitCollection, push *port.PreparedPush) error {
	if commits == nil {
		return nil
	}
	own, earlier := map[string]bool{}, map[string]bool{}
	for _, item := range commits.Items {
		if strings.EqualFold(item.Hash, push.Commit.Hash) {
			for _, file := range *item.Files {
				own[file] = true
			}
			continue
		}
		commit, err := source.ResolveRef(ctx, repo, item.Hash)
		if err != nil {
			return fmt.Errorf("vcs: prepare push commit %s: %w", item.Hash, err)
		}
		if !strings.EqualFold(commit.Hash, item.Hash) {
			return fmt.Errorf("%w: provider resolved another commit of the push", kernel.ErrUnavailable)
		}
		push.Earlier = append(push.Earlier, stackCommit(commit))
		for _, file := range *item.Files {
			earlier[file] = true
		}
	}
	push.Files = slices.DeleteFunc(push.Files, func(file string) bool { return earlier[file] && !own[file] })
	return nil
}

func recoveryHead(ctx context.Context, source port.Source, repo port.Repository, event vcsapi.Event) (vcsapi.Commit, port.Repository, error) {
	if event.Repository.ID == "" {
		return vcsapi.Commit{}, repo, fmt.Errorf("%w: missing signed push repository identity", kernel.ErrUnavailable)
	}
	native, ok := source.(port.RepositorySource)
	if !ok {
		return vcsapi.Commit{}, repo, fmt.Errorf("%w: source has no native repository identity", kernel.ErrUnavailable)
	}
	repo.ExpectedID = event.Repository.ID
	resolved, err := native.ResolveRepositoryRef(ctx, repo, event.Head)
	if err != nil {
		return vcsapi.Commit{}, repo, err //nolint:wrapcheck // the native boundary identifies metadata or identity failure
	}
	if err := port.MatchRepository(repo, resolved.Repository); err != nil {
		return vcsapi.Commit{}, repo, err //nolint:wrapcheck // a fixed private identity refusal
	}
	repo.Namespace, repo.Name = resolved.Repository.Namespace, resolved.Repository.Name
	return resolved.Commit, repo, nil
}

// PrepareTag resolves only the delivered immutable head, never the tag's
// mutable current name. Providers may peel a tag object to its canonical commit;
// the resolved hash is retained alongside the delivered tag's name. Its
// files are those the commit changed from its first parent, none for a root
// commit.
func (s *Service) PrepareTag(ctx context.Context, acct kernel.AccountID, id kernel.ULID, provider string, event vcsapi.Event) (port.PreparedPush, error) {
	if len(event.Head) != 40 && len(event.Head) != 64 || port.ZeroCommit(event.Head) {
		return port.PreparedPush{}, fmt.Errorf("%w: invalid delivered tag head", kernel.ErrUnavailable)
	}
	if _, err := hex.DecodeString(event.Head); err != nil {
		return port.PreparedPush{}, fmt.Errorf("%w: invalid delivered tag head", kernel.ErrUnavailable)
	}
	source := s.providers[provider]
	if source == nil {
		return port.PreparedPush{}, fmt.Errorf("%w: tag source provider", kernel.ErrUnavailable)
	}
	in, found, err := s.integrations.Use(ctx, acct, provider, &id)
	if err != nil {
		return port.PreparedPush{}, fmt.Errorf("vcs: prepare tag integration: %w", err)
	}
	if !found {
		return port.PreparedPush{}, port.ErrNoIntegration
	}
	repo := port.Repository{Namespace: event.Repository.Namespace, Name: event.Repository.Name, Integration: &in}
	resolve := source.ResolveRef
	if tag, ok := source.(port.TagResolver); ok {
		resolve = tag.ResolveTag
	}
	commit, err := resolve(ctx, repo, event.Head)
	if err != nil {
		return port.PreparedPush{}, fmt.Errorf("vcs: prepare tagged commit: %w", err)
	}
	out := stackCommit(commit)
	out.Tag = event.Tag
	files, err := source.AffectedFiles(ctx, repo, commit.Hash+"^", commit.Hash)
	if errors.Is(err, port.ErrNotFound) {
		files = nil
	} else if err != nil {
		return port.PreparedPush{}, fmt.Errorf("vcs: prepare tagged commit files: %w", err)
	}
	return port.PreparedPush{Commit: out, Files: files}, nil
}

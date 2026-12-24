package push

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/intake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/tags"
)

var _ intake.Dispatcher = (*Service)(nil)

type plan struct {
	s          *Service
	delivery   intake.Delivery
	events     []Prepared
	normalized []vcsapi.Event
	noSources  bool
	refused    []string
}

// Prepare resolves each diff once, then groups every ref into one child per
// stack. A deleted branch has no lookup, provider call or child job.
func (s *Service) Prepare(ctx context.Context, delivery intake.Delivery, events []vcsapi.Event) (intake.DispatchPlan, error) {
	if !s.d.Now().Before(delivery.Deadline) {
		return nil, nil //nolint:nilnil // no actionable work needs no dispatch plan
	}
	ctx, cancel := context.WithTimeout(ctx, max(0, delivery.Deadline.Sub(s.d.Now())))
	defer cancel()
	selected := slices.DeleteFunc(slices.Clone(events), func(event vcsapi.Event) bool {
		if requestEvent(event) {
			return false
		}
		return event.Type != "check_action" && (event.Type != "push" && event.Type != "tag" || port.ZeroCommit(event.Head))
	})

	if len(selected) == 0 && s.d.Lifecycle == nil {
		return nil, nil //nolint:nilnil // no lifecycle or actionable work needs a plan
	}
	use, found, err := s.d.Integrations.EventUse(ctx, delivery.Account, delivery.Integration)
	if err != nil || !found {
		return nil, err //nolint:wrapcheck // the integration service names the metadata read
	}
	if use.Provider != delivery.Provider {
		return nil, fmt.Errorf("%w: delivery provider changed", kernel.ErrUnavailable)
	}
	out := &plan{s: s, delivery: delivery, normalized: slices.Clone(events)}
	if slices.ContainsFunc(selected, func(event vcsapi.Event) bool { return event.Type != "check_action" }) {
		repositories, err := s.d.Stacks.VCSRepositories(ctx, delivery.Account, use)
		if err != nil {
			return nil, err //nolint:wrapcheck // the stack boundary names the metadata read
		}
		out.noSources = len(repositories) == 0
		if out.noSources && s.d.Modules != nil {
			modules, err := s.d.Modules.UsersOfIntegration(ctx, delivery.Account, use.Integration, defaults(use))
			if err != nil {
				return nil, err //nolint:wrapcheck // the registry names the read
			}
			out.noSources = len(modules) == 0
		}
	}
	for _, event := range selected {
		if !s.d.Now().Before(delivery.Deadline) {
			return nil, nil //nolint:nilnil // no actionable work needs no dispatch plan
		}
		if s.d.Lifecycle != nil {
			event.Repository, err = s.d.Lifecycle.EventRepository(ctx, delivery.Account, delivery.Integration, delivery.ReceivedAt, event.Repository)
			if err != nil {
				return nil, err //nolint:wrapcheck // the called boundary names the failed operation
			}
		}
		prepared := Prepared{Event: event}
		if event.Type == "check_action" {
			var reason string
			prepared, reason, err = s.prepareAction(ctx, delivery, event, use)
			if err != nil {
				return nil, err
			}
			if reason != "" {
				out.refused = append(out.refused, reason)
				continue
			}
			out.events = append(out.events, prepared)
			continue
		}
		if out.noSources {
			out.events = append(out.events, prepared)
			continue
		}
		if requestEvent(event) {
			prepared, err = s.prepareRequest(ctx, delivery, event, use)
			if err != nil {
				return nil, err
			}
			out.events = append(out.events, prepared)
			continue
		}
		revisions, err := s.prepareRevision(ctx, delivery, event)
		if err != nil {
			return nil, err
		}
		out.events = append(out.events, revisions...)
	}
	return out, nil
}

// prepareRevision reads the commit and files of a pushed branch or tag: one
// event, or one per commit when the integration runs a push commit by commit.
func (s *Service) prepareRevision(ctx context.Context, delivery intake.Delivery, event vcsapi.Event) ([]Prepared, error) {
	prepared := Prepared{Event: event}
	if event.Type == "tag" {
		tagged, err := s.d.Sources.PrepareTag(ctx, delivery.Account, delivery.Integration, delivery.Provider, event)
		if err != nil {
			return nil, fmt.Errorf("vcs: prepare tag: %w", err)
		}
		prepared.Commit, prepared.Files = tagged.Commit, tagged.Files
		return []Prepared{prepared}, nil
	}
	revision, err := s.d.Sources.PreparePush(ctx, delivery.Account, delivery.Integration, delivery.Provider, event)
	if err != nil {
		return nil, err //nolint:wrapcheck // intake reduces provider diagnostics to safe errors
	}
	prepared.Commit, prepared.Files, prepared.RecoveredCommits = revision.Commit, revision.Files, revision.RecoveredCommits
	if !strings.EqualFold(prepared.Commit.Hash, event.Head) {
		return nil, fmt.Errorf("%w: provider resolved another push commit", kernel.ErrUnavailable)
	}
	prepared.Commit.Branch = event.Branch
	if len(revision.Earlier) > 0 {
		return perCommit(prepared, revision.Earlier), nil
	}
	prepared.Files = pushAffectedFiles(prepared.Files, event.Commits)
	return []Prepared{prepared}, nil
}

// perCommit is head's push as one event for each of its commits, the
// earlier ones first, each as though it had been pushed alone onto the one
// before it: its own files, its own policy input and its own decision.
func perCommit(head Prepared, earlier []stacksapi.Commit) []Prepared {
	out := make([]Prepared, 0, len(earlier)+1)
	before := head.Event.Before
	for _, commit := range append(slices.Clone(earlier), head.Commit) {
		one := head
		one.PerCommit, one.Commit = true, commit
		one.Commit.Branch = head.Commit.Branch
		one.Event.Before, one.Event.Head = before, commit.Hash
		one.Event.Commits = port.OwnCommit(head.Event.Commits, commit.Hash)
		one.RecoveredCommits = port.OwnCommit(head.RecoveredCommits, commit.Hash)
		if commit.Hash != head.Commit.Hash {
			own := one.RecoveredCommits
			if own == nil {
				own = one.Event.Commits
			}
			one.Files, _ = port.NativeCommitFiles(own)
		}
		before = commit.Hash
		out = append(out, one)
	}
	return out
}

// Commit runs only after the parent holds its queue fence. Database errors roll
// back the prepared rows, every child and the parent's dispatch completion.
func (p *plan) Commit(ctx context.Context) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	use, found, err := p.s.d.Integrations.HeldEventUse(ctx, p.delivery.Account, p.delivery.Integration)
	if err != nil || !found {
		return err //nolint:wrapcheck // the called boundary names the failed operation
	} //nolint:wrapcheck // integration names the metadata read
	if use.Provider != p.delivery.Provider {
		return fmt.Errorf("%w: delivery provider changed", kernel.ErrUnavailable)
	}
	if p.s.d.Lifecycle != nil {
		if err := p.s.d.Lifecycle.Apply(ctx, p.delivery.Account, p.delivery.Integration, use, p.delivery.ReceivedAt, p.normalized); err != nil {
			return err //nolint:wrapcheck // the called boundary names the failed operation
		}
	}
	if err := p.commitTags(ctx); err != nil {
		return err
	}
	events := make([]Prepared, 0, len(p.events))
	for _, prepared := range p.events {
		if p.s.d.Lifecycle != nil {
			repo, allowed, err := p.s.d.Lifecycle.FanoutRepository(ctx, p.delivery.Account, p.delivery.Integration, p.delivery.ReceivedAt, prepared.Event.Repository)
			if err != nil {
				return err //nolint:wrapcheck // the called boundary names the failed operation
			} //nolint:wrapcheck // lifecycle names the read
			if !allowed {
				if prepared.Event.Type == "check_action" {
					p.s.actionRefused(ctx, actionSourceChanged)
				}
				continue
			}
			prepared.Event.Repository = repo
		}
		events = append(events, prepared)
	}
	for _, reason := range p.refused {
		p.s.actionRefused(ctx, reason)
	}
	if len(events) == 0 {
		return nil
	}
	admitted, targets, modules, err := p.selectTargets(ctx, use, events)
	if err != nil {
		return err
	}
	if p.noSources {
		// A stack/default binding can appear after the repository-only preflight.
		// Retry outside the transaction rather than publish missing native facts.
		if len(targets) != 0 || len(modules) != 0 {
			return fmt.Errorf("%w: repository users appeared after preparation", kernel.ErrUnavailable)
		}
		return nil
	}
	if err := p.s.d.Store.PutPrepared(ctx, p.delivery.Account, p.delivery.ID, admitted); err != nil {
		return err //nolint:wrapcheck // the store names the prepared write
	}
	for _, stack := range sortedIDs(targets) {
		payload := Evaluation{Account: p.delivery.Account, Delivery: p.delivery.ID, Stack: stack, Deadline: p.delivery.Deadline, Replays: p.delivery.Replays}
		if _, err := p.s.d.Jobs.EnqueueTx(
			ctx,
			Evaluate,
			payload,
			queue.Account(
				p.delivery.Account.ULID,
			),
			queue.UniqueKey(intake.EvaluationKey(p.delivery.ID, p.delivery.Replays, stack)),
			queue.OrderingKey("stack:"+stack.String()),
		); err != nil {
			return err //nolint:wrapcheck // the queue names the bounded child write
		}
	}
	for _, module := range sortedIDs(modules) {
		payload := Evaluation{Account: p.delivery.Account, Delivery: p.delivery.ID, Module: module, Deadline: p.delivery.Deadline, Replays: p.delivery.Replays}
		if _, err := p.s.d.Jobs.EnqueueTx(
			ctx,
			Evaluate,
			payload,
			queue.Account(p.delivery.Account.ULID),
			queue.UniqueKey(intake.EvaluationKey(p.delivery.ID, p.delivery.Replays, module)),
			queue.OrderingKey("module:"+module.String()),
		); err != nil {
			return err //nolint:wrapcheck // the queue names the bounded child write
		}
	}
	return nil
}

// commitTags applies every tag the delivery pushed or deleted, at the path
// its repository has now, whether or not a stack or module acts on it.
func (p *plan) commitTags(ctx context.Context) error {
	if p.s.d.Tags == nil {
		return nil
	}
	for _, event := range p.normalized {
		if event.Type != "tag" || event.Tag == "" {
			continue
		}
		repo := event.Repository
		if p.s.d.Lifecycle != nil {
			current, allowed, err := p.s.d.Lifecycle.FanoutRepository(ctx, p.delivery.Account, p.delivery.Integration, p.delivery.ReceivedAt, repo)
			if err != nil {
				return err //nolint:wrapcheck // lifecycle names the read
			}
			if !allowed {
				continue
			}
			repo = current
		}
		if err := p.s.d.Tags.Pushed(ctx, tags.Key{
			Account: p.delivery.Account, Integration: p.delivery.Integration, Namespace: repo.Namespace, Name: repo.Name,
		}, event.Tag, port.ZeroCommit(event.Head)); err != nil {
			return err //nolint:wrapcheck // the tag service names the write
		}
	}
	return nil
}

// sortedIDs is the IDs of set in order.
func sortedIDs(set map[kernel.ULID]bool) []kernel.ULID {
	ids := make([]kernel.ULID, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b kernel.ULID) int { return bytes.Compare(a[:], b[:]) })
	return ids
}

// defaults is the provider spellings whose modules naming no integration
// use u's integration: none unless it is its provider's default.
func defaults(u stacksapi.Use) []string {
	if !u.Default {
		return []string{}
	}
	return append([]string{u.Provider}, u.Aliases...)
}

// selectTargets keeps explicit action targets separate from repository fanout,
// and answers the stacks and the modules each push reaches.
//
//nolint:wrapcheck // the VCS/store ports already name the failed boundary
func (p *plan) selectTargets(ctx context.Context, use stacksapi.Use, events []Prepared) ([]Prepared, map[kernel.ULID]bool, map[kernel.ULID]bool, error) {
	targets, modules := map[kernel.ULID]bool{}, map[kernel.ULID]bool{}
	repositories := map[vcsapi.Repository][]stacksapi.Stack{}
	admitted := make([]Prepared, 0, len(events))
	for _, prepared := range events {
		if prepared.Event.Type == "check_action" {
			stack, reason, err := p.s.actionTarget(ctx, p.delivery, prepared.Event, use)
			if err != nil {
				return nil, nil, nil, err
			}
			if prepared.Action == nil || p.s.d.Actions == nil {
				reason = actionSourceChanged
			}
			if reason == "" {
				current, err := p.s.d.Actions.CurrentCheckAction(ctx, p.delivery.Account, p.delivery.Integration, p.delivery.Provider, prepared.Event.Repository, *prepared.Action)
				if err != nil {
					return nil, nil, nil, err
				}
				if !current {
					reason = actionSourceChanged
				}
			}
			if reason != "" {
				p.s.actionRefused(ctx, reason)
				continue
			}
			targets[stack.ID] = true
			admitted = append(admitted, prepared)
			continue
		}
		stacks, seen := repositories[prepared.Event.Repository]
		if !seen {
			var err error
			stacks, err = p.s.d.Stacks.ByVCSRepository(ctx, p.delivery.Account, use, prepared.Event.Repository.Namespace, prepared.Event.Repository.Name)
			if err != nil {
				return nil, nil, nil, err //nolint:wrapcheck // the called boundary names the failed operation
			}
			repositories[prepared.Event.Repository] = stacks
		}
		var affectedCount int64
		for _, stack := range stacks {
			targets[stack.ID] = true
			settings, err := p.s.d.Stacks.Settings(ctx, p.delivery.Account, stack.ID)
			if err != nil {
				return nil, nil, nil, err
			}
			if affected(StackProject(settings), prepared.Files) {
				affectedCount++
			}
		}
		prepared.AffectedStacksCount = &affectedCount
		admitted = append(admitted, prepared)
		if p.s.d.Modules == nil {
			continue
		}
		ms, err := p.s.d.Modules.ByRepository(ctx, p.delivery.Account, use.Integration, defaults(use),
			prepared.Event.Repository.Namespace, prepared.Event.Repository.Name)
		if err != nil {
			return nil, nil, nil, err
		}
		for _, m := range ms {
			touched, err := p.reaches(ctx, prepared, m.ID)
			if err != nil {
				return nil, nil, nil, err
			}
			if touched {
				modules[m.ID] = true
			}
		}
	}
	return admitted, targets, modules, nil
}

// reaches reports whether prepared reaches module: a push always, a pull
// request as it is opened into the module's branch, and a tag only when its
// commit changed a file under the module's project root, so the module's
// push policies are not evaluated for it otherwise.
//
// ref: report 15 § 6.4: "the tagged commit must touch a file under it or the push policy is skipped"
func (p *plan) reaches(ctx context.Context, prepared Prepared, module kernel.ULID) (bool, error) {
	if prepared.Event.Type == "push" {
		return true, nil
	}
	src, err := p.s.d.Modules.Source(ctx, p.delivery.Account, module)
	if err != nil {
		return false, err //nolint:wrapcheck // the registry names the read
	}
	if !moduleEvent(prepared.Event, src.Branch) {
		return false, nil
	}
	if prepared.Event.Type == "pull_request" {
		return true, nil
	}
	return affected(Project{Root: &src.ProjectRoot}, prepared.Files), nil
}

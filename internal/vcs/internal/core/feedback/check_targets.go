package feedback

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// eligibleCheck reports whether r's commit hears of it: a stack's tracked
// or proposed run, or a module's test run, which only the modules
// aggregate reports.
func eligibleCheck(r runsapi.CheckRun) bool {
	kind := r.Module.IsZero() && (r.Type == kernel.RunTypeTracked || r.Type == kernel.RunTypeProposed) ||
		!r.Module.IsZero() && r.Type == kernel.RunTypeTesting
	return kind && !r.Local && !r.DriftDetection && port.ValidCommit(r.CommitSHA)
}

// checkOwnerOf is the stack or the module r belongs to, which a binding
// keeps as its Stack.
func checkOwnerOf(r runsapi.CheckRun) kernel.ULID {
	if !r.Module.IsZero() {
		return r.Module
	}
	return r.Stack
}

func (s *Service) checkTargets(ctx context.Context, event outbox.Event) ([]vcsapi.FeedbackTarget, error) {
	if s.checks == nil || event.Kind != runsapi.UpdatedKind || event.SchemaVersion != runsapi.UpdatedVersion || event.Account.IsZero() || event.ID.IsZero() || event.Sequence <= 0 {
		return nil, nil
	}
	var update runsapi.Updated
	if json.Unmarshal(event.Document, &update) != nil || update.Run.ID.IsZero() || update.State != update.Run.State || event.Subject.Kind != "run" ||
		event.Subject.ID != update.Run.ID.String() {
		return nil, nil
	}
	account := kernel.AccountID{ULID: event.Account}
	fact, err := s.checks.Facts.Run(ctx, account, update.Run.ID)
	if errors.Is(err, runsapi.ErrCheckRunNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("VCS check run facts: %w", err)
	}
	if !eligibleCheck(fact) || checkOwnerOf(fact) != update.Stack.ULID || update.IsModule == fact.Module.IsZero() || fact.Type != update.Run.Type ||
		fact.CommitSHA != update.Run.Commit.Hash ||
		fact.Sequence < event.Sequence {
		return nil, nil
	}
	valid, err := s.checkHistory(ctx, account, fact, event.Sequence, update.State)
	if err != nil || !valid {
		return nil, err
	}
	binding, err := s.checks.Store.CheckBinding(ctx, account, checkBindingKey(fact.ID))
	if errors.Is(err, ErrNoCheck) {
		binding, err = s.selectCheck(ctx, account, fact)
	}
	if errors.Is(err, ErrNoCheck) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	requests := checkRequests(binding, fact, event.Sequence)
	targets := make([]vcsapi.FeedbackTarget, 0, len(requests))
	for _, request := range requests {
		body, err := json.Marshal(request)
		if err != nil {
			return nil, fmt.Errorf("VCS check target: %w", err)
		}
		targets = append(
			targets,
			vcsapi.FeedbackTarget{
				Account: event.Account,
				EventID: event.ID,
				Key:     "check:" + binding.Key + ":" + checkClass(request.Aggregate) + ":" + request.Name,
				Job:     ReportCheck.Name,
				Payload: body,
			},
		)
	}
	return targets, nil
}

func checkRequests(binding CheckBinding, fact runsapi.CheckRun, sequence int64) []CheckRequest {
	state, ok := checkState(fact.State, fact.Delta)
	if !ok {
		return nil
	}

	requests := []CheckRequest{}
	if binding.Module {
		if binding.Policy.Mode == "AGGREGATED" || binding.Policy.Mode == "ALL" {
			requests = append(requests, CheckRequest{Binding: binding, Name: "infraweave/modules", Aggregate: true, Sequence: sequence})
		}
		return requests
	}
	if binding.Policy.Mode == "INDIVIDUAL" || binding.Policy.Mode == "ALL" {
		if individualCheck(state, fact.Delta, binding.Policy.FailuresOnly, binding.Policy.SkipUnchanged) && !sharedNameCollision(binding) {
			requests = append(requests, CheckRequest{Binding: binding, Name: individualName(binding), Sequence: sequence})
		}
	}
	if binding.Policy.Mode == "AGGREGATED" || binding.Policy.Mode == "ALL" {
		for _, name := range []string{"infraweave/tracked", "infraweave/proposed", "infraweave/modules"} {
			requests = append(requests, CheckRequest{Binding: binding, Name: name, Aggregate: true, Sequence: sequence})
		}
	}
	return requests
}

func (s *Service) checkHistory(ctx context.Context, account kernel.AccountID, fact runsapi.CheckRun, sequence int64, state kernel.RunState) (bool, error) {
	history, err := s.checks.Histories.HistoryAt(ctx, account, fact.ID, sequence)
	if errors.Is(err, runsapi.ErrHistoryNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("VCS check run history: %w", err)
	}
	if history.ID != fact.ID || history.Stack != fact.Stack || history.Type != fact.Type || history.CommitHash != fact.CommitSHA || history.Local ||
		history.Through != sequence ||
		len(history.Transitions) == 0 {
		return false, nil
	}
	last := history.Transitions[len(history.Transitions)-1]
	if last.Sequence != sequence || last.State != state {
		return false, nil
	}
	return true, nil
}

func (s *Service) selectCheck(ctx context.Context, account kernel.AccountID, r runsapi.CheckRun) (CheckBinding, error) {
	d := s.checks
	if !r.Module.IsZero() {
		return s.selectModuleCheck(ctx, account, r)
	}
	stack, err := d.Stacks.Settings(ctx, account, r.Stack)
	if errors.Is(err, stacksapi.ErrNotFound) || err == nil && (stack.VCSDetached || stack.Provider == "GIT") {
		return CheckBinding{}, ErrNoCheck
	}
	if err != nil {
		return CheckBinding{}, fmt.Errorf("VCS check stack: %w", err)
	}
	in, found, err := d.Integrations.Binding(ctx, account, stack.Provider, stack.VCSIntegration)
	if err != nil {
		return CheckBinding{}, fmt.Errorf("VCS check integration: %w", err)
	}
	provider := d.Providers[in.Provider]
	if !found || provider == nil {
		return CheckBinding{}, ErrNoCheck
	}
	host, err := provider.CheckHost(in.Settings)
	if err != nil {
		return CheckBinding{}, ErrCheckReport
	}
	policy := in.Checks
	if policy.Mode == "" {
		policy.Mode = "INDIVIDUAL"
	}
	binding, err := d.Store.ResolveCheckRepository(ctx, CheckBinding{
		Account:      account,
		Key:          checkBindingKey(r.ID),
		Run:          r.ID,
		Stack:        r.Stack,
		Slug:         stack.Slug,
		StackVersion: stack.Version,
		Integration:  in.ID,
		Provider:     in.Provider,
		NativeHost:   host,
		Namespace:    stack.Namespace,
		Repository:   stack.Repository,
		Commit:       r.CommitSHA,
		Ref:          r.Branch,
		Type:         r.Type,
		Policy:       policy,
		CreatedAt:    r.CreatedAt,
	})
	if err != nil {
		return CheckBinding{}, fmt.Errorf("VCS check repository selection: %w", err)
	}
	if err := s.verifyCheckSource(ctx, account, stack, in, host); err != nil {
		return CheckBinding{}, err
	}
	return binding, nil
}

// Metadata reads run outside the event sink's transaction. Verify their
// snapshot even when no map row was found, so a rename/default change between
// reads requests a fresh selection instead of persisting mixed source facts.
func (s *Service) verifyCheckSource(ctx context.Context, account kernel.AccountID, original stacksapi.Settings, binding port.Integration, host string) error {
	current, err := s.checks.Stacks.Settings(ctx, account, original.ID)
	if err != nil {
		return fmt.Errorf("VCS check source verification: %w", err)
	}
	if current.Version != original.Version || current.Slug != original.Slug || current.Provider != original.Provider || current.Namespace != original.Namespace ||
		current.Repository != original.Repository || current.VCSDetached != original.VCSDetached ||
		(current.VCSIntegration == nil) != (original.VCSIntegration == nil) || current.VCSIntegration != nil && *current.VCSIntegration != *original.VCSIntegration {
		return kernel.ErrUnavailable
	}
	effective, found, err := s.checks.Integrations.Binding(ctx, account, current.Provider, current.VCSIntegration)
	if err != nil {
		return fmt.Errorf("VCS check binding verification: %w", err)
	}
	provider := s.checks.Providers[effective.Provider]
	if !found || effective.ID != binding.ID || effective.Provider != binding.Provider || effective.Checks != binding.Checks || provider == nil {
		return kernel.ErrUnavailable
	}
	currentHost, err := provider.CheckHost(effective.Settings)
	if err != nil || currentHost != host {
		return kernel.ErrUnavailable
	}
	return nil
}

// reportedType reports whether b's run is of a type its owner's checks
// report: a stack's tracked and proposed runs, and a module's test runs,
// which no run limit caps.
func reportedType(b CheckBinding) bool {
	if b.Module {
		return b.Type == kernel.RunTypeTesting && !b.Cap
	}
	return b.Type == kernel.RunTypeTracked || b.Type == kernel.RunTypeProposed
}

func validCheckBinding(b CheckBinding) bool {
	return !b.Account.IsZero() && b.Key != "" && !b.Stack.IsZero() && b.Slug != "" && !b.Integration.IsZero() && b.Provider != "" && b.NativeHost != "" && b.Namespace != "" &&
		b.Repository != "" &&
		port.ValidCommit(b.Commit) &&
		reportedType(b) &&
		!b.CreatedAt.IsZero() &&
		(b.Policy.Mode == "INDIVIDUAL" || b.Policy.Mode == "AGGREGATED" || b.Policy.Mode == "ALL") &&
		(b.Cap && b.Push == nil && b.Run.IsZero() && b.Limit > 0 || !b.Cap && b.Push != nil && b.Run.IsZero() && strings.HasPrefix(b.Key, "push:") || !b.noRun() && !b.Run.IsZero() && b.Key == checkBindingKey(b.Run))
}

func validCheckRequest(r CheckRequest) bool {
	b := r.Binding
	if b.Module {
		return validCheckBinding(b) && r.Sequence > 0 &&
			(b.Push == nil && r.Aggregate && r.Name == "infraweave/modules" && (b.Policy.Mode == "AGGREGATED" || b.Policy.Mode == "ALL") ||
				b.Push != nil && !r.Aggregate && r.Name == individualName(b))
	}
	return validCheckBinding(b) && r.Sequence > 0 &&
		(!r.Aggregate && r.Name == individualName(b) && (b.Policy.Mode == "INDIVIDUAL" || b.Policy.Mode == "ALL") || r.Aggregate && (r.Name == "infraweave/tracked" || r.Name == "infraweave/proposed" || r.Name == "infraweave/modules") && (b.Policy.Mode == "AGGREGATED" || b.Policy.Mode == "ALL"))
}

func (s *Service) enqueueCheck(ctx context.Context, target vcsapi.FeedbackTarget) error {
	var request CheckRequest
	if json.Unmarshal(target.Payload, &request) != nil || !validCheckRequest(request) || request.Binding.Account.ULID != target.Account {
		return vcsapi.ErrFeedbackTarget
	}
	found, err := s.checks.Store.HoldCheckIntegration(ctx, request.Binding.Account, request.Binding.Integration)
	if err != nil {
		return fmt.Errorf("VCS check integration hold: %w", err)
	}
	if !found {
		return nil
	}
	if err := s.holdCheckOwner(ctx, request.Binding); errors.Is(err, ErrNoCheck) {
		return nil
	} else if err != nil {
		return err
	}
	_, err = s.checks.Store.CheckBinding(ctx, request.Binding.Account, request.Binding.Key)
	if errors.Is(err, ErrNoCheck) {
		request.Binding, err = s.refreshCheckSource(ctx, request.Binding)
	}
	if errors.Is(err, ErrNoCheck) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("VCS check initial source: %w", err)
	}
	binding, err := s.checks.Store.BindCheck(ctx, request.Binding)
	if errors.Is(err, ErrNoCheck) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("VCS check bind: %w", err)
	}
	request.Binding = binding
	inserted, err := s.checks.Store.RequestCheck(ctx, request)
	if err != nil {
		return fmt.Errorf("VCS check request: %w", err)
	}
	if !inserted {
		return nil
	}
	if !request.Aggregate {
		owner := binding.Run
		if binding.noRun() {
			owner = binding.Stack
		}
		if err := s.checks.Store.ReserveCheck(
			ctx,
			CheckResource{Account: binding.Account, Key: checkResourceKey(binding, request.Name, request.Aggregate), Binding: binding.Key, Owner: owner, Epoch: binding.CreatedAt},
		); err != nil {
			return fmt.Errorf("VCS check ownership: %w", err)
		}
	}
	order := "vcs.check.run:" + binding.Account.String() + ":" + binding.Key
	if request.Aggregate {
		order = "vcs.check.aggregate:" + binding.Account.String() + ":" + checkResourceKey(binding, request.Name, request.Aggregate)
	}
	_, err = s.jobs.EnqueueTx(
		ctx,
		ReportCheck,
		request,
		queue.Account(target.Account),
		queue.UniqueKey(binding.Account.String()+":"+binding.Key+":"+checkClass(request.Aggregate)+":"+request.Name),
		queue.OrderingKey(order),
	)
	if err != nil {
		return fmt.Errorf("enqueue VCS commit check: %w", err)
	}
	return nil
}

func checkClass(aggregate bool) string {
	if aggregate {
		return "aggregate"
	}
	return "individual"
}

// Target selection runs outside the sink transaction. Re-read the effective
// source under the integration fence before its first immutable binding, so a
// rename between selection reads cannot downgrade a known ID to a stale path.
func (s *Service) refreshCheckSource(ctx context.Context, b CheckBinding) (CheckBinding, error) {
	if b.Module {
		return s.refreshModuleCheckSource(ctx, b)
	}
	stack, err := s.checks.Stacks.Settings(ctx, b.Account, b.Stack)
	if errors.Is(err, stacksapi.ErrNotFound) || err == nil && stack.VCSDetached {
		return b, ErrNoCheck
	}
	if err != nil {
		return b, fmt.Errorf("VCS check current stack: %w", err)
	}
	in, found, err := s.checks.Integrations.Binding(ctx, b.Account, stack.Provider, stack.VCSIntegration)
	if err != nil {
		return b, fmt.Errorf("VCS check current binding: %w", err)
	}
	if !found || in.ID != b.Integration || in.Provider != b.Provider || stack.Slug != b.Slug || stack.Version != b.StackVersion || stack.Namespace != b.Namespace ||
		stack.Repository != b.Repository {
		return b, kernel.ErrUnavailable
	}
	policy := in.Checks
	if policy.Mode == "" {
		policy.Mode = "INDIVIDUAL"
	}
	provider := s.checks.Providers[in.Provider]
	if policy != b.Policy || provider == nil {
		return b, kernel.ErrUnavailable
	}
	host, err := provider.CheckHost(in.Settings)
	if err != nil || host != b.NativeHost {
		return b, kernel.ErrUnavailable
	}
	knownID := b.RepositoryID
	b.Namespace, b.Repository, b.RepositoryID = stack.Namespace, stack.Repository, ""
	b, err = s.checks.Store.ResolveCheckRepository(ctx, b)
	if err != nil {
		return b, fmt.Errorf("VCS check current identity: %w", err)
	}
	if knownID != "" && b.RepositoryID != knownID {
		return b, kernel.ErrUnavailable
	}
	return b, nil
}

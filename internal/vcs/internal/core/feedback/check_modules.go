package feedback

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// selectModuleCheck binds a module's test run, with the case it tests, or
// the commit of a push or a version where r has no ID, to the integration, the
// repository and the commit of the module's source. A module without an
// integration, or detached from one, reports nothing.
func (s *Service) selectModuleCheck(ctx context.Context, account kernel.AccountID, r runsapi.CheckRun) (CheckBinding, error) {
	d := s.checks
	if d.Modules == nil {
		return CheckBinding{}, ErrNoCheck
	}
	mod, src, err := s.moduleSource(ctx, account, r.Module)
	if err != nil {
		return CheckBinding{}, err
	}
	in, found, err := d.Integrations.Binding(ctx, account, src.Provider, src.Integration)
	if err != nil {
		return CheckBinding{}, fmt.Errorf("VCS check integration: %w", err)
	}
	provider := d.Providers[in.Provider]
	if !found || provider == nil {
		return CheckBinding{}, ErrNoCheck
	}
	host, err := provider.CheckHost(in.Settings)
	if err != nil {
		return CheckBinding{}, fmt.Errorf("%w: %w", ErrCheckReport, err)
	}
	policy := in.Checks
	if policy.Mode == "" {
		policy.Mode = "INDIVIDUAL"
	}
	binding, err := d.Store.ResolveCheckRepository(ctx, CheckBinding{
		Account: account, Key: checkBindingKey(r.ID), Run: r.ID, Stack: r.Module, Slug: mod.Slug, Module: true,
		Integration: in.ID, Provider: in.Provider, NativeHost: host, Namespace: src.Namespace, Repository: src.Repository,
		Commit: r.CommitSHA, Ref: r.Branch, Type: r.Type, Policy: policy, CreatedAt: r.CreatedAt,
	})
	if err != nil {
		return CheckBinding{}, fmt.Errorf("VCS check repository selection: %w", err)
	}
	if !r.ID.IsZero() {
		binding.Case, err = s.testCase(ctx, account, r)
	}
	return binding, err
}

// moduleSource reads module and its source; ErrNoCheck for a module that is
// gone, detached or reached by plain Git.
func (s *Service) moduleSource(ctx context.Context, account kernel.AccountID, module kernel.ULID) (registryapi.Module, registryapi.ModuleSource, error) {
	mod, err := s.checks.Modules.Get(ctx, account, module)
	if errors.Is(err, registryapi.ErrNotFound) {
		return mod, registryapi.ModuleSource{}, ErrNoCheck
	} else if err != nil {
		return mod, registryapi.ModuleSource{}, fmt.Errorf("VCS check module: %w", err)
	}
	src, err := s.checks.Modules.Source(ctx, account, module)
	if errors.Is(err, registryapi.ErrNotFound) || err == nil && (src.Detached || src.Provider == "GIT") {
		return mod, src, ErrNoCheck
	} else if err != nil {
		return mod, src, fmt.Errorf("VCS check module source: %w", err)
	}
	return mod, src, nil
}

// refreshModuleCheckSource re-reads b's module under the integration fence
// before its first binding, as refreshCheckSource does for a stack.
func (s *Service) refreshModuleCheckSource(ctx context.Context, b CheckBinding) (CheckBinding, error) {
	if s.checks.Modules == nil {
		return b, ErrNoCheck
	}
	mod, src, err := s.moduleSource(ctx, b.Account, b.Stack)
	if err != nil {
		return b, err
	}
	in, found, err := s.checks.Integrations.Binding(ctx, b.Account, src.Provider, src.Integration)
	if err != nil {
		return b, fmt.Errorf("VCS check current binding: %w", err)
	}
	if !found || in.ID != b.Integration || in.Provider != b.Provider || mod.Slug != b.Slug || src.Namespace != b.Namespace || src.Repository != b.Repository {
		return b, kernel.ErrUnavailable
	}
	return b, nil
}

// holdCheckOwner holds the stack b reports for, or reads the module it
// reports for; ErrNoCheck when it is gone.
func (s *Service) holdCheckOwner(ctx context.Context, b CheckBinding) error {
	if b.Module {
		if s.checks.Modules == nil {
			return ErrNoCheck
		}
		_, err := s.checks.Modules.Get(ctx, b.Account, b.Stack)
		if errors.Is(err, registryapi.ErrNotFound) {
			return ErrNoCheck
		} else if err != nil {
			return fmt.Errorf("VCS check module read: %w", err)
		}
		return nil
	}
	err := s.checks.Stacks.Hold(ctx, b.Account, b.Stack)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return ErrNoCheck
	} else if err != nil {
		return fmt.Errorf("VCS check stack hold: %w", err)
	}
	return nil
}

// moduleTest is a module test run as the modules aggregate reads it.
type moduleTest struct {
	slug, name string
	negative   bool
	run        runsapi.CheckRun
}

// passed reports whether t's run ended as its case expects: a negative
// case passes by failing.
//
// ref: decision 0012 § "Aggregates (D11)"; Spacelift as observed, 2026-12-19
func (t moduleTest) passed() bool {
	if t.negative {
		return t.run.State == kernel.RunStateFailed
	}
	return t.run.State == kernel.RunStateFinished
}

// moduleTests reads the test runs of the newest version, at b's commit, of
// each module of the repository use reaches.
func (s *Service) moduleTests(ctx context.Context, b CheckBinding, use stacksapi.Use) ([]moduleTest, error) {
	if s.checks.Modules == nil {
		return nil, nil
	}
	defaults := []string{}
	if use.Default {
		defaults = append([]string{use.Provider}, use.Aliases...)
	}
	mods, err := s.checks.Modules.ByRepository(ctx, b.Account, use.Integration, defaults, b.Namespace, b.Repository)
	if err != nil || len(mods) == 0 {
		return nil, err //nolint:wrapcheck // the registry names the read
	}
	slugs := make(map[kernel.ULID]string, len(mods))
	ids := make([]kernel.ULID, 0, len(mods))
	for _, m := range mods {
		slugs[m.ID] = m.Slug
		ids = append(ids, m.ID)
	}
	tests, err := s.checks.Modules.CommitTests(ctx, b.Account, ids, b.Commit)
	if err != nil {
		return nil, err //nolint:wrapcheck // the registry names the read
	}
	out := make([]moduleTest, 0, len(tests))
	for _, t := range tests {
		fact, err := s.checks.Facts.Run(ctx, b.Account, t.Run)
		if errors.Is(err, runsapi.ErrCheckRunNotFound) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("VCS aggregate test run: %w", err)
		}
		out = append(out, moduleTest{slug: slugs[t.Module], name: t.Name, negative: t.Negative, run: fact})
	}
	return out, nil
}

// modulesReport is the infraweave/modules aggregate over tests: queued or
// in progress until every test run has ended, then failure if any did not
// end as its case expects and success otherwise, one line per test run.
func modulesReport(report port.CheckReport, tests []moduleTest) port.CheckReport {
	ended, queued, failed := true, true, false
	var summary strings.Builder
	for _, t := range tests {
		state := string(t.run.State)
		if t.run.State.Terminal() {
			if !t.passed() {
				failed = true
			} else if t.negative {
				state += " (expected)"
			}
		} else {
			ended = false
			if s, ok := checkState(t.run.State, nil); !ok || s != port.CheckQueued {
				queued = false
			}
		}
		fmt.Fprintf(&summary, "%s/%s: %s\n", t.slug, t.name, state)
	}
	switch {
	case !ended && queued:
		report.State = port.CheckQueued
	case !ended:
		report.State = port.CheckInProgress
	case failed:
		report.State = port.CheckFailure
	default:
		report.State = port.CheckSuccess
	}
	report.Title = fmt.Sprintf("%d test runs", len(tests))
	report.Summary = summary.String()
	return report
}

// ReportModulePush commits a failed no-run check for a push its module
// refused, named for the module, whatever the integration's check mode, as
// the module's own commit status.
//
// ref: Spacelift as observed, 2026-12-23: a push whose module_version is banana failed the module's commit status (C353)
func (s *Service) ReportModulePush(ctx context.Context, input port.ModulePushFeedback) error {
	if !tx.In(ctx) {
		return queue.ErrNoTransaction
	}
	if s.checks == nil || input.Account.IsZero() || input.Module.IsZero() || input.Delivery.IsZero() || input.Integration.IsZero() ||
		!port.ValidCommit(input.Commit) || input.Reason == "" {
		return ErrCheckReport
	}
	now := s.checks.Now().UTC().Truncate(time.Microsecond)
	b, err := s.selectModuleCheck(ctx, input.Account, runsapi.CheckRun{Module: input.Module, Type: kernel.RunTypeTesting, CommitSHA: input.Commit, CreatedAt: now})
	if errors.Is(err, ErrNoCheck) {
		return nil
	}
	if err != nil {
		return err
	}
	if b.Integration != input.Integration {
		return ErrCheckReport
	}
	data, _ := json.Marshal([]any{input.Delivery, input.Module, input.Commit})
	sum := sha256.Sum256(data)
	b.Key, b.Run = "push:"+hex.EncodeToString(sum[:]), kernel.ULID{}
	b.Push = &PushCheck{Failed: true, Message: port.CheckText(input.Reason, 8192), Reason: port.CheckText(input.Reason, 255)}
	body, err := json.Marshal(CheckRequest{Binding: b, Name: individualName(b), Sequence: now.UnixNano()})
	if err != nil {
		return fmt.Errorf("VCS module push check encoding: %w", err)
	}
	return s.enqueueCheck(ctx, vcsapi.FeedbackTarget{Account: input.Account.ULID, Job: ReportCheck.Name, Payload: body})
}

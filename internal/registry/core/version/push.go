package version

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// Pushed applies p, a push to its module's repository. A push to the
// module's tracked branch records its commit as the tracked one, whatever
// its outcome. A tracking push releases, with no triggeredBy, the number
// p names, else the one its commit's configuration file names, else
// DefaultNumber, unless a PENDING or ACTIVE version holds it. A held
// number, a disabled module and a file that does not parse release nothing
// and answer nil, so the push is neither retried nor reported. A number
// that is no version releases nothing and answers a *PushRefused, which
// the push's commit reports. A proposing push tests p's commit and
// releases nothing. Only p's commit is read.
//
// ref: decision 0014 § "Module versions"; the maintainer's decision 8c of 2026-12-19
// ref: Spacelift as observed, 2026-12-19: "created nothing while 0.1.0 was held (silently)"
// ref: Spacelift as observed, 2026-12-19: a push to a disabled module "creates nothing, and enabling the module afterwards creates nothing for that commit"
// ref: Spacelift as observed, 2026-12-20: a file that is not YAML created no version and surfaced no error; the module's commit followed the new head
// ref: Spacelift as observed, 2026-12-23: a number that is no version created no version and failed the commit status with "could not parse module version: invalid semantic version" (C353)
func (s *Service) Pushed(ctx context.Context, p registryapi.Push) error {
	m, err := s.modules.ByID(ctx, p.Account, p.Module)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if p.Tag == "" && p.Branch == m.Branch {
		if err := s.modules.SetTrackedCommit(ctx, m.Account, m.ID, p.Commit); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
	}
	if m.Disabled || p.Outcome != registryapi.PushTrack && p.Outcome != registryapi.PushPropose {
		return nil
	}
	if p.Outcome == registryapi.PushPropose {
		return s.proposed(ctx, m, p)
	}
	src, err := s.source()
	if err != nil {
		return err
	}
	commit, err := src.Resolve(ctx, m.Account, m.ID, p.Commit)
	if err != nil {
		return err //nolint:wrapcheck // the vcs domain names the read
	}
	_, err = s.release(ctx, m, src, commit, releaseInput{Number: p.ModuleVersion})
	if _, held := errors.AsType[*InUseError](err); held {
		return nil
	}
	if invalid, ok := errors.AsType[*kernel.Invalid](err); ok {
		if invalid.Detail == ErrFormat.Error() {
			return &registryapi.PushRefused{Reason: ErrFormat.Error()}
		}
		return nil
	}
	return err
}

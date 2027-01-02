package entitlement

import (
	"context"
	"errors"
	"slices"

	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/features/core/catalogue"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
)

// PreviewStore is what the service needs of storage for feature previews;
// pg.Store is one. Every method joins the transaction ctx carries.
type PreviewStore interface {
	// FeaturePreviews reads acct's opt-in, false for an account that has
	// never set it.
	FeaturePreviews(ctx context.Context, acct kernel.AccountID) (bool, error)
	// SetFeaturePreviews sets acct's opt-in and notifies AccountKey(acct)
	// on infraweave_invalidate when the write commits.
	SetFeaturePreviews(ctx context.Context, acct kernel.AccountID, enabled bool) error
	// PersonalFeaturePreviews reads member's setting in acct, true for a
	// member who has never opted out.
	PersonalFeaturePreviews(ctx context.Context, acct kernel.AccountID, member kernel.MemberID) (bool, error)
	SetPersonalFeaturePreviews(ctx context.Context, acct kernel.AccountID, member kernel.MemberID, enabled bool) error
	// PersonalFeaturePreviewOptOuts reads the features in preview that
	// member has opted out of one by one in acct, in name order.
	PersonalFeaturePreviewOptOuts(ctx context.Context, acct kernel.AccountID, member kernel.MemberID) ([]string, error)
	// SetPersonalFeaturePreview sets member's setting for feature in acct.
	SetPersonalFeaturePreview(ctx context.Context, acct kernel.AccountID, member kernel.MemberID, feature string, enabled bool) error
	// RemoveMember deletes member's settings in acct, for every preview
	// and for each one.
	RemoveMember(ctx context.Context, acct kernel.AccountID, member kernel.MemberID) error
}

var _ featuresapi.Previews = (*Service)(nil)

// preview reports whether feature is in preview.
func (s *Service) preview(feature string) bool {
	return slices.ContainsFunc(s.previews(), func(f catalogue.Feature) bool { return f.Name == feature })
}

// optedIn reports whether acct has opted in to feature previews; a zero
// acct has no setting and has not.
func (s *Service) optedIn(ctx context.Context, acct kernel.AccountID) (bool, error) {
	if acct.IsZero() {
		return false, nil
	}
	return s.FeaturePreviewsEnabled(ctx, acct)
}

// FeaturePreviewsEnabled reads acct's opt-in to feature previews through
// the replica's snapshot, which Invalidate drops on AccountKey(acct).
func (s *Service) FeaturePreviewsEnabled(ctx context.Context, acct kernel.AccountID) (bool, error) {
	s.mu.Lock()
	on, ok := s.accounts[acct]
	gen := s.gen
	s.mu.Unlock()
	if ok {
		return on, nil
	}
	on, err := s.store.FeaturePreviews(ctx, acct)
	if err != nil {
		return false, err //nolint:wrapcheck // the store names itself
	}
	s.keep(gen, func() { s.accounts[acct] = on })
	return on, nil
}

// SetFeaturePreviewsEnabled sets acct's opt-in. This replica drops its
// snapshot of it when the write commits, and every other replica when the
// write's notification arrives.
func (s *Service) SetFeaturePreviewsEnabled(ctx context.Context, acct kernel.AccountID, enabled bool) error {
	return s.store.SetFeaturePreviews(ctx, acct, enabled) //nolint:wrapcheck // as above
}

// PersonalFeaturePreviewsEnabled reads member's setting in acct. No
// feature lookup reads it, so the replica keeps no snapshot of it.
func (s *Service) PersonalFeaturePreviewsEnabled(ctx context.Context, acct kernel.AccountID, member kernel.MemberID) (bool, error) {
	return s.store.PersonalFeaturePreviews(ctx, acct, member) //nolint:wrapcheck // as above
}

// SetPersonalFeaturePreviewsEnabled sets member's setting in acct.
func (s *Service) SetPersonalFeaturePreviewsEnabled(ctx context.Context, acct kernel.AccountID, member kernel.MemberID, enabled bool) error {
	return s.store.SetPersonalFeaturePreviews(ctx, acct, member, enabled) //nolint:wrapcheck // as above
}

// RemoveMember deletes member's settings in acct, for every preview and
// for each one.
func (s *Service) RemoveMember(ctx context.Context, acct kernel.AccountID, member kernel.MemberID) error {
	return s.store.RemoveMember(ctx, acct, member) //nolint:wrapcheck // as above
}

// Active reports whether a preview is active for a caller: held, the
// account's entitlement holds it; optedIn, the account has opted in to
// feature previews; personal, the member's own setting for every preview,
// nil for a principal that names no member; and feature, the member's own
// setting for this preview, true for a principal that names no member.
//
// ref: decision 0021
func Active(held, optedIn bool, personal *bool, feature bool) bool {
	return held && optedIn && (personal == nil || *personal) && feature
}

// PreviewStatus is one feature in preview, whether the organization's plan
// includes it, whether it is active for the caller and the member's own setting for it.
type PreviewStatus struct {
	catalogue.Feature
	// Held is whether the organization's entitlement holds the preview,
	// whatever the account and the member chose.
	Held   bool
	Active bool
	// PersonalEnabled is false while the member has opted out of this
	// preview alone; it is true for a principal that names no member.
	PersonalEnabled bool
}

// Previews are the feature previews as one principal sees them.
type Previews struct {
	// Features are every preview features.disabled leaves, in catalogue
	// order.
	Features []PreviewStatus
	// Account is the account's opt-in.
	Account bool
	// Personal is the member's own setting; nil for a principal that names
	// no member.
	Personal *bool
}

// ErrNoMember refuses a personal setting to a principal that names no
// member, such as an API key that is not personal or a run.
var ErrNoMember = errors.New("features: the principal names no member")

// ErrNoPreview refuses a personal setting for a key that names no feature
// the catalogue marks in preview.
var ErrNoPreview = errors.New("features: no such feature preview")

// personal is the member's settings that p reads: for every preview, nil
// for a principal that names no member, and the previews the member opted
// out of one by one.
type personal struct {
	all      *bool
	optedOut []string
}

// readPersonal reads p's member's settings; a principal that names no
// member has none.
func (s *Service) readPersonal(ctx context.Context, p kernel.Principal) (personal, error) {
	if p.MemberID.IsZero() {
		return personal{}, nil
	}
	on, err := s.PersonalFeaturePreviewsEnabled(ctx, p.AccountID, p.MemberID)
	if err != nil {
		return personal{}, err
	}
	out, err := s.store.PersonalFeaturePreviewOptOuts(ctx, p.AccountID, p.MemberID)
	if err != nil {
		return personal{}, err //nolint:wrapcheck // the store names itself
	}
	return personal{all: &on, optedOut: out}, nil
}

// FeaturePreviews reads the feature previews for p: each preview the
// installation has not switched off, active when p's organization holds
// it, p's account has opted in and, for a principal that names a member,
// the member has not opted out; the account's opt-in; and the member's
// own setting.
func (s *Service) FeaturePreviews(ctx context.Context, p kernel.Principal) (Previews, error) {
	account, err := s.optedIn(ctx, p.AccountID)
	if err != nil {
		return Previews{}, err
	}
	mine, err := s.readPersonal(ctx, p)
	if err != nil {
		return Previews{}, err
	}
	return s.featurePreviews(ctx, p, account, mine)
}

// SetAccountFeaturePreviews sets the opt-in of p's account and answers
// the feature previews as p sees them with enabled applied. The snapshot
// takes the write only once it commits, which inside a caller's
// transaction is after this returns, so the answer uses enabled rather
// than reading the opt-in back.
func (s *Service) SetAccountFeaturePreviews(ctx context.Context, p kernel.Principal, enabled bool) (Previews, error) {
	err := s.recorded(ctx, p, audit.AccountSetFeaturePreviewsEnabled, p.AccountID.ULID, func(ctx context.Context) error {
		return s.SetFeaturePreviewsEnabled(ctx, p.AccountID, enabled)
	})
	if err != nil {
		return Previews{}, err
	}
	mine, err := s.readPersonal(ctx, p)
	if err != nil {
		return Previews{}, err
	}
	return s.featurePreviews(ctx, p, enabled, mine)
}

// SetPersonalFeaturePreviews sets the setting of p's member and answers
// the feature previews as p sees them with enabled applied. A principal
// that names no member has no setting and is ErrNoMember.
func (s *Service) SetPersonalFeaturePreviews(ctx context.Context, p kernel.Principal, enabled bool) (Previews, error) {
	if p.MemberID.IsZero() {
		return Previews{}, ErrNoMember
	}
	err := s.recorded(ctx, p, audit.UserSetFeaturePreviewsEnabled, p.MemberID.ULID, func(ctx context.Context) error {
		return s.SetPersonalFeaturePreviewsEnabled(ctx, p.AccountID, p.MemberID, enabled)
	})
	if err != nil {
		return Previews{}, err
	}
	return s.afterPersonalWrite(ctx, p)
}

// SetPersonalFeaturePreview sets the setting of p's member for the
// preview feature and answers the feature previews as p sees them with
// enabled applied; the member's setting for every preview is unchanged.
// A principal that names no member is ErrNoMember, whatever feature
// names, and a feature the catalogue does not mark in preview is
// ErrNoPreview. A preview the installation switches off keeps the
// setting, which applies once it is switched on again.
func (s *Service) SetPersonalFeaturePreview(ctx context.Context, p kernel.Principal, feature string, enabled bool) (Previews, error) {
	if p.MemberID.IsZero() {
		return Previews{}, ErrNoMember
	}
	if !s.preview(feature) {
		return Previews{}, ErrNoPreview
	}
	err := s.recorded(ctx, p, audit.UserSetFeaturePreviewEnabled, p.MemberID.ULID, func(ctx context.Context) error {
		//nolint:wrapcheck // the store names itself
		return s.store.SetPersonalFeaturePreview(ctx, p.AccountID, p.MemberID, feature, enabled)
	})
	if err != nil {
		return Previews{}, err
	}
	return s.afterPersonalWrite(ctx, p)
}

// recorded runs write and records, in the same transaction, that p did
// action to the account or member id.
func (s *Service) recorded(ctx context.Context, p kernel.Principal, action string, id kernel.ULID, write func(context.Context) error) error {
	return s.inTx(ctx, func(ctx context.Context) error {
		if err := write(ctx); err != nil {
			return err
		}
		return audit.Change(ctx, p, action, audit.Resource("", id, "", "")) //nolint:wrapcheck // the trail names the write
	})
}

// afterPersonalWrite answers the feature previews as p sees them after a
// write of p's member's settings, which the transaction ctx carries reads
// back.
func (s *Service) afterPersonalWrite(ctx context.Context, p kernel.Principal) (Previews, error) {
	account, err := s.optedIn(ctx, p.AccountID)
	if err != nil {
		return Previews{}, err
	}
	mine, err := s.readPersonal(ctx, p)
	if err != nil {
		return Previews{}, err
	}
	return s.featurePreviews(ctx, p, account, mine)
}

// featurePreviews lists the previews for p given the account's opt-in and
// the member's own settings.
func (s *Service) featurePreviews(ctx context.Context, p kernel.Principal, account bool, mine personal) (Previews, error) {
	out := Previews{Account: account, Personal: mine.all, Features: []PreviewStatus{}}
	for _, f := range s.previews() {
		if s.switchedOff(f.Name) {
			continue
		}
		held := true
		if !p.OrganizationID.IsZero() {
			err := s.inTier(ctx, p.OrganizationID, f.Name)
			if _, refused := errors.AsType[*Refusal](err); refused {
				held = false
			} else if err != nil {
				return Previews{}, err
			}
		}
		on := !slices.Contains(mine.optedOut, f.Name)
		out.Features = append(out.Features, PreviewStatus{
			Feature: f, Held: held, Active: Active(held, out.Account, out.Personal, on), PersonalEnabled: on,
		})
	}
	return out, nil
}

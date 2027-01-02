package catalogue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/weaveplatform/infraweave/internal/iac/version"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/vendors/adapters/index"
	vendorsapi "github.com/weaveplatform/infraweave/internal/vendors/api"
)

// Store keeps each vendor's releases.
type Store interface {
	// Add stores the releases of kind it does not hold, and reports how
	// many it added.
	Add(ctx context.Context, kind vendorsapi.Vendor, rs []index.Release) (int, error)
	// Versions are the stored releases of kind, in no order.
	Versions(ctx context.Context, kind vendorsapi.Vendor) ([]string, error)
}

// Kinds are the vendors the catalogue lists, in the order a refresh reads
// their indexes.
var Kinds = []vendorsapi.Vendor{vendorsapi.Terraform, vendorsapi.OpenTofu, vendorsapi.Terragrunt}

// Service is the version catalogue.
type Service struct {
	store   Store
	indexes map[vendorsapi.Vendor]index.Reader
}

// New is the catalogue over store, refreshed from indexes, one reader
// for each of Kinds.
func New(store Store, indexes map[vendorsapi.Vendor]index.Reader) *Service {
	return &Service{store: store, indexes: indexes}
}

// Refresh reads each vendor's index and stores the releases it lists that
// the store does not hold. An index it cannot read is logged and leaves
// that vendor's stored releases as they are, so a vendor's outage never
// empties the catalogue. An unreadable index of a vendor with no stored
// release fails the refresh once every index was read, for the queue to
// retry, because nobody can choose a version of it until one read succeeds;
// the store failing fails it at once.
//
// A retry reads only the indexes of vendors with no stored release: GitHub
// allows an address 60 reads an hour, and a whole refresh takes ten of them.
func (s *Service) Refresh(ctx context.Context, log *slog.Logger, retry bool) error {
	var missing []error
	for _, kind := range Kinds {
		r, ok := s.indexes[kind]
		if !ok {
			continue
		}
		held, err := s.store.Versions(ctx, kind)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if retry && len(held) > 0 {
			continue
		}
		rs, err := r.Releases(ctx)
		if err != nil {
			log.Warn("release index unreadable; the stored releases stand",
				"vendor", string(kind), "stored", len(held), "error", err)
			if len(held) == 0 {
				missing = append(missing, fmt.Errorf("no %s release is known: %w", kind, err))
			}
			continue
		}
		n, err := s.store.Add(ctx, kind, rs)
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		log.Debug(
			"release index refreshed",
			"vendor",
			string(kind),
			"releases",
			len(rs),
			"added",
			n,
		)
	}
	return errors.Join(missing...)
}

// Versions are kind's stored releases, newest first.
func (s *Service) Versions(ctx context.Context, kind vendorsapi.Vendor) ([]string, error) {
	rs, err := s.releases(ctx, kind)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Version.String()
	}
	return out, nil
}

// constraintsPointer is the effective version operations' parameter.
const constraintsPointer = "#/query/constraints"

// Effective is the newest stored release of kind that constraints allow.
func (s *Service) Effective(ctx context.Context, kind vendorsapi.Vendor, constraints string) (string, error) {
	cs, err := version.ParseConstraints(constraints)
	if err != nil {
		return "", &kernel.Invalid{
			Detail: "The version constraints do not parse.",
			Errors: []kernel.FieldError{{
				Pointer: constraintsPointer, Reason: kernel.ReasonFormat, Message: err.Error(),
			}},
		}
	}
	rs, err := s.releases(ctx, kind)
	if err != nil {
		return "", err
	}
	r, ok := index.Resolve(rs, cs)
	if !ok {
		return "", &kernel.Invalid{
			Detail: fmt.Sprintf(
				"No %s version the catalogue lists satisfies the constraints.",
				kind,
			),
			Errors: []kernel.FieldError{{
				Pointer: constraintsPointer, Reason: kernel.ReasonRule,
				Message: fmt.Sprintf("No listed %s version satisfies %q.", kind, constraints),
			}},
		}
	}
	return r.Version.String(), nil
}

// ErrStored is a stored release that does not parse, which the refresh
// never stores.
var ErrStored = errors.New("a stored release does not parse")

// releases are kind's stored releases, newest first.
func (s *Service) releases(ctx context.Context, kind vendorsapi.Vendor) ([]index.Release, error) {
	versions, err := s.store.Versions(ctx, kind)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := make([]index.Release, len(versions))
	for i, raw := range versions {
		v, err := version.Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: %s %q", ErrStored, kind, raw)
		}
		out[i] = index.Release{Version: v}
	}
	slices.SortFunc(out, func(a, b index.Release) int { return b.Version.Compare(a.Version) })
	return out, nil
}

package images

import (
	"context"
	"strings"
	"unicode"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/runnerimages"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// DefaultPrivate is the account read's fallback and Terraform/Terragrunt
// environment. Launchers and acceptance use the same generated digest pin.
const DefaultPrivate = runnerimages.Terraform

// maxLength bounds an image reference, as Docker's own references are.
const maxLength = 255

// Images are an account's default runner images for runs on private and
// on public pools; nil takes the launcher's configured default, else the
// stack's vendor image.
type Images struct {
	Private *string
	Public  *string
}

// Store is what the service needs of the images' storage.
type Store interface {
	// RunnerImages reads acct's images, both nil when it sets none.
	RunnerImages(ctx context.Context, acct kernel.AccountID) (Images, error)
	// SetRunnerImages writes acct's images.
	SetRunnerImages(ctx context.Context, acct kernel.AccountID, in Images) error
}

// Service is the default runner images' logic.
type Service struct {
	store Store
	db    tx.Beginner
}

// New returns the service over store, whose writes it makes in db.
func New(store Store, db tx.Beginner) *Service { return &Service{store: store, db: db} }

// Private answers the account's default for private pools, or DefaultPrivate
// when none is set. The launcher selects each run's vendor fallback.
func (s *Service) Private(ctx context.Context, acct kernel.AccountID) (string, error) {
	in, err := s.store.RunnerImages(ctx, acct)
	if err != nil {
		return "", err //nolint:wrapcheck // the store names the read
	}
	if in.Private != nil {
		return *in.Private, nil
	}
	return DefaultPrivate, nil
}

// Public answers the account's default for the public pool, or
// DefaultPrivate, the same infraweave Terraform image, when none is set.
// It is what the account reads; a run's own image precedence is the
// launcher's.
func (s *Service) Public(ctx context.Context, acct kernel.AccountID) (string, error) {
	in, err := s.store.RunnerImages(ctx, acct)
	if err != nil {
		return "", err //nolint:wrapcheck // the store names the read
	}
	if in.Public != nil {
		return *in.Public, nil
	}
	return DefaultPrivate, nil
}

// Set replaces p's account's images with in's and answers them as stored: each
// trimmed, an empty one nil. The route has decided ACCOUNT_ADMIN.
func (s *Service) Set(ctx context.Context, p kernel.Principal, in Images) (Images, error) {
	var errs []kernel.FieldError
	in.Private = clean(in.Private, "/privateWorkerPoolRunnerImage", &errs)
	in.Public = clean(in.Public, "/publicWorkerPoolRunnerImage", &errs)
	if len(errs) > 0 {
		return Images{}, &kernel.Invalid{Detail: "The runner images are refused.", Errors: errs}
	}
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if err := s.store.SetRunnerImages(ctx, p.AccountID, in); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		//nolint:wrapcheck // the trail names the write
		return audit.Change(ctx, p, audit.AccountUpdateDefaultWorkerPoolRunnerImages, audit.Resource("", p.AccountID.ULID, "", ""))
	})
	if err != nil {
		return Images{}, err //nolint:wrapcheck // each write in the transaction names itself
	}
	return in, nil
}

// clean is image trimmed, nil when empty, refusing at pointer one that
// is too long or holds a space or a control character.
func clean(image *string, pointer string, errs *[]kernel.FieldError) *string {
	if image == nil {
		return nil
	}
	v := strings.TrimSpace(*image)
	switch {
	case v == "":
		return nil
	case len(v) > maxLength:
		*errs = append(*errs, kernel.FieldError{
			Pointer: pointer, Reason: kernel.ReasonMaxLength,
			Message: "An image reference is at most 255 characters.",
		})
	case strings.IndexFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0:
		*errs = append(*errs, kernel.FieldError{
			Pointer: pointer, Reason: kernel.ReasonRule,
			Message: "An image reference holds no space or control character.",
		})
	}
	return &v
}

package version

import (
	"context"
	"errors"
	"io"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
)

// ErrGone reports a download URL's version that no longer exists, deleted
// by retention or with its stack.
var ErrGone = errors.New("the state version is gone")

// Download opens acct's stack's version, streaming unsealed: ErrGone when
// the version, or its object, no longer exists. The caller closes the
// contents.
func (s *Service) Download(ctx context.Context, acct kernel.AccountID, stack, version kernel.ULID) (model.Version, io.ReadCloser, error) {
	v, ok, err := s.store.Version(ctx, acct, version)
	switch {
	case err != nil:
		return model.Version{}, nil, err //nolint:wrapcheck // the store names the read
	case !ok || v.Stack != stack:
		return model.Version{}, nil, ErrGone
	}
	r, err := s.objects.Open(ctx, objectstore.States, v.Key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return model.Version{}, nil, ErrGone
	}
	if err != nil {
		return model.Version{}, nil, err //nolint:wrapcheck // the objects name the key
	}
	return v, r, nil
}

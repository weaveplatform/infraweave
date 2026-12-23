package provider

import (
	"context"
	"errors"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// ErrPlatform reports a platform a PUBLISHED version was not built for,
// which the protocol answers apart from a version it does not list.
//
// ref: C388
var ErrPlatform = errors.New("registry: platform not supported")

// Release is a PUBLISHED version and the platforms it is built for, by OS
// and architecture.
type Release struct {
	Version   port.ProviderVersion
	Platforms []port.ProviderPlatform
}

// Provider reads acct's provider typ; port.ErrNotFound when the account
// lacks it.
func (s *Versions) Provider(ctx context.Context, acct kernel.AccountID, typ string) (port.Provider, error) {
	return s.providers.Provider(ctx, acct, typ, port.NoLock) //nolint:wrapcheck // the store names the read
}

// Reads reports whether p holds SPACE_READ on prov's space, directly or
// through inheritance.
func (s *Versions) Reads(ctx context.Context, p kernel.Principal, prov port.Provider) (bool, error) {
	return s.authz.Authorize(ctx, p, accessapi.ActionSpaceRead, prov.Space) //nolint:wrapcheck // the snapshot's read names itself
}

// Published lists the PUBLISHED versions of acct's provider typ by number
// ascending, in semantic version precedence: a draft is not yet usable and
// a revoked version no longer is.
//
// ref: decision 0014 § "Provider protocol"; C388; Spacelift's schema, "The version is published, and ready to be used."
func (s *Versions) Published(ctx context.Context, acct kernel.AccountID, typ string) ([]Release, error) {
	versions, err := s.store.ProviderVersionsOf(ctx, acct, typ)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	platforms, err := s.store.PlatformsOf(ctx, acct, typ)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	out := []Release{}
	for _, v := range versions {
		if Status(v.Status) == Published {
			out = append(out, Release{Version: v, Platforms: platforms[v.ID]})
		}
	}
	// ValidNumber accepts a field too large for Parse, whose version sorts
	// first, as 0.0.0.
	numbers := make(map[kernel.ULID]version.Number, len(out))
	for _, r := range out {
		numbers[r.Version.ID], _ = version.Parse(r.Version.Number)
	}
	slices.SortStableFunc(out, func(a, b Release) int {
		return numbers[a.Version.ID].Compare(numbers[b.Version.ID])
	})
	return out, nil
}

// Package is what a version has for one platform: the platform with its
// archive, the name the archive is served as, and the key that signed the
// version's SHA256SUMS file.
type Package struct {
	Version  port.ProviderVersion
	Platform port.ProviderPlatform
	Filename string
	Key      port.GPGKey
}

// Package reads what the PUBLISHED version number of acct's provider typ
// has for os and arch; port.ErrNotFound when the provider has no such
// version and ErrPlatform when the version no such platform. The key is
// read whether or not it is revoked, since the version stays signed by it.
//
// ref: decision 0014 § "Provider protocol", § "GPG keys"
func (s *Versions) Package(ctx context.Context, acct kernel.AccountID, typ, number, os, arch string) (Package, error) {
	v, err := s.store.ProviderVersionByNumber(ctx, acct, typ, number)
	if err != nil {
		return Package{}, err //nolint:wrapcheck // the store names the read
	}
	if Status(v.Status) != Published {
		return Package{}, port.ErrNotFound
	}
	pl, err := s.platform(ctx, acct, v.ID, os, arch)
	if err != nil {
		return Package{}, err
	}
	if pl == nil {
		return Package{}, ErrPlatform
	}
	key, err := s.keys.Resolve(ctx, acct, v.KeyID)
	if err != nil {
		return Package{}, err //nolint:wrapcheck // the key service names the read
	}
	return Package{
		Version: v, Platform: *pl, Filename: ArchiveName(v.Provider, v.Number, pl.OS, pl.Arch), Key: key,
	}, nil
}

// Artifact is the object key of acct's version id's file named filename,
// whatever the version's status; a *Missing when acct lacks the version or
// its Artifacts lists no such file.
func (s *Versions) Artifact(ctx context.Context, acct kernel.AccountID, id kernel.ULID, filename string) (string, error) {
	v, err := s.version(ctx, acct, id, port.NoLock)
	if err != nil {
		return "", err
	}
	platforms, err := s.store.Platforms(ctx, acct, id)
	if err != nil {
		return "", err //nolint:wrapcheck // the store names the read
	}
	files, err := s.Artifacts(ctx, v, platforms)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if f.Name == filename {
			return f.Upload.Key, nil
		}
	}
	return "", &Missing{Kind: "artifact", ID: filename}
}

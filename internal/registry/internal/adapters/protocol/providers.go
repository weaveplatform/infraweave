package protocol

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

// ProvidersBase is the base path of the provider registry protocol.
const ProvidersBase = "/registry/providers/v1/"

// ProviderVersionsPattern is the route of a provider's versions.
const ProviderVersionsPattern = ProvidersBase + "{namespace}/{type}/versions"

// ProviderDownloadPattern is the route of the package a provider version
// has for a platform.
const ProviderDownloadPattern = ProvidersBase + "{namespace}/{type}/{version}/download/{os}/{arch}"

// OtherProvidersPattern is the route of every other path under
// ProvidersBase, which the protocol answers as not found.
const OtherProvidersPattern = ProvidersBase + "*"

// Providers reads what the provider protocol answers; provider.Versions
// is one.
type Providers interface {
	// Provider reads acct's provider typ; port.ErrNotFound when the
	// account lacks it.
	Provider(ctx context.Context, acct kernel.AccountID, typ string) (port.Provider, error)
	// Published lists the PUBLISHED versions of acct's provider typ with
	// their platforms, oldest first.
	Published(ctx context.Context, acct kernel.AccountID, typ string) ([]provider.Release, error)
	// Package reads what the version number of acct's provider typ has for
	// a platform; port.ErrNotFound when it is not PUBLISHED or has none.
	Package(ctx context.Context, acct kernel.AccountID, typ, number, os, arch string) (provider.Package, error)
	// Reads reports whether p holds SPACE_READ on prov's space.
	Reads(ctx context.Context, p kernel.Principal, prov port.Provider) (bool, error)
}

// providerDocument is the answer of a provider's versions.
type providerDocument struct {
	Versions []providerVersion `json:"versions"`
}

type providerVersion struct {
	Version   string             `json:"version"`
	Protocols []string           `json:"protocols"`
	Platforms []providerPlatform `json:"platforms"`
}

type providerPlatform struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
}

// packageDocument is the answer of a provider's download. The protocol
// fixes its members' names.
//
//nolint:tagliatelle // the provider registry protocol's names
type packageDocument struct {
	Protocols           []string    `json:"protocols"`
	OS                  string      `json:"os"`
	Arch                string      `json:"arch"`
	Filename            string      `json:"filename"`
	DownloadURL         string      `json:"download_url"`
	ShasumsURL          string      `json:"shasums_url"`
	ShasumsSignatureURL string      `json:"shasums_signature_url"`
	Shasum              string      `json:"shasum"`
	SigningKeys         signingKeys `json:"signing_keys"`
}

//nolint:tagliatelle // the provider registry protocol's names
type signingKeys struct {
	GPGPublicKeys []gpgPublicKey `json:"gpg_public_keys"`
}

//nolint:tagliatelle // the provider registry protocol's names
type gpgPublicKey struct {
	KeyID      string `json:"key_id"`
	ASCIIArmor string `json:"ascii_armor"`
}

// provider is the provider the request's path names, of the account its
// namespace names, when the caller may read it. It answers the refusal
// itself and reports false otherwise: 401 to a caller with no credential,
// who learns nothing of whether the provider exists, and 404 to every
// other for a provider it may not read, an unknown one and a namespace
// that names no account alike.
//
// ref: decision 0014 § "Authentication and authorization"; C385; C386
func (h *Handler) provider(w http.ResponseWriter, r *http.Request) (port.Provider, bool) {
	if !h.allowed(w, r, ProvidersFeature) {
		return port.Provider{}, false
	}
	ctx := r.Context()
	var (
		prov port.Provider
		read bool
	)
	p, known := kernel.PrincipalFrom(ctx)
	owner, err := h.d.Accounts.Find(ctx, chi.URLParam(r, "namespace"))
	if err == nil {
		prov, err = h.d.Providers.Provider(ctx, owner.ID, chi.URLParam(r, "type"))
	}
	if err == nil {
		read, err = h.readsProvider(ctx, p, prov)
	}
	switch {
	case err != nil && !errors.Is(err, accessapi.ErrNoAccount) && !errors.Is(err, port.ErrNotFound):
		unavailable(w)
	case read:
		return prov, true
	case !known:
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	default:
		noProvider(w)
	}
	return port.Provider{}, false
}

// readsProvider reports whether p, the zero principal for a caller with
// no credential, reads prov: a public provider is everyone's, and any
// other is read by a principal of its account that holds SPACE_READ on its
// space or is the live run of a module of that space.
//
// ref: decision 0014 § "Authentication and authorization"; C135
func (h *Handler) readsProvider(ctx context.Context, p kernel.Principal, prov port.Provider) (bool, error) {
	if prov.Public {
		return true, nil
	}
	if p.AccountID != prov.Account {
		return false, nil
	}
	read, err := h.d.Providers.Reads(ctx, p, prov)
	if err != nil || read || p.Kind != kernel.PrincipalRun || !p.StackID.IsZero() {
		return read, err //nolint:wrapcheck // the authorizer names the read
	}
	return h.ownSpace(ctx, p, prov.Space)
}

// noProvider answers a provider, version or platform the caller is not
// served, in the words Spacelift answers one in.
//
// ref: C385
func noProvider(w http.ResponseWriter) { http.Error(w, "not found", http.StatusNotFound) }

// unknownProviderPath answers a path under ProvidersBase that names no
// operation of the protocol, to every caller: the JSON of Terraform's
// registry protocol, labelled as plain text as Spacelift labels it.
//
// ref: C386
func unknownProviderPath(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, `{"errors":[{"message":"not found"}]}`, http.StatusNotFound)
}

// providerVersions answers the PUBLISHED versions of the provider the
// path names, with the platforms each is built for.
//
// ref: decision 0014 § "Provider protocol"; Spacelift as observed, 2026-12-19
func (h *Handler) providerVersions(w http.ResponseWriter, r *http.Request) {
	prov, ok := h.provider(w, r)
	if !ok {
		return
	}
	releases, err := h.d.Providers.Published(r.Context(), prov.Account, prov.Type)
	if err != nil {
		unavailable(w)
		return
	}
	doc := providerDocument{Versions: []providerVersion{}}
	for _, rel := range releases {
		v := providerVersion{
			Version: rel.Version.Number, Protocols: append([]string{}, rel.Version.ProtocolVersions...),
			Platforms: []providerPlatform{},
		}
		for _, p := range rel.Platforms {
			v.Platforms = append(v.Platforms, providerPlatform{OS: p.OS, Arch: p.Arch})
		}
		doc.Versions = append(doc.Versions, v)
	}
	writeJSON(w, http.StatusOK, doc)
}

// providerDownload answers the package the version the path numbers has
// for its platform: the archive's name and registered checksum, a URL of
// the archive, of the version's SHA256SUMS file and of its signature,
// each read with no credential, and the key that made the signature,
// revoked since or not.
//
// ref: decision 0014 § "Provider protocol", § "Signed file URLs", § "GPG keys"
func (h *Handler) providerDownload(w http.ResponseWriter, r *http.Request) {
	prov, ok := h.provider(w, r)
	if !ok {
		return
	}
	pkg, err := h.d.Providers.Package(r.Context(), prov.Account, prov.Type,
		chi.URLParam(r, "version"), chi.URLParam(r, "os"), chi.URLParam(r, "arch"))
	doc := packageDocument{
		Protocols: append([]string{}, pkg.Version.ProtocolVersions...),
		OS:        pkg.Platform.OS, Arch: pkg.Platform.Arch, Filename: pkg.Filename,
		Shasum: pkg.Platform.Archive.SHA256,
		SigningKeys: signingKeys{GPGPublicKeys: []gpgPublicKey{
			{KeyID: pkg.Key.KeyID, ASCIIArmor: pkg.Key.Armor},
		}},
	}
	for _, f := range []struct {
		url *string
		key string
	}{
		{&doc.DownloadURL, pkg.Platform.Archive.Key},
		{&doc.ShasumsURL, pkg.Version.Sums.Key},
		{&doc.ShasumsSignatureURL, pkg.Version.Signature.Key},
	} {
		if err == nil {
			*f.url, err = h.FileURL(r.Context(), f.key)
		}
	}
	switch {
	case errors.Is(err, port.ErrNotFound), errors.Is(err, objectstore.ErrNotFound):
		noProvider(w)
	case err != nil:
		unavailable(w)
	default:
		writeJSON(w, http.StatusOK, doc)
	}
}

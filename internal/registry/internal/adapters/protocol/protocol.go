package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/registry/filetoken"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// Base is the base path of the module registry protocol.
const Base = "/registry/modules/v1/"

// VersionsPattern is the route of a module's versions.
const VersionsPattern = Base + "{namespace}/{name}/{provider}/versions"

// DownloadPattern is the route of a module version's download.
const DownloadPattern = Base + "{namespace}/{name}/{provider}/{version}/download"

// OtherPattern is the route of every other path under Base, which the
// protocol answers as not found.
const OtherPattern = Base + "*"

// FilesPattern is the route of a signed file download: the token names
// the object, and the name after it, the last segment of the object's
// key, lets a client choose its unpacker by the path's extension.
const FilesPattern = "/registry/files/{token}/{name}"

// The modes a download hands out file URLs in: Presigned, the object
// store's own signed URL, and Proxy, a URL of the server, which streams
// the object.
//
// ref: decision 0014 § "Signed file URLs"
const (
	Presigned = "presigned"
	Proxy     = "proxy"
)

// Store reads what the protocol answers: a module by its slug, and the
// versions it lists.
type Store interface {
	// BySlug reads acct's module slug; port.ErrNotFound when the account
	// lacks it.
	BySlug(ctx context.Context, acct kernel.AccountID, slug string, lock port.Lock) (port.Module, error)
	// ActiveVersion reads the ACTIVE version of acct's module numbered
	// number, yanked or not; version.ErrNotFound when it has none.
	ActiveVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID, number string) (version.Version, error)
	// ListedVersions reads the versions of acct's module the protocol
	// lists: those ACTIVE and not yanked, by number ascending.
	ListedVersions(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]version.Version, error)
	// MarkPulled records at as the last pull of acct's module's version
	// id, unless one is recorded within the minute before at.
	MarkPulled(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, at time.Time) error
}

// Signer signs a GET URL of an object; blobs.Objects is one.
type Signer interface {
	// SignGetFor signs a GET URL of store's key that lives ttl, or
	// answers objectstore.ErrNotFound.
	SignGetFor(ctx context.Context, store objectstore.Name, key string, ttl time.Duration) (objectstore.Signed, error)
}

// Files streams the objects of the modules store in Proxy mode;
// blobs.Objects is one.
type Files interface {
	// Open streams a live object, or answers objectstore.ErrNotFound.
	Open(ctx context.Context, store objectstore.Name, key string) (io.ReadCloser, error)
	// Live reports whether the object is committed and not deleting.
	Live(ctx context.Context, store objectstore.Name, key string) (bool, error)
}

// Rule decides whether a caller reads a module; the sharing service's
// Reads is the registry's one read rule.
type Rule interface {
	Reads(ctx context.Context, p kernel.Principal, m port.Module) (bool, error)
}

// Deps are what the handlers read: the store, the access domain's
// accounts, whose slug is a module's namespace, the read rule, and the
// signer of a download's URL, which lives URLTTL, or ProviderURLTTL for a
// file of a provider's package; a download answers 503
// while Signer is nil. In Proxy mode a download answers a URL under
// PublicURL instead, sealed under Keys, and the file route streams the
// object through Files; Mode is Presigned when empty.
type Deps struct {
	Store    Store
	Accounts accessapi.AccountsBySlug
	Rule     Rule
	Signer   Signer
	URLTTL   time.Duration
	// ProviderURLTTL is apart from URLTTL because Spacelift's provider
	// links live a tenth as long as its module links.
	ProviderURLTTL time.Duration
	Mode           string
	PublicURL      string
	Keys           filetoken.Keys
	Files          Files
	// Features decides whether the caller's organization has modules;
	// nil admits every caller.
	Features featuresapi.Options
	// Runs reads a run principal's run; nil until BindRuns.
	Runs accessapi.Runs
	// Providers reads the providers the provider protocol answers.
	Providers Providers
}

// Handler serves the module registry protocol.
type Handler struct{ d Deps }

// New returns the handler over d.
func New(d Deps) *Handler { return &Handler{d: d} }

// BindRuns makes runs the reader of a run principal's run.
func (h *Handler) BindRuns(runs accessapi.Runs) { h.d.Runs = runs }

// Routes mounts the protocol's routes on r.
func (h *Handler) Routes(r chi.Router) {
	r.Get(VersionsPattern, h.versions)
	r.Get(DownloadPattern, h.download)
	r.Get(OtherPattern, unknown)
	r.Get(ProviderVersionsPattern, h.providerVersions)
	r.Get(ProviderDownloadPattern, h.providerDownload)
	r.Get(OtherProvidersPattern, unknown)
	r.Get(FilesPattern, h.file)
}

// readable is the module the request's path names, of the account its
// namespace names, when the read rule lets the caller, one with no
// credential included, read it; false for a namespace that names no
// account, an unknown module and a module the caller may not read, which
// the protocol answers alike.
//
// ref: decision 0014 § "Authentication and authorization"
func (h *Handler) readable(r *http.Request) (port.Module, bool, error) {
	ctx := r.Context()
	p, _ := kernel.PrincipalFrom(ctx)
	owner, err := h.d.Accounts.Find(ctx, chi.URLParam(r, "namespace"))
	if errors.Is(err, accessapi.ErrNoAccount) {
		return port.Module{}, false, nil
	}
	if err != nil {
		return port.Module{}, false, err //nolint:wrapcheck // the access domain names the read
	}
	id := "terraform-" + chi.URLParam(r, "provider") + "-" + chi.URLParam(r, "name")
	m, err := h.d.Store.BySlug(ctx, owner.ID, id, port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return port.Module{}, false, nil
	}
	if err != nil {
		return port.Module{}, false, err //nolint:wrapcheck // the store names the read
	}
	read, err := h.d.Rule.Reads(ctx, p, m)
	if err != nil {
		return port.Module{}, false, err //nolint:wrapcheck // the rule names its read
	}
	if !read && p.Kind == kernel.PrincipalRun && p.StackID.IsZero() && p.AccountID == m.Account {
		if read, err = h.ownSpace(ctx, p, m.Space); err != nil {
			return port.Module{}, false, err
		}
	}
	return m, read, nil
}

// ownSpace reports whether p, the principal of a run on no stack, is a
// live module-owned run of space: such a run reads its own space's
// modules on the protocol and nothing else, and gains no read on the API.
//
// ref: Spacelift as observed, 2026-12-19
func (h *Handler) ownSpace(ctx context.Context, p kernel.Principal, space kernel.ULID) (bool, error) {
	if h.d.Runs == nil {
		return false, nil
	}
	ra, err := h.d.Runs.RunAccess(ctx, p.AccountID, p.ActorID)
	if errors.Is(err, accessapi.ErrNoSubject) {
		return false, nil
	}
	if err != nil {
		return false, err //nolint:wrapcheck // the runs domain names the read
	}
	return ra.Live && ra.Stack.IsZero() && ra.Space == space, nil
}

// versionsDocument is the answer of versions: one module, its source
// address without the host, and the versions it lists.
type versionsDocument struct {
	Modules []listedModule `json:"modules"`
}

type listedModule struct {
	Source   string          `json:"source"`
	Versions []listedVersion `json:"versions"`
}

// listedVersion is one version as Spacelift lists it: its number, and the
// root module's and each submodule's provider dependencies.
type listedVersion struct {
	Root       listedDirectory   `json:"root"`
	Submodules []listedDirectory `json:"submodules"`
	Version    string            `json:"version"`
}

// listedDirectory is a directory of a version's source: its path, the
// module calls it depends on, which Spacelift lists as none, and its
// required providers.
type listedDirectory struct {
	Dependencies []struct{}       `json:"dependencies"`
	Path         string           `json:"path"`
	Providers    []listedProvider `json:"providers"`
}

type listedProvider struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Source    string `json:"source"`
	Version   string `json:"version"`
}

// versions answers the versions of the module the path names, an empty
// list for a caller who may not read it.
//
// ref: decision 0014 § "Module protocol"; Spacelift as observed, 2026-12-19
func (h *Handler) versions(w http.ResponseWriter, r *http.Request) {
	if !h.allowed(w, r, Feature) {
		return
	}
	source := chi.URLParam(r, "namespace") + "/" + chi.URLParam(r, "name") + "/" + chi.URLParam(r, "provider")
	listed := []listedVersion{}
	m, ok, err := h.readable(r)
	if err != nil {
		unavailable(w)
		return
	}
	if ok {
		vs, err := h.d.Store.ListedVersions(r.Context(), m.Account, m.ID)
		if err != nil {
			unavailable(w)
			return
		}
		for _, v := range vs {
			listed = append(listed, listedOf(v))
		}
	}
	writeJSON(w, http.StatusOK, versionsDocument{Modules: []listedModule{{Source: source, Versions: listed}}})
}

// listedOf is v as versions lists it.
func listedOf(v version.Version) listedVersion {
	out := listedVersion{Version: v.Number.String(), Root: directory(nil), Submodules: []listedDirectory{}}
	if v.Metadata != nil {
		out.Root = directory(&v.Metadata.Root)
		// The root module's path is empty in the protocol, where metadata
		// names it ".".
		out.Root.Path = ""
		for i := range v.Metadata.Submodules {
			out.Submodules = append(out.Submodules, directory(&v.Metadata.Submodules[i]))
		}
	}
	return out
}

// directory is md as versions lists it; the root with no providers when
// md is nil.
func directory(md *modulemetadata.ModuleMetadata) listedDirectory {
	d := listedDirectory{Dependencies: []struct{}{}, Providers: []listedProvider{}}
	if md == nil {
		return d
	}
	d.Path = md.Path
	for _, p := range md.ProviderDependencies {
		d.Providers = append(d.Providers, listedProvider(p))
	}
	return d
}

// writeJSON answers status with body as JSON.
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// A provider's version constraint holds > and <, which the answer
	// keeps as written rather than escaped for HTML.
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(body)
}

// unavailable answers a store that could not be read, as text, with the
// Retry-After a client waits before it tries again.
func unavailable(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Retry-After", "5")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte("service unavailable\n"))
}

// download answers 204 with X-Terraform-Get, a signed URL of the archive
// of the module's ACTIVE version the path's segment numbers, yanked or
// not: a yanked version is not listed, and it downloads. The segment is
// read as ParseSegment reads it, and one that is no number answers 400
// with its error. Every caller who may not read the module, and a segment
// that numbers no ACTIVE version, are answered alike as not found.
//
// ref: decision 0014 § "Module protocol", § "Signed file URLs"; Spacelift as observed, 2026-12-19
func (h *Handler) download(w http.ResponseWriter, r *http.Request) {
	if !h.allowed(w, r, Feature) {
		return
	}
	m, ok, err := h.readable(r)
	if err != nil {
		unavailable(w)
		return
	}
	if !ok {
		notFound(w)
		return
	}
	n, err := version.ParseSegment(chi.URLParam(r, "version"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v, err := h.d.Store.ActiveVersion(r.Context(), m.Account, m.ID, n.String())
	if errors.Is(err, version.ErrNotFound) {
		notFound(w)
		return
	}
	if err != nil {
		unavailable(w)
		return
	}
	got, err := h.FileURL(r.Context(), v.ArchiveKey)
	if errors.Is(err, objectstore.ErrNotFound) {
		notFound(w)
		return
	}
	if err != nil {
		unavailable(w)
		return
	}
	if err := h.d.Store.MarkPulled(r.Context(), m.Account, m.ID, v.ID, time.Now()); err != nil {
		unavailable(w)
		return
	}
	w.Header().Set("X-Terraform-Get", got)
	w.WriteHeader(http.StatusNoContent)
}

// FileURL is a URL that serves the modules store's object key to a client
// with no credential for URLTTL: the object store's signed URL, or in
// Proxy mode the server's own, which is the file route's path with a
// token sealed for the key. It answers objectstore.ErrNotFound for an
// object the store does not hold, and an error marked
// kernel.ErrUnavailable when the server has no store or keys to sign
// with.
//
// ref: decision 0014 § "Signed file URLs"
func (h *Handler) FileURL(ctx context.Context, key string) (string, error) {
	return h.fileURL(ctx, key, h.d.URLTTL)
}

// fileURL is FileURL for a URL that lives ttl.
func (h *Handler) fileURL(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if h.d.Mode != Proxy {
		if h.d.Signer == nil {
			return "", fmt.Errorf("%w: no object store signs file URLs", kernel.ErrUnavailable)
		}
		s, err := h.d.Signer.SignGetFor(ctx, objectstore.Modules, key, ttl)
		return s.URL, err //nolint:wrapcheck // the object store names the key
	}
	if h.d.Keys == nil || h.d.Files == nil {
		return "", fmt.Errorf("%w: no object store or keys serve file URLs", kernel.ErrUnavailable)
	}
	live, err := h.d.Files.Live(ctx, objectstore.Modules, key)
	if err != nil {
		return "", err //nolint:wrapcheck // the object store names the key
	}
	if !live {
		return "", fmt.Errorf("%w: %s", objectstore.ErrNotFound, key)
	}
	token, err := filetoken.SealFile(h.d.Keys, objectstore.Modules, key, time.Now().Add(ttl))
	if err != nil {
		return "", err //nolint:wrapcheck // the token names its sealing
	}
	return strings.TrimSuffix(h.d.PublicURL, "/") + "/registry/files/" + token + "/" + path.Base(key), nil
}

// file streams the object a file URL's token names, when the name after
// the token is the last segment of the object's key. The route is mounted
// in every mode so that the route table and the document do not depend on
// configuration, and answers not found to every request outside Proxy
// mode, before it reads the token. A token that does not open, whatever
// the reason, and a name that is not the object's are refused alike with
// an empty body, so a caller learns nothing of which check failed.
//
// ref: decision 0014 § "Signed file URLs"
func (h *Handler) file(w http.ResponseWriter, r *http.Request) {
	if h.d.Mode != Proxy || h.d.Keys == nil || h.d.Files == nil {
		notFound(w)
		return
	}
	f, err := filetoken.OpenFile(h.d.Keys, time.Now(), chi.URLParam(r, "token"))
	if err != nil || chi.URLParam(r, "name") != path.Base(f.Key) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		return
	}
	body, err := h.d.Files.Open(r.Context(), f.Store, f.Key)
	if errors.Is(err, objectstore.ErrNotFound) {
		notFound(w)
		return
	}
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	defer body.Close()
	// A module's archive is the one file whose key has an extension; a
	// provider's files are named by the package that lists them.
	w.Header().Set("Content-Type", "application/octet-stream")
	if strings.HasSuffix(f.Key, ".tar.gz") {
		w.Header().Set("Content-Type", "application/gzip")
	}
	_, _ = io.Copy(w, body)
}

// notFound answers as Go's router does an unserved path, which is what
// Spacelift answers a download it does not serve.
func notFound(w http.ResponseWriter) {
	http.Error(w, "404 page not found", http.StatusNotFound)
}

// The capabilities the module and provider protocols serve.
const (
	Feature          = "modules"
	ProvidersFeature = "terraform-providers"
)

// allowed asks whether the authenticated caller's organization has
// feature, and otherwise answers the refusal as plain text, since
// Terraform's clients read no problem document: feature disabled when
// the installation switches it off, feature not in tier when the
// organization's tier excludes it. An anonymous caller is answered by
// what it may see alone.
//
// ref: decision 0014 § "Features"; Spacelift as observed, 2026-12-19
func (h *Handler) allowed(w http.ResponseWriter, r *http.Request, feature string) bool {
	p, ok := kernel.PrincipalFrom(r.Context())
	if !ok || p.AccountID.IsZero() || h.d.Features == nil {
		return true
	}
	err := h.d.Features.AllowAccount(r.Context(), p.OrganizationID, p.AccountID, feature)
	var refused *featuresapi.Refusal
	switch {
	case err == nil:
		return true
	case errors.As(err, &refused) && refused.Disabled:
		http.Error(w, "feature disabled", http.StatusForbidden)
	case errors.As(err, &refused):
		http.Error(w, "feature not in tier", http.StatusForbidden)
	default:
		unavailable(w)
	}
	return false
}

// unknown answers a path under Base or ProvidersBase that names no
// operation of its protocol, to every caller: the JSON of Terraform's
// registry protocol, labelled as plain text as Spacelift labels it.
//
// ref: decision 0014 § "Routes and packages"; C386
func unknown(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, `{"errors":[{"message":"not found"}]}`, http.StatusNotFound)
}

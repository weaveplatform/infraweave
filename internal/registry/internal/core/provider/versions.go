package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/gpg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// Objects is the object store a provider version's files are uploaded
// to; blobs.Objects is one. Each upload is declared with its size and
// SHA-256 before its URL is signed, kept by the transaction that
// records its owner and deleted with it.
type Objects interface {
	Begin(ctx context.Context, store objectstore.Name, key string, size int64, sum []byte) error
	SignPut(ctx context.Context, store objectstore.Name, key string, size int64, sum []byte) (objectstore.Signed, error)
	Delete(ctx context.Context, store objectstore.Name, key string) error
	Keep(ctx context.Context, store objectstore.Name, key string) error
}

// Keys resolves the GPG key a provider version names; gpg.Service is
// one.
type Keys interface {
	Resolve(ctx context.Context, acct kernel.AccountID, id string) (port.GPGKey, error)
}

// VersionDeps are what the version service is constructed over: the
// version and provider stores, the database a write's transaction begins
// on, the account's GPG keys, the access domain's authorizer, the object
// store the files go to, nil refusing every upload as unavailable, and
// the clock, time.Now when nil.
type VersionDeps struct {
	Store     port.ProviderVersions
	Providers port.Providers
	DB        tx.Beginner
	Keys      Keys
	Authz     accessapi.Authorizer
	Objects   Objects
	// MaxSums bounds the SHA256SUMS file a version declares, in bytes.
	MaxSums int64
	// MaxArchive bounds the archive a platform declares, in bytes.
	MaxArchive int64
	Now        func() time.Time
}

// Versions is the registry's Terraform provider version logic.
type Versions struct {
	store      port.ProviderVersions
	providers  port.Providers
	db         tx.Beginner
	keys       Keys
	authz      accessapi.Authorizer
	objects    Objects
	maxSums    int64
	maxArchive int64
	now        func() time.Time
}

// NewVersions returns the version service over d.
func NewVersions(d VersionDeps) *Versions {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Versions{
		store: d.Store, providers: d.Providers, db: d.DB, keys: d.Keys, authz: d.Authz,
		objects: d.Objects, maxSums: d.MaxSums, maxArchive: d.MaxArchive, now: now,
	}
}

// VersionInput is a new version's input: its number, the plugin protocol
// versions it supports, stored as sent, the ID of the key that signs it,
// and the SHA-256, as hex, and size of its SHA256SUMS file and of that
// file's detached signature.
type VersionInput struct {
	Number           string
	ProtocolVersions []string
	SigningKeyID     string
	SumsSHA256       string
	SumsSize         int64
	SignatureSHA256  string
	SignatureSize    int64
}

// Created is a new version and the signed URLs its SHA256SUMS file and
// signature are uploaded at.
type Created struct {
	Version   port.ProviderVersion
	Sums      objectstore.Signed
	Signature objectstore.Signed
}

// Create creates a draft version of p's account's provider typ from in.
// Each file's upload is declared with its size and SHA-256 before its URL
// is signed, so the URL takes those bytes alone as far as the driver binds
// them.
func (s *Versions) Create(ctx context.Context, p kernel.Principal, typ string, in VersionInput) (Created, error) {
	if s.objects == nil {
		return Created{}, fmt.Errorf("%w: no object store takes provider version files", kernel.ErrUnavailable)
	}
	prov, err := s.providers.Provider(ctx, p.AccountID, typ, port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return Created{}, &Missing{Kind: "provider", ID: typ}
	} else if err != nil {
		return Created{}, err //nolint:wrapcheck // the store names the read
	}
	if err := s.mayCreate(ctx, p, prov); err != nil {
		return Created{}, err
	}
	if err := s.checkInput(in); err != nil {
		return Created{}, err
	}
	key, err := s.signingKey(ctx, p.AccountID, in.SigningKeyID)
	if err != nil {
		return Created{}, err
	}
	now := s.now()
	v := port.ProviderVersion{
		Account: p.AccountID, ID: kernel.NewULID(), Provider: prov.Type, Space: prov.Space,
		Number: in.Number, Status: string(Draft), ProtocolVersions: in.ProtocolVersions,
		Key: key.ID, KeyID: key.KeyID, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	v.Sums = s.upload(v, in.SumsSHA256, in.SumsSize)
	v.Signature = s.upload(v, in.SignatureSHA256, in.SignatureSize)
	var out Created
	if out.Sums, err = s.declare(ctx, v.Sums); err != nil {
		return Created{}, err
	}
	if out.Signature, err = s.declare(ctx, v.Signature); err != nil {
		return Created{}, err
	}
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if _, err := s.providers.Provider(ctx, p.AccountID, typ, port.Update); errors.Is(err, port.ErrNotFound) {
			return &Missing{Kind: "provider", ID: typ}
		} else if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if err := s.store.CreateProviderVersion(ctx, v); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.keep(ctx, v.Sums.Key, v.Signature.Key)
	})
	if err != nil {
		return Created{}, err //nolint:wrapcheck // each step in the transaction names itself
	}
	out.Version = v
	return out, nil
}

// upload is a file of version v declared with the SHA-256 sum, hex in
// either case, and size, under a key of its own beneath the version's.
//
// ref: decision 0014 § "Provider versions"
func (*Versions) upload(v port.ProviderVersion, sum string, size int64) port.Upload {
	return port.Upload{
		Key:    v.Account.String() + "/" + v.ID.String() + "/" + kernel.NewULID().String(),
		SHA256: strings.ToLower(sum), Size: size,
	}
}

// declare records u's upload as pending in the modules store and signs
// its PUT URL.
func (s *Versions) declare(ctx context.Context, u port.Upload) (objectstore.Signed, error) {
	sum, _ := hex.DecodeString(u.SHA256)
	if err := s.objects.Begin(ctx, objectstore.Modules, u.Key, u.Size, sum); err != nil {
		return objectstore.Signed{}, err //nolint:wrapcheck // the object store names the key
	}
	return s.objects.SignPut(ctx, objectstore.Modules, u.Key, u.Size, sum) //nolint:wrapcheck // as above
}

// ByNumber reads the version number of acct's provider typ.
func (s *Versions) ByNumber(ctx context.Context, acct kernel.AccountID, typ, number string) (port.ProviderVersion, error) {
	v, err := s.store.ProviderVersionByNumber(ctx, acct, typ, number)
	if errors.Is(err, port.ErrNotFound) {
		return port.ProviderVersion{}, &Missing{Kind: "version", ID: number}
	}
	return v, err //nolint:wrapcheck // the store names the read
}

// Of lists the versions of acct's provider typ, oldest first.
func (s *Versions) Of(ctx context.Context, acct kernel.AccountID, typ string) ([]port.ProviderVersion, error) {
	return s.store.ProviderVersionsOf(ctx, acct, typ) //nolint:wrapcheck // the store names the read
}

// Platforms lists the platforms of acct's version id, by OS and
// architecture.
func (s *Versions) Platforms(ctx context.Context, acct kernel.AccountID, id kernel.ULID) ([]port.ProviderPlatform, error) {
	return s.store.Platforms(ctx, acct, id) //nolint:wrapcheck // the store names the read
}

// The refusals of a version's input, in infraweave's words until the
// captures record Spacelift's.
//
// ref: C358; C359
const (
	numberRule   = "The number is not a semantic version."
	checksumRule = "The checksum is not 64 hexadecimal characters."
	keyMissing   = "No GPG key of this account has this ID."
	keyRevoked   = "The GPG key is revoked."
)

// checkInput refuses a number that is not a semantic version, a
// checksum that is not a hex-encoded SHA-256 and a file over its limit,
// each at its member.
//
// ref: Spacelift's schema, "Semantically versioned number", "Hex-encoded SHA 256 checksum"
func (s *Versions) checkInput(in VersionInput) error {
	var errs []kernel.FieldError
	if in.SumsSize > s.maxSums {
		errs = append(errs, kernel.FieldError{
			Pointer: "/input/shaSumsFileSize", Reason: kernel.ReasonMaximum,
			Message: fmt.Sprintf("The checksums file is over %d bytes.", s.maxSums),
		})
	}
	if in.SignatureSize > MaxSignatureSize {
		errs = append(errs, kernel.FieldError{
			Pointer: "/input/signatureFileSize", Reason: kernel.ReasonMaximum,
			Message: fmt.Sprintf("The signature file is over %d bytes.", MaxSignatureSize),
		})
	}
	if !ValidNumber(in.Number) {
		errs = append(errs, kernel.FieldError{Pointer: "/input/number", Reason: kernel.ReasonRule, Message: numberRule})
	}
	for pointer, sum := range map[string]string{
		"/input/shaSumsFileSHA": in.SumsSHA256, "/input/signatureFileSHA": in.SignatureSHA256,
	} {
		if !ValidChecksum(sum) {
			errs = append(errs, kernel.FieldError{Pointer: pointer, Reason: kernel.ReasonRule, Message: checksumRule})
		}
	}
	if len(errs) == 0 {
		return nil
	}
	slices.SortFunc(errs, func(a, b kernel.FieldError) int { return strings.Compare(a.Pointer, b.Pointer) })
	return &kernel.Invalid{Detail: "The provider version's input is not valid.", Errors: errs}
}

// ValidChecksum reports whether sum is a SHA-256 as hex, in either case.
func ValidChecksum(sum string) bool {
	b, err := hex.DecodeString(sum)
	return err == nil && len(b) == sha256.Size
}

// signingKey is acct's registered, unrevoked key that signs as id.
//
// ref: Spacelift's schema, "This key must be registered with the Spacelift account, and may not be revoked."
func (s *Versions) signingKey(ctx context.Context, acct kernel.AccountID, id string) (port.GPGKey, error) {
	k, err := s.keys.Resolve(ctx, acct, id)
	message := ""
	switch {
	case errors.As(err, new(*gpg.Missing)):
		message = keyMissing
	case err != nil:
		return port.GPGKey{}, err //nolint:wrapcheck // the key service names the read
	case k.RevokedAt != nil:
		message = keyRevoked
	default:
		return k, nil
	}
	return port.GPGKey{}, &kernel.Invalid{Detail: message, Errors: []kernel.FieldError{{
		Pointer: "/input/signingKeyId", Reason: kernel.ReasonRule, Message: message,
	}}}
}

// MaxSignatureSize bounds the signature of a version's SHA256SUMS file,
// in bytes.
//
// ref: decision 0014 § "Settings"
const MaxSignatureSize = 64 << 10

// mayCreate decides whether p creates a version of prov. The route has
// found TERRAFORM_PROVIDER_VERSION_CREATE among p's actions somewhere,
// after the tier check it must follow; here a provider in a space p
// cannot read answers as one that does not exist, and p needs the action
// in the provider's space.
//
// ref: decision 0007 § "Enforcement point"; decision 0014 § "Features"
func (s *Versions) mayCreate(ctx context.Context, p kernel.Principal, prov port.Provider) error {
	read, err := s.authz.Authorize(ctx, p, accessapi.ActionSpaceRead, prov.Space)
	if err != nil {
		return err //nolint:wrapcheck // the snapshot's read names itself
	}
	if !read {
		return &Missing{Kind: "provider", ID: prov.Type}
	}
	ok, err := s.authz.Authorize(ctx, p, accessapi.ActionTerraformProviderVersionCreate, prov.Space)
	switch {
	case err != nil:
		return err //nolint:wrapcheck // as above
	case !ok:
		return &Denied{Action: accessapi.ActionTerraformProviderVersionCreate}
	}
	return nil
}

// SpaceOf is the space of acct's version id's provider, for the access
// domain's subject resolution; accessapi.ErrNoSubject when the account
// lacks it.
func (s *Versions) SpaceOf(ctx context.Context, acct kernel.AccountID, id string) (kernel.ULID, error) {
	vid, err := kernel.ParseULID(id)
	if err != nil {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	v, err := s.store.ProviderVersion(ctx, acct, vid, port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	return v.Space, err //nolint:wrapcheck // the store names the read
}

// PlatformInput is a platform a version is built for: its OS and
// architecture, neither validated, and its zip archive's SHA-256, as hex,
// and size, with the SHA-256 of the binary the archive holds.
type PlatformInput struct {
	OS, Arch      string
	ArchiveSHA256 string
	ArchiveSize   int64
	BinarySHA256  string
}

// RegisterPlatform registers in's OS and architecture on acct's version
// id and answers the signed URL its archive is uploaded at. Registering
// it again as it was declared answers a URL for the same upload; a new
// declaration replaces the old one, whose upload is deleted. The route
// has decided TERRAFORM_PROVIDER_VERSION_REGISTER_PLATFORM on the
// version's provider's space.
//
// ref: Spacelift's request docs, "This call is idempotent so registering the same platform
// multiple times will not create multiple copies"; C361
func (s *Versions) RegisterPlatform(ctx context.Context, acct kernel.AccountID, id kernel.ULID, in PlatformInput) (objectstore.Signed, error) {
	if s.objects == nil {
		return objectstore.Signed{}, fmt.Errorf("%w: no object store takes provider version files", kernel.ErrUnavailable)
	}
	if err := s.checkPlatform(in); err != nil {
		return objectstore.Signed{}, err
	}
	v, err := s.version(ctx, acct, id, port.NoLock)
	if err != nil {
		return objectstore.Signed{}, err
	}
	prior, err := s.platform(ctx, acct, id, in.OS, in.Arch)
	if err != nil {
		return objectstore.Signed{}, err
	}
	pl := port.ProviderPlatform{
		Account: acct, Version: id, OS: in.OS, Arch: in.Arch,
		Archive: s.upload(v, in.ArchiveSHA256, in.ArchiveSize), BinarySHA256: strings.ToLower(in.BinarySHA256),
		CreatedAt: s.now(),
	}
	if prior != nil && prior.Archive.SHA256 == pl.Archive.SHA256 && prior.Archive.Size == pl.Archive.Size {
		pl.Archive.Key, pl.CreatedAt = prior.Archive.Key, prior.CreatedAt
	}
	signed, err := s.declare(ctx, pl.Archive)
	if err != nil {
		return objectstore.Signed{}, err
	}
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if _, err := s.version(ctx, acct, id, port.Update); err != nil {
			return err
		}
		prior, err := s.platform(ctx, acct, id, in.OS, in.Arch)
		if err != nil {
			return err
		}
		if err := s.store.PutPlatform(ctx, pl); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.keep(ctx, pl.Archive.Key); err != nil {
			return err
		}
		if prior != nil && prior.Archive.Key != pl.Archive.Key {
			return s.objects.Delete(ctx, objectstore.Modules, prior.Archive.Key) //nolint:wrapcheck // names the key
		}
		return nil
	})
	if err != nil {
		return objectstore.Signed{}, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return signed, nil
}

// version reads acct's version id, locked as lock says; a *Missing when
// acct lacks it.
func (s *Versions) version(ctx context.Context, acct kernel.AccountID, id kernel.ULID, lock port.Lock) (port.ProviderVersion, error) {
	v, err := s.store.ProviderVersion(ctx, acct, id, lock)
	if errors.Is(err, port.ErrNotFound) {
		return port.ProviderVersion{}, &Missing{Kind: "version", ID: id.String()}
	}
	return v, err //nolint:wrapcheck // the store names the read
}

// platform is the platform os/arch of acct's version id, nil when it has
// none.
func (s *Versions) platform(ctx context.Context, acct kernel.AccountID, id kernel.ULID, os, arch string) (*port.ProviderPlatform, error) {
	platforms, err := s.store.Platforms(ctx, acct, id)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	for _, p := range platforms {
		if p.OS == os && p.Arch == arch {
			return &p, nil
		}
	}
	return nil, nil //nolint:nilnil // no platform is no error
}

// checkPlatform refuses an archive checksum that is not a hex-encoded
// SHA-256 and an archive over the limit, each at its member.
//
// ref: Spacelift's schema, "Hex-encoded SHA 256 checksum of the zip archive."; decision 0014 § "Settings"
func (s *Versions) checkPlatform(in PlatformInput) error {
	var errs []kernel.FieldError
	if !ValidChecksum(in.ArchiveSHA256) {
		errs = append(errs, kernel.FieldError{Pointer: "/archiveChecksum", Reason: kernel.ReasonRule, Message: checksumRule})
	}
	if in.ArchiveSize > s.maxArchive {
		errs = append(errs, kernel.FieldError{
			Pointer: "/archiveSize", Reason: kernel.ReasonMaximum,
			Message: fmt.Sprintf("The archive is over %d bytes.", s.maxArchive),
		})
	}
	if len(errs) == 0 {
		return nil
	}
	return &kernel.Invalid{Detail: "The platform's input is not valid.", Errors: errs}
}

// Get reads acct's version id.
func (s *Versions) Get(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (port.ProviderVersion, error) {
	return s.version(ctx, acct, id, port.NoLock)
}

// Describe sets the description of acct's version id, nil clearing it,
// when expect accepts its version. The route has decided
// TERRAFORM_PROVIDER_VERSION_UPDATE on the version's provider's space.
//
// The tier gates creating a version alone, so a draft stays describable
// and deletable on any plan.
//
// ref: Spacelift's request docs, "Update an existing Terraform provider version."; decision 0014 § "Features"; C364
func (s *Versions) Describe(ctx context.Context, acct kernel.AccountID, id kernel.ULID, expect kernel.Expect, description *string) (port.ProviderVersion, error) {
	var out port.ProviderVersion
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		v, err := s.version(ctx, acct, id, port.Update)
		if err != nil {
			return err
		}
		if err := expect.Check(v.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		prior := v.Version
		v.Description, v.Version, v.UpdatedAt = description, v.Version+1, s.now()
		out = v
		return s.store.WriteProviderVersion(ctx, v, prior) //nolint:wrapcheck // the store names the write
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// Delete deletes acct's version id with its platforms, when expect
// accepts its version and its status lets it be deleted, and marks its
// files for deletion in the same transaction. It answers the version and
// platforms as they were. The route has decided
// TERRAFORM_PROVIDER_VERSION_DELETE on the version's provider's space.
//
// ref: decision 0014 § "Provider versions", § "Storage"
func (s *Versions) Delete(ctx context.Context, acct kernel.AccountID, id kernel.ULID, expect kernel.Expect) (port.ProviderVersion, []port.ProviderPlatform, error) {
	var (
		v         port.ProviderVersion
		platforms []port.ProviderPlatform
	)
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		var err error
		if v, err = s.version(ctx, acct, id, port.Update); err != nil {
			return err
		}
		if err := expect.Check(v.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		if _, _, err := Transition(Status(v.Status), Delete); err != nil {
			return err
		}
		if platforms, err = s.store.Platforms(ctx, acct, id); err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if err := s.store.DeleteProviderVersion(ctx, acct, id, v.Version); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.forget(ctx, filesOf(v, platforms))
	})
	if err != nil {
		return port.ProviderVersion{}, nil, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return v, platforms, nil
}

// Purge deletes the deleted account acct's versions with their platforms,
// batch at a time, and marks their files for deletion.
func (s *Versions) Purge(ctx context.Context, acct kernel.AccountID, batch int) error {
	for {
		var done bool
		err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
			keys, d, err := s.store.PurgeProviderVersions(ctx, acct, batch)
			if err != nil {
				return err //nolint:wrapcheck // the store names the purge
			}
			done = d
			return s.forget(ctx, keys)
		})
		if err != nil || done {
			return err //nolint:wrapcheck // each step in the transaction names itself
		}
	}
}

// filesOf are the keys of v's checksum files and its platforms' archives.
func filesOf(v port.ProviderVersion, platforms []port.ProviderPlatform) []string {
	keys := make([]string, 0, 2+len(platforms))
	keys = append(keys, v.Sums.Key, v.Signature.Key)
	for _, p := range platforms {
		keys = append(keys, p.Archive.Key)
	}
	return keys
}

// forget marks each of keys for deletion, in the caller's transaction.
// With no object store there is nothing to delete.
func (s *Versions) forget(ctx context.Context, keys []string) error {
	if s.objects == nil {
		return nil
	}
	for _, k := range keys {
		if err := s.objects.Delete(ctx, objectstore.Modules, k); err != nil {
			return err //nolint:wrapcheck // the objects name the key
		}
	}
	return nil
}

// keep exempts each of keys from blob.expire in the caller's transaction,
// which records the version or platform that owns it, so a draft's
// uploads stay until it is published or deleted.
//
// ref: decision 0005 § "Object storage"
func (s *Versions) keep(ctx context.Context, keys ...string) error {
	for _, k := range keys {
		if err := s.objects.Keep(ctx, objectstore.Modules, k); err != nil {
			return err //nolint:wrapcheck // the objects name the key
		}
	}
	return nil
}

// deleteOf deletes every version of acct's provider typ, whatever its
// status, with its platforms, and marks their files for deletion, in the
// caller's transaction, which holds the provider's row. Spacelift's answer
// for a provider with versions was not observed; this is C363's fallback.
//
// ref: C363
func (s *Versions) deleteOf(ctx context.Context, acct kernel.AccountID, typ string) error {
	versions, err := s.store.ProviderVersionsOf(ctx, acct, typ)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	for _, v := range versions {
		platforms, err := s.store.Platforms(ctx, acct, v.ID)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		if err := s.store.DeleteProviderVersion(ctx, acct, v.ID, v.Version); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.forget(ctx, filesOf(v, platforms)); err != nil {
			return err
		}
	}
	return nil
}

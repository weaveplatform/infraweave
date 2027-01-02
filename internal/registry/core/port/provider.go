package port

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ErrExists reports a provider type the account already has.
var ErrExists = errors.New("registry: the provider type is taken")

// Provider is a Terraform provider as the store keeps it. Type is its
// ID, unique in its account; Labels are de-duplicated and sorted.
type Provider struct {
	Account     kernel.AccountID
	Type        string
	Space       kernel.ULID
	Description *string
	Labels      []string
	Public      bool
	Version     int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Providers is what the provider service needs of the registry's
// storage. Every method joins the transaction its context carries.
type Providers interface {
	// CreateProvider writes a new provider; ErrExists when its account
	// has the type.
	CreateProvider(ctx context.Context, p Provider) error
	// PurgeProviders deletes up to batch of acct's providers and reports
	// whether none was left to delete.
	PurgeProviders(ctx context.Context, acct kernel.AccountID, batch int) (bool, error)
	// Provider reads acct's provider typ, locked for the transaction on
	// ctx when lock is Update; ErrNotFound when the account lacks it.
	Provider(ctx context.Context, acct kernel.AccountID, typ string, lock Lock) (Provider, error)
	// WriteProvider writes p over the row whose version is prior;
	// kernel.ErrStale when the row has another version.
	WriteProvider(ctx context.Context, p Provider, prior int64) error
	// DeleteProvider deletes acct's provider typ whose version is prior;
	// kernel.ErrStale when the row has another version.
	DeleteProvider(ctx context.Context, acct kernel.AccountID, typ string, prior int64) error
	// ListProviders lists acct's providers by type.
	ListProviders(ctx context.Context, acct kernel.AccountID) ([]Provider, error)
}

// Upload is a file a provider version declares, kept in the modules
// object store under Key: its SHA-256 as lower-case hex and its size in
// bytes, as the publisher declared them.
type Upload struct {
	Key    string
	SHA256 string
	Size   int64
}

// ProviderVersion is a version of a Terraform provider as the store keeps
// it. Provider is its provider's type and Space that provider's space,
// read with the row. Key is the registered GPG key it names, and KeyID
// that key's long key ID. Status is the API's name of its place in its
// lifecycle.
type ProviderVersion struct {
	Account             kernel.AccountID
	ID                  kernel.ULID
	Provider            string
	Space               kernel.ULID
	Number              string
	Status              string
	ProtocolVersions    []string
	Key                 kernel.ULID
	KeyID               string
	Description         *string
	Sums                Upload
	Signature           Upload
	VerifiedAt          *time.Time
	VerificationFailure *string
	PublishedAt         *time.Time
	Version             int64
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// ProviderPlatform is an OS and architecture a provider version is built
// for, with the archive it declared and its binary's SHA-256 as hex.
type ProviderPlatform struct {
	Account      kernel.AccountID
	Version      kernel.ULID
	OS           string
	Arch         string
	Archive      Upload
	BinarySHA256 string
	CreatedAt    time.Time
}

// ProviderDoc is a documentation file of a provider version: its path in
// the archive it came in, which is its key, its last path element, the
// API's name of its type, and the key and size of its object in the modules
// store.
type ProviderDoc struct {
	Key      string
	Filename string
	Type     string
	Object   string
	Size     int64
}

// ProviderVersions is what the provider version service needs of the
// registry's storage. Every method joins the transaction its context
// carries.
type ProviderVersions interface {
	// CreateProviderVersion writes a new version; ErrExists when its
	// provider has its number.
	CreateProviderVersion(ctx context.Context, v ProviderVersion) error
	// ProviderVersion reads acct's version id, locked for the transaction
	// on ctx when lock is Update; ErrNotFound when acct lacks it.
	ProviderVersion(ctx context.Context, acct kernel.AccountID, id kernel.ULID, lock Lock) (ProviderVersion, error)
	// ProviderVersionByNumber reads the version number of acct's provider
	// typ; ErrNotFound when it has none.
	ProviderVersionByNumber(ctx context.Context, acct kernel.AccountID, typ, number string) (ProviderVersion, error)
	// ProviderVersionsOf lists the versions of acct's provider typ, oldest
	// first.
	ProviderVersionsOf(ctx context.Context, acct kernel.AccountID, typ string) ([]ProviderVersion, error)
	// WriteProviderVersion writes v's mutable columns over the row whose
	// version is prior; kernel.ErrStale when the row has another version.
	WriteProviderVersion(ctx context.Context, v ProviderVersion, prior int64) error
	// DeleteProviderVersion deletes acct's version id whose version is
	// prior, with its platforms; kernel.ErrStale when the row has another
	// version. Its documentation is replaced by none first, since its rows
	// name the version and hold their objects' keys.
	DeleteProviderVersion(ctx context.Context, acct kernel.AccountID, id kernel.ULID, prior int64) error
	// Platforms lists the platforms of acct's version, by OS and
	// architecture.
	Platforms(ctx context.Context, acct kernel.AccountID, version kernel.ULID) ([]ProviderPlatform, error)
	// PlatformsOf lists the platforms of each version of acct's provider
	// typ, by OS and architecture, under the version's ID.
	PlatformsOf(ctx context.Context, acct kernel.AccountID, typ string) (map[kernel.ULID][]ProviderPlatform, error)
	// PutPlatform writes p, or its declaration over the one its version
	// has for its OS and architecture.
	PutPlatform(ctx context.Context, p ProviderPlatform) error
	// ReplaceDocs writes docs as the whole documentation of acct's version
	// and answers the object keys of the files it replaces. The caller holds
	// the version's row.
	ReplaceDocs(ctx context.Context, acct kernel.AccountID, version kernel.ULID, docs []ProviderDoc) (replaced []string, err error)
	// Docs lists the documentation files of acct's version by key, in byte
	// order.
	Docs(ctx context.Context, acct kernel.AccountID, version kernel.ULID) ([]ProviderDoc, error)
	// Doc reads the documentation file key of acct's version; ErrNotFound
	// when it has none.
	Doc(ctx context.Context, acct kernel.AccountID, version kernel.ULID, key string) (ProviderDoc, error)
	// PurgeProviderVersions deletes up to batch of the deleted account
	// acct's versions with their platforms and documentation and answers the
	// keys of their files; done when none was left.
	PurgeProviderVersions(ctx context.Context, acct kernel.AccountID, batch int) (keys []string, done bool, err error)
}

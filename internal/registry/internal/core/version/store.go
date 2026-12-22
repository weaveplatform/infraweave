package version

import (
	"context"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
)

// ErrNotFound reports a version the module lacks.
var ErrNotFound = errors.New("registry: no such version")

// Version is a module version as the store keeps it: its number and
// state, the commit it was released from and who released it, and its
// archive's key, SHA-256 and size once the archive is built.
type Version struct {
	Account       kernel.AccountID
	Module        kernel.ULID
	ID            kernel.ULID
	Number        Number
	State         State
	Commit        registryapi.Commit
	TriggeredBy   string
	ArchiveKey    string
	ArchiveSHA256 string
	ArchiveSize   int64
	CreatedAt     time.Time
}

// Held is v as the number rule reads it.
func (v Version) Held() Held {
	return Held{ID: v.ID, Number: v.Number, State: v.State, Commit: v.Commit.Hash}
}

// Page is a read of a module's versions: FAILED ones too when
// IncludeFailed, those listed after the version After when it is set, at
// most Limit of them.
type Page struct {
	IncludeFailed bool
	After         *kernel.ULID
	Limit         int
}

// Store keeps a module's versions. Every method joins the transaction
// its context carries.
type Store interface {
	// CreateVersion writes v; an *InUseError naming the holder when a
	// PENDING or ACTIVE version of v's module carries its number.
	CreateVersion(ctx context.Context, v Version) error
	// Version reads acct's module's version id; ErrNotFound when the
	// module lacks it.
	Version(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (Version, error)
	// Versions reads a page of acct's module's versions by number,
	// highest first, and among those of one number the newest first.
	Versions(ctx context.Context, acct kernel.AccountID, module kernel.ULID, p Page) ([]Version, error)
	// HeldVersions reads the PENDING and ACTIVE versions of acct's module.
	HeldVersions(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]Held, error)
	// SetVersionState sets the state of acct's module's version id.
	SetVersionState(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, s State) error
	// SetArchive records the key, SHA-256 and size of acct's module's
	// version id's archive.
	SetArchive(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, key, sha string, size int64) error
}

// Order is n's bytes in semantic version precedence: two numbers' Order
// compare as their Compare does, so a list ordered by them is ordered by
// precedence. The release fields are big-endian; a release sorts above
// each of its pre-releases, whose identifiers sort numeric below
// alphanumeric and fewer below more.
func (n Number) Order() []byte {
	out := make([]byte, 0, 32)
	out = binary.BigEndian.AppendUint64(out, n.Major)
	out = binary.BigEndian.AppendUint64(out, n.Minor)
	out = binary.BigEndian.AppendUint64(out, n.Patch)
	if n.Pre == "" {
		return append(out, 2)
	}
	out = append(out, 1)
	for id := range strings.SplitSeq(n.Pre, ".") {
		if v, err := strconv.ParseUint(id, 10, 64); err == nil {
			out = binary.BigEndian.AppendUint64(append(out, 1), v)
			continue
		}
		out = append(append(append(out, 2), id...), 0)
	}
	return append(out, 0)
}

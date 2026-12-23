package version

import (
	"context"
	"encoding/binary"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
)

// ErrNotFound reports a version the module lacks; it is the port's
// ErrNoVersion, so other domains read it as it is.
var ErrNotFound = registryapi.ErrNoVersion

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
	// Metadata is what the archive job read from the version's source,
	// or what its PARSE run recorded; nil until either has.
	Metadata *modulemetadata.Metadata
	// ParseRun is the PARSE run that parses the version's metadata on a
	// worker, nil for a module that names no runner image, whose version
	// the archive job describes.
	ParseRun *kernel.ULID
	// ParseFailed is whether the version is FAILED because its PARSE run
	// did not finish.
	ParseFailed bool
	// Notes are a writer's notes on the version; nil when none.
	Notes *string
	// YankedAt is when the version was last marked as bad, nil while it
	// never was, YankedBy who marked it and YankNote their note, nil when
	// they gave none.
	YankedAt  *time.Time
	YankedBy  string
	YankNote  *string
	CreatedAt time.Time
	// Tests are the test cases a release writes; a read leaves them out,
	// which TestCases opens. TestCount is their number, which VersionCount
	// repeats as the version view answers it.
	Tests        []testcase.Case
	TestCount    int
	VersionCount int
	// LastPulledAt is when the registry protocol last answered a download
	// of the version, nil while it never has.
	LastPulledAt *time.Time
}

// TestRun is a version's test run, a proposed local workspace's or a
// proposed change's, whichever of Version, Workspace and Change is set: the
// run the runs domain created for
// the case at Index of the version's test cases, the case's ID, name and
// whether it is negative, and whether it passed, nil until its run ends.
type TestRun struct {
	Account   kernel.AccountID
	Module    kernel.ULID
	Version   kernel.ULID
	Workspace kernel.ULID
	Change    kernel.ULID
	Run       kernel.ULID
	Index     int
	ID        string
	Name      string
	Negative  bool
	Passed    *bool
	CreatedAt time.Time
}

// Held is v as the number rule reads it.
func (v Version) Held() Held {
	return Held{ID: v.ID, Number: v.Number, State: v.State, Commit: v.Commit.Hash, ParseFailed: v.ParseFailed}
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
	Searcher
	// CreateVersion writes v; an *InUseError naming the holder when a
	// PENDING or ACTIVE version of v's module carries its number.
	CreateVersion(ctx context.Context, v Version) error
	// Version reads acct's module's version id; ErrNotFound when the
	// module lacks it.
	Version(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (Version, error)
	// FindVersion reads acct's module's version id, when id is set, or
	// the one that holds number exactly, else the first created of
	// those that carry it; ErrNotFound when none matches.
	FindVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID, id *kernel.ULID, number string) (Version, error)
	// CountVersions counts acct's module's versions in state s.
	CountVersions(ctx context.Context, acct kernel.AccountID, module kernel.ULID, s State) (int, error)
	// Versions reads a page of acct's module's versions by number,
	// highest first, and among those of one number the newest first.
	Versions(ctx context.Context, acct kernel.AccountID, module kernel.ULID, p Page) ([]Version, error)
	// HeldVersions reads the PENDING and ACTIVE versions of acct's module.
	HeldVersions(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]Held, error)
	// SetVersionState moves acct's module's version id from PENDING to s,
	// and reports whether it was PENDING.
	SetVersionState(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, s State) (moved bool, err error)
	// SetArchive records the key, SHA-256 and size of acct's module's
	// PENDING version id's archive, holding its row until the transaction
	// ends; ErrNotFound when no such version is left.
	SetArchive(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, key, sha string, size int64) error
	// AnnotateVersion sets the notes of acct's module's version id, nil
	// to clear them, and answers the version; ErrNotFound when the module
	// lacks it.
	AnnotateVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, notes *string) (Version, error)
	// YankVersion marks acct's module's version id as bad at at, by by,
	// with note, and answers the version; ErrNotFound when the module
	// lacks it.
	YankVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, at time.Time, by string, note *string) (Version, error)
	// DeleteVersion deletes acct's module's version id and answers it as
	// it was; ErrNotFound when the module lacks it.
	DeleteVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (Version, error)
	// NewestVersion reads acct's module's most recently created version,
	// of any state; ErrNotFound when it has none.
	NewestVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID) (Version, error)
	// HighestActiveVersion reads acct's module's ACTIVE version of the
	// highest number; ErrNotFound when it has none.
	HighestActiveVersion(ctx context.Context, acct kernel.AccountID, module kernel.ULID) (Version, error)
	// ArchiveKeys lists the archive keys of acct's module's versions.
	ArchiveKeys(ctx context.Context, acct kernel.AccountID, module kernel.ULID) ([]string, error)
	// SetMetadata records what was read from acct's module's version
	// id's source.
	SetMetadata(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID, md modulemetadata.Metadata) error
	// TestCases opens the test cases acct's module's version id was
	// released with; none when it has none.
	TestCases(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) ([]testcase.Case, error)
	// AddTestRun records r.
	AddTestRun(ctx context.Context, r TestRun) error
	// TestRuns reads acct's module's version id's test runs, oldest first.
	TestRuns(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) ([]TestRun, error)
	// CommitTestRuns reads the test runs of the newest version or proposed
	// change of each of acct's modules whose commit is sha, the newest run of
	// each case, by module and case order.
	CommitTestRuns(ctx context.Context, acct kernel.AccountID, modules []kernel.ULID, sha string) ([]TestRun, error)
	// TestRunOf reads acct's test run of run; ErrNotFound when the
	// registry started no such run.
	TestRunOf(ctx context.Context, acct kernel.AccountID, run kernel.ULID) (TestRun, error)
	// LockVersion reads acct's module's version id, holding its row until
	// the transaction ends; ErrNotFound when the module lacks it.
	LockVersion(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (Version, error)
	// LockParsedVersion reads acct's module's version whose PARSE run is
	// run, holding its row until the transaction ends; ErrNotFound when
	// no version of the module names it.
	LockParsedVersion(ctx context.Context, acct kernel.AccountID, module, run kernel.ULID) (Version, error)
	// SetParseFailed marks acct's module's version id as one whose PARSE run
	// did not finish.
	SetParseFailed(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) error
	// SetTestPassed records whether acct's test run of run passed, and
	// reports whether it was unrecorded until then.
	SetTestPassed(ctx context.Context, acct kernel.AccountID, run kernel.ULID, passed bool) (bool, error)
	// AddWorkspace records w.
	AddWorkspace(ctx context.Context, w Workspace) error
	// Workspace reads acct's module's proposed local workspace id, its
	// test cases opened; ErrNotFound when the module lacks it.
	Workspace(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (Workspace, error)
	// LockWorkspace reads as Workspace does, holding the row until the
	// transaction ends.
	LockWorkspace(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (Workspace, error)
	// WorkspaceTestRuns reads acct's module's workspace id's test runs,
	// oldest first.
	WorkspaceTestRuns(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) ([]TestRun, error)
	// AddChange records c, and reports whether it did: a branch's commit is
	// recorded once.
	AddChange(ctx context.Context, c Change) (bool, error)
	// Change reads acct's module's proposed change id, its test cases opened;
	// ErrNotFound when the module lacks it.
	Change(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (Change, error)
	// LockChange reads as Change does, holding the row until the transaction
	// ends.
	LockChange(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) (Change, error)
	// ChangeTestRuns reads acct's module's proposed change id's test runs,
	// oldest first.
	ChangeTestRuns(ctx context.Context, acct kernel.AccountID, module, id kernel.ULID) ([]TestRun, error)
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

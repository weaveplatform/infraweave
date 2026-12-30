package api

import (
	"context"
	"encoding/json"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// DefaultWorkspace is the name of a stack's default workspace, the one
// Terraform's and OpenTofu's http backend reaches.
const DefaultWorkspace = ""

// BaseURL is the state backend's prefix on the API listener, and
// StackPattern and WorkspacePattern the chi patterns of a stack's default
// workspace and of a named one under it, which internal/app's route table
// names. {stack} is a stack's ULID, or its slug when the segment is no
// canonical ULID; {workspace} is URL-encoded. UploadPattern and
// DownloadPattern are the routes of the signed state URLs, whose {token}
// is their only credential.
//
// ref: decision 0010 § "Endpoints"
const (
	BaseURL          = "/state/v1"
	StackPattern     = BaseURL + "/stacks/{stack}"
	WorkspacePattern = StackPattern + "/workspaces/{workspace}"
	UploadPattern    = BaseURL + "/uploads/{token}"
	DownloadPattern  = BaseURL + "/download/{token}"
)

// MethodLock and MethodUnlock are the methods Terraform's and OpenTofu's
// http backend takes and releases a lock with unless its configuration
// names others.
const (
	MethodLock   = "LOCK"
	MethodUnlock = "UNLOCK"
)

// LockPath and UnlockPath, after a workspace's pattern or address, are
// where a POST does what LOCK and UNLOCK do. Runs use these: a proxy may
// refuse a method it does not know, and Google Cloud's front end answers
// 400 to an UNLOCK over HTTP/1.1, which would fail every plan that locks.
const (
	LockPath   = "/lock"
	UnlockPath = "/unlock"
)

// Version is a managed state version's metadata, without its contents.
// Serial and Lineage are nil when a client-encrypted version lacks those
// fields; the server never parses its encrypted contents. Run is nil for
// a version no run wrote, such as
// an import. ImportedUsername and ImportedAt name who imported an
// imported version and when, nil for any other. A rollback copies the
// version RolledBackFrom names, with its Run and its import's fields,
// and RollbackUsername names who rolled back, nil for any other.
//
// ref: decision 0010 § "Storage"
// ref: decision 0010 § "Rollback, searches and retention"
type Version struct {
	ID               kernel.ULID
	Stack            kernel.ULID
	Workspace        string
	Size             int64
	SHA256           []byte
	Serial           *int64
	Lineage          *string
	ClientEncrypted  bool
	Run              *kernel.ULID
	Imported         bool
	ImportedUsername *string
	ImportedAt       *time.Time
	Rollback         bool
	RollbackUsername *string
	RolledBackFrom   *kernel.ULID
	CreatedAt        time.Time
}

// Output is one of a state's root module outputs: Value is its JSON
// value, and Sensitive whether the configuration marks it so.
type Output struct {
	Name      string
	Value     json.RawMessage
	Sensitive bool
}

// Versions is what other domains read of a stack's managed state.
type Versions interface {
	// Latest reads the metadata of the current version of acct's stack's
	// workspace, false when the workspace has none.
	Latest(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, workspace string) (Version, bool, error)
	// Outputs reads the outputs of the current version of acct's stack's
	// default workspace, by name; none when it has no version or the
	// version is client-encrypted.
	Outputs(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]Output, error)
}

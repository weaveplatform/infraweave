package model

import (
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	stateapi "github.com/weaveplatform/infraweave/internal/state/api"
)

// VersionFields are the fields a version search filters, and the
// orderable one orders: when the version was written, the run it names,
// a rollback's copy of its target's among them, and whether it is a
// rollback or an import.
//
// ref: decision 0010 § "Rollback, searches and retention"
var VersionFields = []search.Field{
	{Name: "createdAt", Type: search.Time, Orderable: true},
	{Name: "run", Type: search.String},
	{Name: "rollback", Type: search.Boolean},
	{Name: "imported", Type: search.Boolean},
}

// VersionScope is what a version search sees: the versions of Target's
// workspace, whose stack lives in Space.
type VersionScope struct {
	Target
	Space kernel.ULID
}

// Expired is a version retention may delete: its account and ID, which
// order a pass, and the run that wrote it, nil when no run did.
type Expired struct {
	Account kernel.AccountID
	ID      kernel.ULID
	Run     *kernel.ULID
}

// Version is a state version as the store keeps it: its metadata and its
// object's key in the states store.
type Version struct {
	stateapi.Version
	Key string
}

package stackaudit

import (
	"context"
	"encoding/json"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/state/core/port"
)

// ResourceStack is the type of the resource an entry of a stack names.
const ResourceStack = "STACK"

// Record records e, an entry of a stack, in store with the ID and name
// the API gives the stack, which stacks reads.
func Record(ctx context.Context, store port.Store, stacks port.Stacks, e kernel.AuditEntry) error {
	id, err := kernel.ParseULID(e.AffectedResource.ID)
	if err != nil {
		return err //nolint:wrapcheck // every entry here names a stack by its ID
	}
	st, err := stacks.Get(ctx, kernel.AccountID{ULID: e.AccountID}, id)
	if err != nil {
		return err //nolint:wrapcheck // the stacks domain names the read
	}
	known := map[string]any{}
	// Each entry's metadata is an object its caller encoded.
	_ = json.Unmarshal(e.AffectedResource.Metadata, &known)
	known["id"], known["name"] = st.Slug, st.Name
	e.AffectedResource.Metadata, _ = json.Marshal(known)
	return store.Audit(ctx, e) //nolint:wrapcheck // the store names the write
}

package api

import (
	"context"
	"encoding/json"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// StateOutput is one of a state's root module outputs: Value is its JSON
// value, and Sensitive whether the configuration marks it so.
type StateOutput struct {
	Name      string
	Value     json.RawMessage
	Sensitive bool
}

// StateOutputs is what a dependant's handover reads of its upstream's
// managed state for an output reference's expression, a back edge
// internal/app answers from the state domain's versions and binds after
// it constructs that domain.
type StateOutputs interface {
	// Outputs reads the outputs of the current version of acct's stack's
	// default workspace; none when it has no version or the version is
	// client-encrypted.
	Outputs(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]StateOutput, error)
}

package api

import (
	"context"
	"encoding/json"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ParseEnded is how a module's PARSE run ended, as a ParseHook reads it:
// its account, its module and its ID, the terminal state it entered,
// and, for a run that FINISHED, the module metadata document its runner
// recorded, byte for byte; nil for any other ending.
//
// ref: decision 0014 § "Module versions"
type ParseEnded struct {
	Account  kernel.AccountID
	Module   kernel.ULID
	Run      kernel.ULID
	State    kernel.RunState
	Metadata json.RawMessage
}

// ParseHook is the domain that owns modules, told of each of their PARSE
// runs' end, a back edge internal/app binds after it constructs that
// domain. Ended runs in the transaction that ends the run, whatever ends
// it, so what it writes commits with the run's end, and an error rolls
// the end back.
type ParseHook interface {
	Ended(ctx context.Context, e ParseEnded) error
}

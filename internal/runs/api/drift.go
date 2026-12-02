package api

import (
	"context"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// DriftDetectedKind is the event the runs domain appends to the outbox,
// in the transaction that finishes it, when a drift detection run's plan
// finds resources changed outside the tool. Its subject is the stack.
//
// ref: decision 0015 § "One event model"
const (
	DriftDetectedKind    = "drift_detected"
	DriftDetectedVersion = 1
)

// DriftDetected is a DriftDetectedKind event's document: the run that
// detected the drift, its stack, and each drifted resource in the order
// the plan lists them. It holds no attribute values.
//
//nolint:tagliatelle // the names the run_updated document sets
type DriftDetected struct {
	Run       DriftRun        `json:"run"`
	Stack     UpdatedStack    `json:"stack"`
	Resources []DriftResource `json:"resources"`
}

// DriftRun is the drift detection run a DriftDetected event is about:
// its ID, the commit hash it planned and its trigger, nil when it has
// none.
//
//nolint:tagliatelle // the names the run_updated document sets
type DriftRun struct {
	ID          kernel.ULID `json:"id"`
	Commit      string      `json:"commit"`
	TriggeredBy *string     `json:"triggered_by"`
}

// DriftResource is one drifted resource: its address, mode, type, name
// and provider, and what the plan's refresh found, as the tool names it,
// such as update or delete.
type DriftResource struct {
	Address  string   `json:"address"`
	Mode     string   `json:"mode"`
	Type     string   `json:"type"`
	Name     string   `json:"name"`
	Provider string   `json:"provider"`
	Actions  []string `json:"actions"`
}

// DriftDetectedSchema is the JSON Schema of DriftDetectedVersion's
// documents.
var DriftDetectedSchema = []byte(`{
	"type": "object",
	"required": ["run", "stack", "resources"],
	"properties": {
		"run": {
			"type": "object",
			"required": ["id", "commit", "triggered_by"],
			"properties": {
				"id": {"type": "string", "minLength": 26, "maxLength": 26},
				"commit": {"type": "string"},
				"triggered_by": {"type": ["string", "null"]}
			}
		},
		"stack": {
			"type": "object",
			"required": ["id", "ulid", "name"],
			"properties": {
				"id": {"type": "string", "minLength": 1},
				"ulid": {"type": "string", "minLength": 26, "maxLength": 26},
				"name": {"type": "string"}
			}
		},
		"resources": {
			"type": "array",
			"minItems": 1,
			"items": {
				"type": "object",
				"required": ["address", "mode", "type", "name", "provider", "actions"],
				"properties": {
					"address": {"type": "string", "minLength": 1},
					"mode": {"type": "string"},
					"type": {"type": "string"},
					"name": {"type": "string"},
					"provider": {"type": "string"},
					"actions": {"type": "array", "items": {"type": "string"}}
				}
			}
		}
	}
}`)

// Drift is a finished drift detection run as a DriftHook reads it: its
// account, ID and stack, the commit hash it planned, and the addresses of
// the resources its plan's refresh found changed outside the tool, in the
// plan's order and empty when it found none.
type Drift struct {
	Account   kernel.AccountID
	Run       kernel.ULID
	Stack     kernel.ULID
	Commit    string
	Addresses []string
}

// DriftHook is a domain that acts on a drift detection run's finish, a
// back edge internal/app binds after it constructs that domain. Finished
// runs in the transaction that finishes the run, which holds the run's
// row, after any DriftDetectedKind event is appended, so what it writes
// commits with the run's end; an error rolls the finish back.
type DriftHook interface {
	Finished(ctx context.Context, d Drift) error
}

// DriftedResource is a resource a drift detection run marked drifted:
// its address in its stack, when drift was first detected on it, and the
// run that detected it then.
type DriftedResource struct {
	Address   string
	DriftedAt time.Time
	Run       kernel.ULID
}

// DriftedResources reads the resources of acct's stack that are marked
// drifted, in the order of their addresses, none for a stack that is not
// drifted. A drift detection run that finishes marks the resources its
// plan would change, and clears the stack's marks when it would change
// none; a tracked run that finishes and a destroy clear them, and a
// drift detection run that fails leaves them. The resources domain reads
// each managed entity's drifted time from it.
type DriftedResources interface {
	DriftedResources(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]DriftedResource, error)
}

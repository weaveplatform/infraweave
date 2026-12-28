package api

import "github.com/weaveplatform/infraweave/internal/kernel"

// The event kind of a change to a private pool's worker, and its schema's
// version.
//
// ref: decision 0015
const (
	WorkerUpdatedKind    = "worker_updated"
	WorkerUpdatedVersion = 1
)

// WorkerChange is what happened to a worker.
type WorkerChange string

// The changes of a worker. A worker that takes or ends a run changes its run,
// not itself.
const (
	WorkerRegistered WorkerChange = "registered"
	WorkerOnline     WorkerChange = "online"
	WorkerOffline    WorkerChange = "offline"
	WorkerDrained    WorkerChange = "drained"
	WorkerUndrained  WorkerChange = "undrained"
	WorkerLeft       WorkerChange = "left"
)

// WorkerUpdated is a WorkerUpdatedKind event's document.
//
//nolint:tagliatelle // the shared kinds are snake_case
type WorkerUpdated struct {
	Change     WorkerChange      `json:"change"`
	Worker     UpdatedWorker     `json:"worker"`
	WorkerPool UpdatedWorkerPool `json:"worker_pool"`
}

// UpdatedWorker is the worker as the change left it.
type UpdatedWorker struct {
	ID      kernel.ULID `json:"id"`
	Status  string      `json:"status"`
	Busy    bool        `json:"busy"`
	Drained bool        `json:"drained"`
}

// UpdatedWorkerPool is the worker's pool. Public is false: a public pool's
// workers belong to no account, which an event does.
type UpdatedWorkerPool struct {
	ID     kernel.ULID `json:"id"`
	Public bool        `json:"public"`
}

// WorkerUpdatedSchema is the JSON Schema of WorkerUpdatedVersion's documents.
var WorkerUpdatedSchema = []byte(`{
	"type": "object",
	"required": ["change", "worker", "worker_pool"],
	"properties": {
		"change": {"enum": ["registered", "online", "offline", "drained", "undrained", "left"]},
		"worker": {
			"type": "object",
			"required": ["id", "status", "busy", "drained"],
			"properties": {
				"id": {"type": "string", "minLength": 26, "maxLength": 26},
				"status": {"enum": ["IDLE", "BUSY", "DRAINED", "OFFLINE"]},
				"busy": {"type": "boolean"},
				"drained": {"type": "boolean"}
			}
		},
		"worker_pool": {
			"type": "object",
			"required": ["id", "public"],
			"properties": {
				"id": {"type": "string", "minLength": 26, "maxLength": 26},
				"public": {"type": "boolean"}
			}
		}
	}
}`)

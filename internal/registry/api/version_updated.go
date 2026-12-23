package api

// VersionUpdatedKind is the outbox kind of a module version that left
// PENDING, and VersionUpdatedVersion the version of its document's schema.
//
// ref: decision 0015 § "One event model"
const (
	VersionUpdatedKind    = "module_version"
	VersionUpdatedVersion = 1
)

// VersionUpdated is the document of a module version's outcome, in the
// shape the notification policy's module_version input has, as of the
// change. A version leaves PENDING once, so it has one such event. Times
// are nanoseconds since the Unix epoch.
//
// ref: report 19 § 3
type VersionUpdated struct {
	Module  VersionModule   `json:"module"`
	Version VersionDocument `json:"version"`
}

// VersionModule is the version's module; ID is its slug.
//
//nolint:tagliatelle // the names the notification policy's input sets
type VersionModule struct {
	Administrative    bool        `json:"administrative"`
	Branch            string      `json:"branch"`
	ID                string      `json:"id"`
	Labels            []string    `json:"labels"`
	Name              string      `json:"name"`
	Namespace         string      `json:"namespace"`
	ProjectRoot       string      `json:"project_root"`
	Repository        string      `json:"repository"`
	Space             NamedLabels `json:"space"`
	TerraformProvider string      `json:"terraform_provider"`
	// WorkerPool is null for a module that runs on the public pool.
	WorkerPool *VersionPool `json:"worker_pool"`
}

// NamedLabels is a space by ID, name and labels.
type NamedLabels struct {
	ID     string   `json:"id"`
	Labels []string `json:"labels"`
	Name   string   `json:"name"`
}

// VersionPool is a module's worker pool.
type VersionPool struct {
	ID     string   `json:"id"`
	Labels []string `json:"labels"`
	Name   string   `json:"name"`
	Public bool     `json:"public"`
}

// VersionDocument is the version: its state is ACTIVE or FAILED, and
// Latest whether it holds the module's highest ACTIVE number.
//
//nolint:tagliatelle // as above
type VersionDocument struct {
	Commit    VersionCommit    `json:"commit"`
	CreatedAt int64            `json:"created_at"`
	ID        string           `json:"id"`
	Latest    bool             `json:"latest"`
	Number    string           `json:"number"`
	State     string           `json:"state"`
	TestRuns  []VersionTestRun `json:"test_runs"`
}

// VersionCommit is the commit the version was released from.
//
//nolint:tagliatelle // as above
type VersionCommit struct {
	Author    string `json:"author"`
	Branch    string `json:"branch"`
	CreatedAt int64  `json:"created_at"`
	Hash      string `json:"hash"`
	Message   string `json:"message"`
	Tag       string `json:"tag"`
	URL       string `json:"url"`
}

// VersionTestRun is one of the version's test runs, titled by its case's
// name.
//
//nolint:tagliatelle // as above
type VersionTestRun struct {
	CreatedAt int64  `json:"created_at"`
	ID        string `json:"id"`
	State     string `json:"state"`
	Title     string `json:"title"`
	UpdatedAt int64  `json:"updated_at"`
}

// VersionUpdatedSchema is the JSON Schema of VersionUpdatedVersion's
// documents. It admits no other member, so one added later is a new
// version of the schema.
var VersionUpdatedSchema = []byte(`{
	"type": "object", "additionalProperties": false, "required": ["module", "version"],
	"properties": {
		"module": {
			"type": "object", "additionalProperties": false,
			"required": ["administrative", "branch", "id", "labels", "name", "namespace", "project_root",
				"repository", "space", "terraform_provider", "worker_pool"],
			"properties": {
				"administrative": {"type": "boolean"},
				"branch": {"type": "string"},
				"id": {"type": "string", "minLength": 1},
				"labels": {"$ref": "#/$defs/labels"},
				"name": {"type": "string", "minLength": 1},
				"namespace": {"type": "string"},
				"project_root": {"type": "string"},
				"repository": {"type": "string"},
				"space": {
					"type": "object", "additionalProperties": false, "required": ["id", "labels", "name"],
					"properties": {
						"id": {"type": "string", "minLength": 1}, "labels": {"$ref": "#/$defs/labels"}, "name": {"type": "string"}
					}
				},
				"terraform_provider": {"type": "string", "minLength": 1},
				"worker_pool": {
					"type": ["object", "null"], "additionalProperties": false, "required": ["id", "labels", "name", "public"],
					"properties": {
						"id": {"type": "string"}, "labels": {"$ref": "#/$defs/labels"}, "name": {"type": "string"},
						"public": {"type": "boolean"}
					}
				}
			}
		},
		"version": {
			"type": "object", "additionalProperties": false,
			"required": ["commit", "created_at", "id", "latest", "number", "state", "test_runs"],
			"properties": {
				"commit": {
					"type": "object", "additionalProperties": false,
					"required": ["author", "branch", "created_at", "hash", "message", "tag", "url"],
					"properties": {
						"author": {"type": "string"}, "branch": {"type": "string"}, "created_at": {"type": "integer"},
						"hash": {"type": "string"}, "message": {"type": "string"}, "tag": {"type": "string"}, "url": {"type": "string"}
					}
				},
				"created_at": {"type": "integer"},
				"id": {"type": "string", "minLength": 26, "maxLength": 26},
				"latest": {"type": "boolean"},
				"number": {"type": "string", "minLength": 1},
				"state": {"enum": ["ACTIVE", "FAILED"]},
				"test_runs": {
					"type": "array",
					"items": {
						"type": "object", "additionalProperties": false,
						"required": ["created_at", "id", "state", "title", "updated_at"],
						"properties": {
							"created_at": {"type": "integer"}, "id": {"type": "string", "minLength": 26, "maxLength": 26},
							"state": {"type": "string", "minLength": 1}, "title": {"type": "string"}, "updated_at": {"type": "integer"}
						}
					}
				}
			}
		}
	},
	"$defs": {"labels": {"type": "array", "items": {"type": "string"}}}
}`)

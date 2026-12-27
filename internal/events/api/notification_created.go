package api

// NotificationCreatedKind is the outbox kind of an entry of the
// notification inbox that opened or occurred again. Neither the inbox nor a
// notification policy reads it, so no entry causes another.
//
// ref: decision 0015 § "One event model"
const (
	NotificationCreatedKind    = "notification_created"
	NotificationCreatedVersion = 1
)

// NotificationCreated is a NotificationCreatedKind event's document: the
// entry without its body, which may be a whole log. LastOccurrenceAt is in
// nanoseconds.
//
//nolint:tagliatelle // snake_case, as every event document
type NotificationCreated struct {
	ID               string `json:"id"`
	Type             string `json:"type"`
	Target           string `json:"target"`
	Severity         string `json:"severity"`
	Title            string `json:"title"`
	GroupingKey      string `json:"grouping_key"`
	OccurrencesCount int64  `json:"occurrences_count"`
	LastOccurrenceAt int64  `json:"last_occurrence_at"`
}

// NotificationCreatedSchema is the JSON Schema of
// NotificationCreatedVersion's documents.
var NotificationCreatedSchema = []byte(`{
	"type": "object", "additionalProperties": false,
	"required": ["id", "type", "target", "severity", "title", "grouping_key", "occurrences_count", "last_occurrence_at"],
	"properties": {
		"id": {"type": "string", "minLength": 26, "maxLength": 26},
		"type": {"enum": ["ACCOUNT", "AWS_INTEGRATION", "MODULE", "POLICY", "STACK", "WORKER_POOL"]},
		"target": {"type": "string", "minLength": 1},
		"severity": {"enum": ["INFO", "WARNING", "ERROR"]},
		"title": {"type": "string"},
		"grouping_key": {"type": "string", "minLength": 1},
		"occurrences_count": {"type": "integer", "minimum": 1},
		"last_occurrence_at": {"type": "integer"}
	}
}`)

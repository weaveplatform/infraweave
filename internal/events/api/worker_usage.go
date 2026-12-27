package api

// WorkerUsageKind is the outbox kind of a worker usage warning.
//
// ref: decision 0015 § "One event model"
const (
	WorkerUsageKind    = "worker_usage"
	WorkerUsageVersion = 1
)

// WorkerUsage is a WorkerUsageKind event's document, the notification
// policy's worker_usage input. The percentile is of the workers that the
// account's private pools had busy together in each sampled minute of the
// cycle, which is a calendar month in UTC, its bounds in Unix seconds and
// its end exclusive. Previous figures are the preceding assessment's in
// the same month. The burst figures are always 0, because infraweave has
// no burst budget.
//
// ref: report 19 § "Input documents"
//
//nolint:tagliatelle // the names the notification policy's input sets
type WorkerUsage struct {
	Severity                                  string  `json:"severity"`
	Message                                   string  `json:"message"`
	ContractedLimit                           int64   `json:"contracted_limit"`
	ContractedPercentile                      int64   `json:"contracted_percentile"`
	ConcurrencyAtContractedPercentile         int64   `json:"concurrency_at_contracted_percentile"`
	PreviousConcurrencyAtContractedPercentile int64   `json:"previous_concurrency_at_contracted_percentile"`
	LimitRatio                                float64 `json:"limit_ratio"`
	PreviousLimitRatio                        float64 `json:"previous_limit_ratio"`
	BurstBudgetMinutes                        int64   `json:"burst_budget_minutes"`
	BurstUsedMinutes                          int64   `json:"burst_used_minutes"`
	BurstRemainingMinutes                     int64   `json:"burst_remaining_minutes"`
	BurstRatio                                float64 `json:"burst_ratio"`
	PreviousBurstUsedMinutes                  int64   `json:"previous_burst_used_minutes"`
	PreviousBurstRatio                        float64 `json:"previous_burst_ratio"`
	CycleStart                                int64   `json:"cycle_start"`
	CycleEnd                                  int64   `json:"cycle_end"`
}

// WorkerUsageSchema is the JSON Schema of WorkerUsageVersion's documents.
var WorkerUsageSchema = []byte(`{
	"type": "object", "additionalProperties": false,
	"required": ["severity", "message", "contracted_limit", "contracted_percentile",
		"concurrency_at_contracted_percentile", "previous_concurrency_at_contracted_percentile",
		"limit_ratio", "previous_limit_ratio", "burst_budget_minutes", "burst_used_minutes",
		"burst_remaining_minutes", "burst_ratio", "previous_burst_used_minutes",
		"previous_burst_ratio", "cycle_start", "cycle_end"],
	"properties": {
		"severity": {"enum": ["INFO", "WARNING", "ERROR"]},
		"message": {"type": "string", "minLength": 1},
		"contracted_limit": {"type": "integer", "minimum": 1},
		"contracted_percentile": {"type": "integer", "minimum": 1, "maximum": 100},
		"concurrency_at_contracted_percentile": {"type": "integer", "minimum": 0},
		"previous_concurrency_at_contracted_percentile": {"type": "integer", "minimum": 0},
		"limit_ratio": {"type": "number", "minimum": 0},
		"previous_limit_ratio": {"type": "number", "minimum": 0},
		"burst_budget_minutes": {"const": 0},
		"burst_used_minutes": {"const": 0},
		"burst_remaining_minutes": {"const": 0},
		"burst_ratio": {"const": 0},
		"previous_burst_used_minutes": {"const": 0},
		"previous_burst_ratio": {"const": 0},
		"cycle_start": {"type": "integer", "minimum": 0},
		"cycle_end": {"type": "integer", "minimum": 0}
	}
}`)

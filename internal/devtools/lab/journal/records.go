package journal

import "encoding/json"

// ResultFile and CleanupFile are the run's outcome records in its directory.
const (
	ResultFile  = "result.json"
	CleanupFile = "cleanup.json"
)

// Result is result.json: what a suite run ran, against which checkout, and
// whether it passed with its cleanup verified. It preserves the journal fixtures' run
// record.
type Result struct {
	// Suite is the suite name; the record calls it the batch.
	Suite            string `json:"batch"`
	Revision         string `json:"revision"`
	Cloud            string `json:"cloud,omitempty"`
	Dirty            bool   `json:"dirty"`
	Passed           bool   `json:"passed"`
	Skipped          bool   `json:"skipped,omitempty"`
	SkipReason       string `json:"skipReason,omitempty"`
	TerraformVersion string `json:"terraformVersion"`
	// Run is set once the platform is up and the scenarios start.
	*Run
	// Census is set once every selected scenario passed.
	*Census
	Error        string           `json:"error,omitempty"`
	Cleanup      *json.RawMessage `json:"cleanup,omitempty"`
	CleanupError string           `json:"cleanupError,omitempty"`
}

// Run is what a suite run handed the acceptance suite.
type Run struct {
	Features  string            `json:"features"`
	Tags      string            `json:"tags"`
	Partition string            `json:"partition"`
	FIPS      bool              `json:"fips"`
	Images    map[string]string `json:"images"`
	OPA       string            `json:"opa"`
}

// Census counts the scenarios and steps the cucumber report holds.
type Census struct {
	Scenarios int `json:"scenarios"`
	Steps     int `json:"steps"`
}

// Resources are the Docker resources that carry a run's owner label.
type Resources struct {
	Containers []string `json:"containers"`
	Volumes    []string `json:"volumes"`
	Networks   []string `json:"networks"`
}

// Absent reports whether no resource remains.
func (r Resources) Absent() bool {
	return len(r.Containers) == 0 && len(r.Volumes) == 0 && len(r.Networks) == 0
}

// Cleanup is cleanup.json: what a run's cleanup found before and after,
// and whether it verified that nothing it owned remains. A local platform
// records its resources and state; a managed cloud suite records each
// cloud's outcome and its local platform's cleanup. A cleanup that could
// not run records only Passed false and Error.
type Cleanup struct {
	Owner                string                     `json:"owner,omitempty"`
	Before               *Resources                 `json:"before,omitempty"`
	After                *Resources                 `json:"after,omitempty"`
	EmptyState           *bool                      `json:"emptyState,omitempty"`
	Clouds               map[string]json.RawMessage `json:"clouds,omitempty"`
	Platform             *Cleanup                   `json:"platform,omitempty"`
	Passed               bool                       `json:"passed"`
	Error                string                     `json:"error,omitempty"`
	PrivateInputsRemoved bool                       `json:"privateInputsRemoved,omitempty"`
}

// MarshalJSON writes an empty list for each kind without resources, as
// the Docker owner filter reports them.
func (r Resources) MarshalJSON() ([]byte, error) {
	type plain Resources
	p := plain(r)
	for _, list := range []*[]string{&p.Containers, &p.Volumes, &p.Networks} {
		if *list == nil {
			*list = []string{}
		}
	}
	return json.Marshal(p) //nolint:wrapcheck // the encoder calling MarshalJSON wraps it
}

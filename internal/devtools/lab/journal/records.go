package journal

import "encoding/json"

// ResultFile and CleanupFile are the run's outcome records in its directory.
const (
	ResultFile  = "result.json"
	CleanupFile = "cleanup.json"
)

// Result is result.json: what a run ran, against which checkout, and
// whether it passed with its cleanup verified.
type Result struct {
	// CapabilityProfile is the capability profile's ID,
	// <hosting-environment>/<name>.
	CapabilityProfile string `json:"capabilityProfile"`
	Revision          string `json:"revision"`
	Dirty             bool   `json:"dirty"`
	Passed            bool   `json:"passed"`
	TerraformVersion  string `json:"terraformVersion"`
	// Run is set once the platform is up and the gherkin feature scenarios start.
	*Run
	// Census is set once every selected gherkin feature scenario passed.
	*Census
	// VersionControlProvider is the provider a vcs run reached, as its
	// @version-control-provider: tag's suffix names it.
	VersionControlProvider string `json:"versionControlProvider,omitempty"`
	// ChatService is the chat service a chat run reached, as its
	// @chat-service: tag's suffix names it.
	ChatService string `json:"chatService,omitempty"`
	// Skipped is why an optional provider's run ran nothing. A skipped
	// run never passed: Passed stays false.
	Skipped string `json:"skipped,omitempty"`
	// Phases are the parts of a run that ran apart, in order: the vcs
	// platform's source contract and each feature file's deployment.
	Phases       []Phase          `json:"phases,omitempty"`
	Error        string           `json:"error,omitempty"`
	Cleanup      *json.RawMessage `json:"cleanup,omitempty"`
	CleanupError string           `json:"cleanupError,omitempty"`
	// Narrowed lists what the run was given that selects fewer gherkin
	// feature scenarios than the capability profile's file does, each as
	// <dimension>=<value>, or tags or features. A narrowed run proves less
	// than its capability profile, so no commit status reports it.
	Narrowed []string `json:"narrowed,omitempty"`
	// Notes are what the run reports beside its outcome without failing
	// it, such as a proof still pending.
	Notes []string `json:"notes,omitempty"`
}

// Phase is one part of a run that ran apart: what it ran, where its
// records are, relative to the run directory, and how it ended.
type Phase struct {
	Name      string `json:"name"`
	Directory string `json:"directory"`
	Passed    bool   `json:"passed"`
	// Census is set once every selected gherkin feature scenario of a
	// feature phase passed.
	*Census
	Error string `json:"error,omitempty"`
	// Skipped is why a phase never ran; a skipped phase never passed.
	Skipped string `json:"skipped,omitempty"`
	// Note is what a phase reports beside its outcome without failing it,
	// such as a proof still pending, its notes joined by "; ".
	Note string `json:"note,omitempty"`
}

// Run is what a run handed the acceptance harness.
type Run struct {
	Features             string            `json:"features"`
	Tags                 string            `json:"tags"`
	ParallelJobPartition string            `json:"parallelJobPartition"`
	FIPS                 bool              `json:"fips"`
	Images               map[string]string `json:"images"`
	OPA                  string            `json:"opa"`
}

// Census counts the gherkin feature scenarios and steps the cucumber report holds.
type Census struct {
	GherkinFeatureScenarios int `json:"gherkinFeatureScenarios"`
	Steps                   int `json:"steps"`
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
// records its resources and state; a managed cloud platform records each
// cloud's outcome, the platform's offboarding, what it read back outside
// the clouds and the runner's services' cleanup; a vcs run records each
// deployment's cleanup and its provider's; a chat run records its service's
// beside its resources. A cleanup that could not run
// records only Passed false and Error.
type Cleanup struct {
	Owner string `json:"owner,omitempty"`
	// Phases are the cleanups of a vcs run's deployments, by phase.
	Phases map[string]Cleanup `json:"phases,omitempty"`
	// VCS is what a vcs run's cleanup did to its provider: hooks,
	// Terraform, readback, tunnel and container.
	VCS json.RawMessage `json:"vcs,omitempty"`
	// Chat is what a chat run's cleanup did to its service's channel.
	Chat       json.RawMessage            `json:"chat,omitempty"`
	Before     *Resources                 `json:"before,omitempty"`
	After      *Resources                 `json:"after,omitempty"`
	EmptyState *bool                      `json:"emptyState,omitempty"`
	Clouds     map[string]json.RawMessage `json:"clouds,omitempty"`
	// Platform is the platform's own cleanup: a managed cloud platform's
	// offboarding of the run's organizations.
	Platform *Cleanup `json:"platform,omitempty"`
	// Offboarding is how the platform's offboarding ended: offboarded,
	// never-onboarded, unreachable, skipped-resumed, platform-destroyed or failed.
	Offboarding string `json:"offboarding,omitempty"`
	// Externals are what the run owns outside every cloud, each read back.
	Externals []External `json:"externals,omitempty"`
	// Runner is the cleanup of the services a managed cloud platform ran
	// on the runner's Docker.
	Runner               *Cleanup `json:"runner,omitempty"`
	Passed               bool     `json:"passed"`
	Error                string   `json:"error,omitempty"`
	PrivateInputsRemoved bool     `json:"privateInputsRemoved,omitempty"`
}

// External is one resource a run owns outside every cloud, as its
// readback found it: absent, present or unknown.
type External struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Outcome string `json:"outcome"`
	Error   string `json:"error,omitempty"`
}

// MarshalJSON writes an empty list for each kind without resources, so an
// absent kind reads as none rather than unchecked.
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

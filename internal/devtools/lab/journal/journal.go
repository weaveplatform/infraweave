package journal

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// File is the deployment journal's name in a suite run's directory.
const File = "deployment.json"

// Schema is the journal schema this package reads and writes.
const Schema = 2

// KindManagedCloudPlatform marks the journal of a run that provisions the
// managed cloud platform's test infrastructure;
// a local platform's journal has no kind.
const KindManagedCloudPlatform = "managed-cloud-platform"

// OwnerLabel is the label, or the annotation, that names a resource's owner
// on Docker, Kubernetes and every cloud but Google.
const OwnerLabel = "io.infraweave.lab.owner"

// CapabilityProfileLabel is the label, or the annotation, that names the
// platform capability profile of the run that created a resource.
const CapabilityProfileLabel = "io.infraweave.lab.capability-profile"

// GCPOwnerLabel is OwnerLabel as GCP label keys admit it, without
// dots.
const GCPOwnerLabel = "io_infraweave_lab_owner"

// ownerPattern is the form of a run's owner: "iw-lab-" and up to 60
// lowercase letters, digits and dashes.
var ownerPattern = regexp.MustCompile(`^iw-lab-[a-z0-9-]{1,60}$`)

var (
	// ErrOwner is returned for an owner outside the owner pattern.
	ErrOwner = errors.New("invalid deployment owner")
	// ErrJournal is returned for a journal that does not decode, whose
	// schema differs from Schema or that names no hosting environment.
	ErrJournal = errors.New("invalid deployment journal")
)

// NewOwner returns a fresh owner, iw-lab- and 32 hexadecimal digits of a
// random 128-bit value.
func NewOwner() string {
	b := make([]byte, 16)
	// crypto/rand.Read never returns an error.
	_, _ = rand.Read(b)
	return "iw-lab-" + hex.EncodeToString(b)
}

// CheckOwner returns ErrOwner unless owner matches the owner pattern, so a
// cleanup filter can never select another invocation's resources.
func CheckOwner(owner string) error {
	if !ownerPattern.MatchString(owner) {
		return fmt.Errorf("%w %q", ErrOwner, owner)
	}
	return nil
}

// Deployment is deployment.json: who owns a suite run's resources and, for
// a managed cloud suite, each cloud's stages and inventory, in the order
// its golden files keep.
type Deployment struct {
	Schema int    `json:"schema"`
	Kind   string `json:"kind,omitempty"`
	Owner  string `json:"owner"`
	// HostingEnvironment is the platform hosting environment the run
	// deployed into; every journal names it.
	HostingEnvironment string `json:"hostingEnvironment"`
	// CapabilityProfile is the ID of the capability profile the deployment
	// serves, <hosting-environment>/<name>; empty for a
	// managed-cloud-platform deployment, which serves several.
	CapabilityProfile string `json:"capabilityProfile,omitempty"`
	Terraform         string `json:"terraform"`
	// DefinitionSHA256 is the suite file's digest.
	DefinitionSHA256 string `json:"definitionSHA256,omitempty"` //nolint:tagliatelle // the journal's own key, which spells the digest's algorithm in capitals
	Parallelism      int    `json:"parallelism,omitempty"`
	CleanupSeconds   int    `json:"cleanupSeconds,omitempty"`
	// ExpiresAt is in UTC, to the second.
	ExpiresAt                     time.Time `json:"expiresAt,omitzero"`
	ProvisionedTestInfrastructure string    `json:"provisionedTestInfrastructure,omitempty"`
	// Issuer is the issuer of the runner's Dex that a deployment outside
	// the runner signs users in through; empty when the run applied none.
	Issuer string            `json:"issuer,omitempty"`
	Clouds map[string]*Cloud `json:"clouds,omitempty"`
}

// Cloud is one cloud's entry in a managed cloud journal. The stage values
// are pending, applying or applied; the opaque sections are written by the
// stages that own them and read back by cleanup.
type Cloud struct {
	Root              string            `json:"root"`
	Stages            map[string]string `json:"stages"`
	Identifiers       map[string]string `json:"identifiers"`
	Cluster           json.RawMessage   `json:"cluster"`
	Inventory         []json.RawMessage `json:"inventory"`
	Platform          json.RawMessage   `json:"platform,omitempty"`
	PlatformInventory []json.RawMessage `json:"platformInventory,omitempty"`
	Onboarding        json.RawMessage   `json:"onboarding,omitempty"`
	Setup             json.RawMessage   `json:"setup,omitempty"`
}

// Redactor redacts the account identifiers of every cloud of d.
func (d *Deployment) Redactor() *evidence.Redactor {
	r := &evidence.Redactor{}
	for _, c := range d.Clouds {
		r.Identifiers(c.Identifiers)
	}
	return r
}

// Ownership is what every owned resource of a managed cloud suite carries:
// the Terraform roots' ownership variable.
type Ownership struct {
	Owner             string            `json:"owner"`
	CapabilityProfile string            `json:"capability_profile"` //nolint:tagliatelle // the Terraform roots' ownership variable
	ExpiresAt         string            `json:"expires_at"`         //nolint:tagliatelle // the Terraform roots' ownership variable
	Labels            map[string]string `json:"labels"`
}

// Ownership returns the ownership the stages of d pass to their roots.
func (d *Deployment) Ownership() Ownership {
	return Ownership{
		Owner: d.Owner, CapabilityProfile: d.CapabilityProfile, ExpiresAt: d.ExpiresAt.UTC().Format(time.RFC3339),
		Labels: map[string]string{
			OwnerLabel: d.Owner, CapabilityProfileLabel: d.CapabilityProfile, "io.infraweave.lab.managed-by": "terraform",
		},
	}
}

// WriteJSON writes value to path as indented JSON with a final newline, in
// a file its owner alone reads.
func WriteJSON(path string, value any) error {
	raw, err := evidence.MarshalJSON(value)
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := evidence.WritePrivate(path, raw); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	return nil
}

// ReadJSON decodes the JSON file at path into out, refusing unknown keys.
func ReadJSON(path string, out any) error {
	f, err := os.Open(path) //nolint:gosec // the lab reads its own run directory
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrJournal, path, err)
	}
	return nil
}

// Read returns the journal of the suite run in directory, refusing one of
// another schema, with a malformed owner or without a hosting environment.
func Read(directory string) (*Deployment, error) {
	var d Deployment
	if err := ReadJSON(filepath.Join(directory, File), &d); err != nil {
		return nil, err
	}
	if d.Schema != Schema {
		return nil, fmt.Errorf("%w: schema %d, want %d", ErrJournal, d.Schema, Schema)
	}
	if err := check(&d); err != nil {
		return nil, err
	}
	return &d, nil
}

// check refuses a journal with a malformed owner or without a hosting
// environment: a managed-cloud-platform deployment serves several
// capability profiles and names none, so the hosting environment is what
// every journal names.
func check(d *Deployment) error {
	if err := CheckOwner(d.Owner); err != nil {
		return err
	}
	if d.HostingEnvironment == "" {
		return fmt.Errorf("%w: it names no hosting environment", ErrJournal)
	}
	return nil
}

// Write writes d as the journal of the suite run in directory, refusing
// what Read refuses but the schema.
func Write(directory string, d *Deployment) error {
	if err := check(d); err != nil {
		return err
	}
	d.ExpiresAt = d.ExpiresAt.UTC().Truncate(time.Second)
	return WriteJSON(filepath.Join(directory, File), d)
}

// ErrUnknownCloud is returned for a cloud the journal has no entry for.
var ErrUnknownCloud = errors.New("the journal has no such cloud")

// Journal is a managed cloud suite's journal while it runs: the stages of
// every cloud update it under one lock and each update is written at once,
// so a cleanup after an interruption reads every stage applied so far.
type Journal struct {
	mu        sync.Mutex
	directory string
	value     *Deployment
}

// Create writes d as the journal of the suite run in directory and returns
// it for updates.
func Create(directory string, d *Deployment) (*Journal, error) {
	if err := Write(directory, d); err != nil {
		return nil, err
	}
	return &Journal{directory: directory, value: d}, nil
}

// Record applies change to cloud's entry and writes the journal.
func (j *Journal) Record(cloud string, change func(*Cloud)) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	entry, ok := j.value.Clouds[cloud]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownCloud, cloud)
	}
	change(entry)
	return Write(j.directory, j.value)
}

// Stage sets cloud's stage to status, applies change when it is not nil,
// and writes the journal.
func (j *Journal) Stage(cloud, stage, status string, change func(*Cloud)) error {
	return j.Record(cloud, func(c *Cloud) {
		if c.Stages == nil {
			c.Stages = map[string]string{}
		}
		c.Stages[stage] = status
		if change != nil {
			change(c)
		}
	})
}

// MarshalJSON writes an empty object or list for each section not yet set,
// so every cloud's record has the same keys from its first write.
func (c Cloud) MarshalJSON() ([]byte, error) {
	type plain Cloud
	p := plain(c)
	if p.Stages == nil {
		p.Stages = map[string]string{}
	}
	if p.Identifiers == nil {
		p.Identifiers = map[string]string{}
	}
	if p.Cluster == nil {
		p.Cluster = json.RawMessage("{}")
	}
	if p.Inventory == nil {
		p.Inventory = []json.RawMessage{}
	}
	return json.Marshal(p) //nolint:wrapcheck // the encoder calling MarshalJSON wraps it
}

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

	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

// File is the deployment journal's name in a suite run's directory.
const File = "deployment.json"

// Schema is the journal schema this package reads and writes.
const Schema = 1

// KindManagedCloudWorkers marks the journal of a managed cloud suite run;
// a local platform's journal has no kind.
const KindManagedCloudWorkers = "managed-cloud-workers"

// KindCloudFixture marks a per-run object-store or KEK and signer deployment.
const KindCloudFixture = "cloud-fixture"

// OwnerLabel is the label, or the annotation, that names a resource's owner
// on Docker, Kubernetes and every cloud but Google.
const OwnerLabel = "io.infraweave.lab.owner"

// GoogleOwnerLabel is OwnerLabel as Google's label keys admit it, without
// dots.
const GoogleOwnerLabel = "io_infraweave_lab_owner"

// ownerPattern is shared by the cloud coordinator and local suites.
var ownerPattern = regexp.MustCompile(`^iw-lab-[a-z0-9-]{1,60}$`)

var (
	// ErrOwner is returned for an owner outside the owner pattern.
	ErrOwner = errors.New("invalid deployment owner")
	// ErrJournal is returned for a journal that does not decode or whose
	// schema differs from Schema.
	ErrJournal = errors.New("invalid deployment journal")
)

// NewOwner returns a fresh owner, iw-lab- and 32 hexadecimal digits, as
// the cloud coordinator uses.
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
// a managed cloud suite, each cloud's stages and inventory. Its keys and
// their order are shared with the managed cloud coordinator.
type Deployment struct {
	Schema int    `json:"schema"`
	Kind   string `json:"kind,omitempty"`
	Owner  string `json:"owner"`
	// Suite is the suite name; the journal calls it the batch.
	Suite     string `json:"batch"`
	Terraform string `json:"terraform"`
	// Revision identifies the checkout needed for Terraform recovery.
	Revision string `json:"revision,omitempty"`
	// DefinitionSHA256 is the suite file's digest.
	DefinitionSHA256 string `json:"definitionSHA256,omitempty"` //nolint:tagliatelle // stable journal key
	Parallelism      int    `json:"parallelism,omitempty"`
	CleanupSeconds   int    `json:"cleanupSeconds,omitempty"`
	// RuntimeCoverage identifies runs started with instrumented preview images.
	RuntimeCoverage bool `json:"runtimeCoverage,omitempty"`
	// ExpiresAt is in UTC, to the second.
	ExpiresAt time.Time         `json:"expiresAt,omitzero"`
	Platform  string            `json:"platform,omitempty"`
	Provider  string            `json:"provider,omitempty"`
	Clouds    map[string]*Cloud `json:"clouds,omitempty"`
	// State binds a runner's receipt to the bucket and region it used.
	State *StateLocation `json:"state,omitempty"`
	// TeardownVerified allows retirement to resume after a runner failure.
	TeardownVerified bool `json:"teardownVerified,omitempty"`
	// TeardownReadback is the redacted provider report retained until retirement.
	TeardownReadback json.RawMessage `json:"teardownReadback,omitempty"`
}

// StateLocation identifies the remote backend without recording credentials.
type StateLocation struct {
	Bucket string `json:"bucket"`
	Region string `json:"region"`
}

// Cloud is one cloud's entry in a managed cloud journal. The stage values
// track apply and teardown. The opaque sections are written by the stages
// that own them and read back by cleanup.
type Cloud struct {
	Root              string            `json:"root"`
	Stages            map[string]string `json:"stages"`
	Identifiers       map[string]string `json:"identifiers"`
	Cluster           json.RawMessage   `json:"cluster"`
	Inventory         []json.RawMessage `json:"inventory"`
	Platform          json.RawMessage   `json:"platform,omitempty"`
	PlatformInventory []json.RawMessage `json:"platformInventory,omitempty"`
	Onboarding        json.RawMessage   `json:"onboarding,omitempty"`
	Offboarded        bool              `json:"offboarded,omitempty"`
	Setup             json.RawMessage   `json:"setup,omitempty"`
	Controller        json.RawMessage   `json:"controller,omitempty"`
}

// Redactor redacts the account identifiers of every cloud of d.
func (d *Deployment) Redactor() *evidence.Redactor {
	r := &evidence.Redactor{}
	for _, c := range d.Clouds {
		if c != nil {
			r.Identifiers(c.Identifiers)
		}
	}
	return r
}

// Ownership is what every owned resource of a managed cloud suite carries.
type Ownership struct {
	Owner     string            `json:"owner"`
	Suite     string            `json:"batch"`
	ExpiresAt string            `json:"expires_at"` //nolint:tagliatelle // the Terraform roots' ownership variable
	Labels    map[string]string `json:"labels"`
}

// Ownership returns the ownership the stages of d pass to their roots.
func (d *Deployment) Ownership() Ownership {
	return Ownership{
		Owner: d.Owner, Suite: d.Suite, ExpiresAt: d.ExpiresAt.UTC().Format(time.RFC3339),
		Labels: map[string]string{
			OwnerLabel: d.Owner, "io.infraweave.lab.batch": d.Suite, "io.infraweave.lab.managed-by": "terraform",
		},
	}
}

// WriteJSON writes value to path as JSON indented
// JSON with a final newline, in a file its owner alone reads.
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
// another schema or with a malformed owner.
func Read(directory string) (*Deployment, error) {
	var d Deployment
	if err := ReadJSON(filepath.Join(directory, File), &d); err != nil {
		return nil, err
	}
	if d.Schema != Schema {
		return nil, fmt.Errorf("%w: schema %d, want %d", ErrJournal, d.Schema, Schema)
	}
	if err := CheckOwner(d.Owner); err != nil {
		return nil, err
	}
	return &d, nil
}

// Write writes d as the journal of the suite run in directory.
func Write(directory string, d *Deployment) error {
	if err := CheckOwner(d.Owner); err != nil {
		return err
	}
	d.ExpiresAt = d.ExpiresAt.UTC().Truncate(time.Second)
	return WriteJSON(filepath.Join(directory, File), d)
}

// Claim writes a complete initial receipt without replacing another run's receipt.
func Claim(directory string, d Deployment) error {
	if err := CheckOwner(d.Owner); err != nil {
		return err
	}
	d.ExpiresAt = d.ExpiresAt.UTC().Truncate(time.Second)
	raw, err := evidence.MarshalJSON(d)
	if err != nil {
		return fmt.Errorf("encode the run receipt: %w", err)
	}
	f, err := os.CreateTemp(directory, ".receipt-*")
	if err != nil {
		return fmt.Errorf("prepare the run receipt: %w", err)
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, writeErr := f.Write(raw)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return fmt.Errorf("write the run receipt: %w", err)
	}
	if err := os.Link(f.Name(), filepath.Join(directory, File)); err != nil {
		return fmt.Errorf("claim the run receipt: %w", err)
	}
	return nil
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

// MarshalJSON writes an empty object or list for each section not yet set.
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

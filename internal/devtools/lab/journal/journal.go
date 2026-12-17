package journal

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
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

// File is the deployment journal's name in a run's directory.
const File = "deployment.json"

// Schema is the journal schema this package reads and writes.
const Schema = 2

// KindManagedCloudPlatform marks the journal of a run that provisions the
// managed cloud platform's test infrastructure;
// a local platform's journal has no kind.
const KindManagedCloudPlatform = "managed-cloud-platform"

// OwnerLabel is the label, or the annotation, that names a resource's owner
// on Docker, Kubernetes and every cloud but Google Cloud.
const OwnerLabel = "io.infraweave.lab.owner"

// CapabilityProfileLabel is the label, or the annotation, that names the
// platform capability profile of the run that created a resource.
const CapabilityProfileLabel = "io.infraweave.lab.capability-profile"

// HostingEnvironmentLabel is the label that names the platform hosting
// environment a managed cloud platform deployment runs in.
const HostingEnvironmentLabel = "io.infraweave.lab.hosting-environment"

// WorkflowRunLabel is the label that names the GitHub Actions workflow run
// that created a resource, or "local" outside one; the reaper reads it to
// tell a live run's resources from an abandoned run's.
const WorkflowRunLabel = "io.infraweave.lab.workflow-run"

// ExpiresAtLabel is the tag or label that carries a resource's expiry, an
// RFC 3339 timestamp in UTC.
const ExpiresAtLabel = "io.infraweave.lab.expires-at"

// ManagedByLabel is the label that marks a resource as created by
// infraweave-lab's Terraform roots.
const ManagedByLabel = "io.infraweave.lab.managed-by"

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

// ShortID is the first 10 hexadecimal digits of the SHA-256 of owner: short
// enough for a DNS label or a cluster name beside a prefix, and the same
// on every machine that knows the owner.
func ShortID(owner string) string {
	sum := sha256.Sum256([]byte(owner))
	return hex.EncodeToString(sum[:])[:10]
}

// CheckOwner returns ErrOwner unless owner matches the owner pattern, so a
// cleanup filter can never select another invocation's resources.
func CheckOwner(owner string) error {
	if !ownerPattern.MatchString(owner) {
		return fmt.Errorf("%w %q", ErrOwner, owner)
	}
	return nil
}

// Deployment is deployment.json: who owns a run's resources and, for
// a managed-cloud-platform run, each cloud's stages and inventory, in the order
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
	// WorkflowRun is the GitHub Actions run ID the deployment was made in, or
	// "local"; see WorkflowRun.
	WorkflowRun string `json:"workflowRun,omitempty"`
	Terraform   string `json:"terraform"`
	// DefinitionSHA256 is the digest of the definition file the run deployed
	// from.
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
	// Resumed marks a journal a fresh process rebuilt from the run-state
	// store rather than the run that wrote it. It is set only in memory
	// and in the local copy: Mirror never sends it, so the store keeps
	// the provisioning run's journal.
	Resumed bool `json:"resumed,omitempty"`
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
	// Hosting is the worker installation the cloud's worker pool
	// deployment reported: its namespace and pool names.
	Hosting json.RawMessage `json:"hosting,omitempty"`
	// Sources is the hosting cloud's run-sources stage's output: the
	// run's sources repository in the test GitHub organization; and
	// SourcesInventory is that stage's inventory.
	Sources          json.RawMessage   `json:"sources,omitempty"`
	SourcesInventory []json.RawMessage `json:"sourcesInventory,omitempty"`
	// RelyingParties is a run-deploys-into cloud's credential federation
	// stage's relying_parties output, RelyingPartiesInventory that
	// stage's inventory; Federation, on the hosting cloud's entry, the
	// manifest's federation section: identifiers a grant step needs and
	// never a secret.
	RelyingParties          json.RawMessage   `json:"relyingParties,omitempty"`
	RelyingPartiesInventory []json.RawMessage `json:"relyingPartiesInventory,omitempty"`
	Federation              json.RawMessage   `json:"federation,omitempty"`
}

// Redactor redacts the account identifiers of every cloud of d.
func (d *Deployment) Redactor() *evidence.Redactor {
	r := &evidence.Redactor{}
	for _, c := range d.Clouds {
		r.Identifiers(c.Identifiers)
	}
	return r
}

// Ownership is what every owned resource of a managed cloud platform
// deployment carries: the Terraform roots' ownership variable. It names the
// hosting environment, never a capability profile: one deployment serves
// every profile of its hosting environment.
type Ownership struct {
	Owner              string            `json:"owner"`
	HostingEnvironment string            `json:"hosting_environment"` //nolint:tagliatelle // the Terraform roots' ownership variable
	ExpiresAt          string            `json:"expires_at"`          //nolint:tagliatelle // the Terraform roots' ownership variable
	Labels             map[string]string `json:"labels"`
}

// Ownership returns the ownership the stages of d pass to their roots.
func (d *Deployment) Ownership() Ownership {
	run := d.WorkflowRun
	if run == "" {
		run = localRun
	}
	return Ownership{
		Owner: d.Owner, HostingEnvironment: d.HostingEnvironment, ExpiresAt: d.ExpiresAt.UTC().Format(time.RFC3339),
		Labels: map[string]string{
			OwnerLabel: d.Owner, HostingEnvironmentLabel: d.HostingEnvironment, ManagedByLabel: "terraform", WorkflowRunLabel: run,
		},
	}
}

// localRun is the workflow-run label's value outside a GitHub Actions job.
const localRun = "local"

var runIDPattern = regexp.MustCompile(`^[0-9]+$`)

// WorkflowRun returns GITHUB_RUN_ID when it is all digits, so the label is a
// valid value on every cloud, and "local" otherwise.
func WorkflowRun(getenv func(string) string) string {
	if id := getenv("GITHUB_RUN_ID"); runIDPattern.MatchString(id) {
		return id
	}
	return localRun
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
	f, err := os.Open(path) //nolint:gosec // infraweave-lab reads its own run directory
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

// Read returns the journal of the run in directory, refusing one of
// another schema, with a malformed owner or without a hosting environment.
func Read(directory string) (*Deployment, error) {
	var d Deployment
	if err := ReadJSON(filepath.Join(directory, File), &d); err != nil {
		return nil, err
	}
	return validate(&d)
}

// Decode returns the journal raw holds, refusing what Read refuses.
func Decode(raw []byte) (*Deployment, error) {
	var d Deployment
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrJournal, err)
	}
	return validate(&d)
}

// validate refuses a journal of another schema, with a malformed owner or
// without a hosting environment.
func validate(d *Deployment) (*Deployment, error) {
	if d.Schema != Schema {
		return nil, fmt.Errorf("%w: schema %d, want %d", ErrJournal, d.Schema, Schema)
	}
	if err := check(d); err != nil {
		return nil, err
	}
	return d, nil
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

// Write writes d as the journal of the run in directory, refusing
// what Read refuses but the schema. It replaces the journal in one rename,
// so a run killed while it writes leaves the previous journal whole and a
// cleanup can still read every stage that journal names.
func Write(directory string, d *Deployment) error {
	raw, err := encode(d)
	if err != nil {
		return err
	}
	return replace(filepath.Join(directory, File), raw)
}

// encode checks d as Write does and returns the bytes Write writes.
func encode(d *Deployment) ([]byte, error) {
	if err := check(d); err != nil {
		return nil, err
	}
	d.ExpiresAt = d.ExpiresAt.UTC().Truncate(time.Second)
	raw, err := evidence.MarshalJSON(d)
	if err != nil {
		return nil, fmt.Errorf("write the journal: %w", err)
	}
	return raw, nil
}

// mirrored is the copy of d a Mirror receives: d without Resumed.
func mirrored(d *Deployment) ([]byte, error) {
	c := *d
	c.Resumed = false
	return encode(&c)
}

// replace writes data beside path, readable by its owner alone, and renames
// it over path.
func replace(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	_, err = tmp.Write(data)
	if serr := tmp.Sync(); err == nil {
		err = serr
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("journal: %w", err)
	}
	return nil
}

// ErrUnknownCloud is returned for a cloud the journal has no entry for.
var ErrUnknownCloud = errors.New("the journal has no such cloud")

// Journal is a managed-cloud-platform run's journal while it runs: the stages of
// every cloud update it under one lock and each update is written at once,
// so a cleanup after an interruption reads every stage applied so far.
type Journal struct {
	mu        sync.Mutex
	directory string
	value     *Deployment
	mirror    func([]byte) error
}

// Mirror sends the journal, without Resumed, to put now and after every
// later write, under the journal's lock, so the copies arrive in the
// order they were written. A write whose mirror fails returns put's
// error with the local journal already written: the run then stops while
// its own directory still records every stage.
func (j *Journal) Mirror(put func(data []byte) error) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.mirror = put
	return j.send()
}

// send mirrors the journal; the caller holds the lock.
func (j *Journal) send() error {
	if j.mirror == nil {
		return nil
	}
	raw, err := mirrored(j.value)
	if err != nil {
		return err
	}
	if err := j.mirror(raw); err != nil {
		return fmt.Errorf("mirror the journal: %w", err)
	}
	return nil
}

// Create writes d as the journal of the run in directory and returns
// it for updates.
func Create(directory string, d *Deployment) (*Journal, error) {
	if err := Write(directory, d); err != nil {
		return nil, err
	}
	return &Journal{directory: directory, value: d}, nil
}

// Open returns the journal in directory, refusing what Read refuses, for
// updates, such as a teardown's record of what it removed.
func Open(directory string) (*Journal, error) {
	d, err := Read(directory)
	if err != nil {
		return nil, err
	}
	return &Journal{directory: directory, value: d}, nil
}

// Value is a copy of the journal as it stands, for reading.
func (j *Journal) Value() *Deployment {
	j.mu.Lock()
	defer j.mu.Unlock()
	raw, _ := json.Marshal(j.value) //nolint:errchkjson // a journal Write accepted always encodes
	var d Deployment
	_ = json.Unmarshal(raw, &d)
	return &d
}

// Owner is the owner of the run the journal records; it never changes.
func (j *Journal) Owner() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.value.Owner
}

// HostingEnvironment is the hosting environment of the run the journal
// records; it never changes.
func (j *Journal) HostingEnvironment() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.value.HostingEnvironment
}

// Ownership is the ownership the run's stages pass to their roots.
func (j *Journal) Ownership() Ownership {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.value.Ownership()
}

// RecordIssuer sets the journal's Issuer, applies change to cloud's entry
// and writes both at once, so the issuer a deployment trusts and the
// stage that runs it are never journalled apart.
func (j *Journal) RecordIssuer(cloud, issuer string, change func(*Cloud)) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	entry, ok := j.value.Clouds[cloud]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownCloud, cloud)
	}
	j.value.Issuer = issuer
	change(entry)
	if err := Write(j.directory, j.value); err != nil {
		return err
	}
	return j.send()
}

// Record applies change to cloud's entry, writes the journal and sends it
// to the mirror, if one is set.
func (j *Journal) Record(cloud string, change func(*Cloud)) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	entry, ok := j.value.Clouds[cloud]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownCloud, cloud)
	}
	change(entry)
	if err := Write(j.directory, j.value); err != nil {
		return err
	}
	return j.send()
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

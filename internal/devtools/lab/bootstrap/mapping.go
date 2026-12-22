package bootstrap

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// MappingFile is the mapping's path, relative to the repository.
const MappingFile = "test/terraform/cloud/bootstrap.yaml"

// RootsDirectory holds the one-time roots, each at <name> below it.
const RootsDirectory = "test/terraform/cloud"

// ErrMapping is returned for a mapping that does not decode or does not
// hold together.
var ErrMapping = errors.New("bootstrap mapping")

// Mapping is bootstrap.yaml: the state bucket every one-time root's
// backend names, the repository-level secrets, and each root's backend
// key, prerequisites and secrets.
type Mapping struct {
	State      State      `yaml:"state"`
	Repository Repository `yaml:"repository"`
	Roots      []Root     `yaml:"roots"`
}

// Repository is the repository's own secrets, which every job reads,
// whatever environment it waits on, that no root writes.
type Repository struct {
	// Manual names the repository secrets a maintainer writes by hand;
	// check checks them and bootstrap never writes them.
	Manual []string `yaml:"manual"`
}

// repositoryScope keys a repository secret where an environment's name
// keys an environment secret; no environment can be named with a slash
// inside a key, so the two never collide.
const repositoryScope = "repository"

// State is the state bucket and how the backends reach it.
type State struct {
	// Bucket is the state bucket's default name, which bootstrap's
	// state-bucket setting replaces and every backend is initialized with.
	// Region is the bucket's, as every backend block names it.
	Bucket string `yaml:"bucket"`
	Region string `yaml:"region"`
	// Profile is the AWS profile every backend block signs in with.
	Profile string `yaml:"profile"`
	// Operator is the IAM user that Profile must resolve to.
	Operator string `yaml:"operator"`
}

// Root is one one-time root.
type Root struct {
	// Name is the root's directory below RootsDirectory: <root>/<cloud>.
	Name string `yaml:"name"`
	// Key is the state object's key in the bucket.
	Key string `yaml:"key"`
	// Requires names the roots whose state must exist first.
	Requires []string `yaml:"requires"`
	// Environment is the GitHub environment Secrets and Manual belong to.
	Environment string `yaml:"environment"`
	// Repository sets Secrets and Manual as the repository's own secrets,
	// for a root whose credentials a job of no environment reads.
	Repository bool `yaml:"repository"`
	// Secrets maps each secret bootstrap writes to the output it comes
	// from: an output's name, then a key path into its object, such as
	// roles.writer.
	Secrets map[string]string `yaml:"secrets"`
	// Manual names the environment's secrets a maintainer writes by hand;
	// check checks them and bootstrap never writes them.
	Manual []string `yaml:"manual"`
}

// SecretNames are the secrets bootstrap writes, sorted.
func (r Root) SecretNames() []string {
	names := make([]string, 0, len(r.Secrets))
	for name := range r.Secrets {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Expected are every secret the root's environment, or the repository,
// must hold: the written and the manual ones, sorted.
func (r Root) Expected() []string {
	names := append(r.SecretNames(), r.Manual...)
	slices.Sort(names)
	return names
}

var (
	rootName   = regexp.MustCompile(`^[a-z][a-z-]*/(aws|azure|gcp)$`)
	secretName = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	outputPath = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_-]*)*$`)
	// bucketName is an S3 general purpose bucket name. The bucket reaches
	// init as a -backend-config value, so nothing else may pass.
	bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
)

// ReadMapping decodes the mapping at path.
func ReadMapping(path string) (*Mapping, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the repository's own mapping
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMapping, err)
	}
	return DecodeMapping(raw)
}

// DecodeMapping decodes raw strictly, refusing a key that names nothing,
// and checks that the mapping holds together.
func DecodeMapping(raw []byte) (*Mapping, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var m Mapping
	if err := dec.Decode(&m); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: %w", ErrMapping, err)
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

func (m *Mapping) validate() error {
	for field, v := range map[string]string{
		"state.bucket": m.State.Bucket, "state.region": m.State.Region,
		"state.profile": m.State.Profile, "state.operator": m.State.Operator,
	} {
		if v == "" {
			return fmt.Errorf("%w: %s is empty", ErrMapping, field)
		}
	}
	if !bucketName.MatchString(m.State.Bucket) {
		return fmt.Errorf("%w: state.bucket %q is not an S3 bucket name", ErrMapping, m.State.Bucket)
	}
	if len(m.Roots) == 0 {
		return fmt.Errorf("%w: no roots", ErrMapping)
	}
	written, err := m.repositoryOwners()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, r := range m.Roots {
		if !rootName.MatchString(r.Name) {
			return fmt.Errorf("%w: root %q is not <root>/<aws|azure|gcp>", ErrMapping, r.Name)
		}
		if seen[r.Name] {
			return fmt.Errorf("%w: root %s is listed twice", ErrMapping, r.Name)
		}
		seen[r.Name] = true
		if r.Key == "" {
			return fmt.Errorf("%w: root %s has no key", ErrMapping, r.Name)
		}
		for _, req := range r.Requires {
			if !seen[req] {
				return fmt.Errorf("%w: root %s requires %s, which no root before it is", ErrMapping, r.Name, req)
			}
		}
		if err := r.validateScope(); err != nil {
			return err
		}
		for _, name := range r.Expected() {
			if !secretName.MatchString(name) {
				return fmt.Errorf("%w: root %s: %q is not a secret name", ErrMapping, r.Name, name)
			}
			if r.Repository {
				continue
			}
			// An environment secret of a repository secret's name wins
			// over it in that environment's jobs.
			if _, ok := written[repositoryScope+"/"+name]; ok {
				return fmt.Errorf("%w: root %s: %s is a repository secret, which an environment copy would shadow", ErrMapping, r.Name, name)
			}
			key := r.Environment + "/" + name
			if other, ok := written[key]; ok {
				return fmt.Errorf("%w: root %s: %s is %s's too", ErrMapping, r.Name, key, other)
			}
			written[key] = r.Name
		}
		for name, path := range r.Secrets {
			if !outputPath.MatchString(path) {
				return fmt.Errorf("%w: root %s: %s's output %q is not output[.key...]", ErrMapping, r.Name, name, path)
			}
		}
	}
	return nil
}

// repositoryOwners maps each repository secret, keyed under
// repositoryScope, to repository.manual or the root that lists it, so
// every repository secret is known before any environment's is checked
// against them, whichever order the roots come in.
func (m *Mapping) repositoryOwners() (map[string]string, error) {
	owners := map[string]string{}
	for _, name := range m.Repository.Manual {
		if !secretName.MatchString(name) {
			return nil, fmt.Errorf("%w: repository: %q is not a secret name", ErrMapping, name)
		}
		key := repositoryScope + "/" + name
		if _, ok := owners[key]; ok {
			return nil, fmt.Errorf("%w: repository: %s is listed twice", ErrMapping, name)
		}
		owners[key] = "repository.manual"
	}
	for _, r := range m.Roots {
		if !r.Repository || r.Environment != "" {
			continue
		}
		for _, name := range r.Expected() {
			key := repositoryScope + "/" + name
			if other, ok := owners[key]; ok {
				return nil, fmt.Errorf("%w: root %s: %s is %s's too", ErrMapping, r.Name, key, other)
			}
			owners[key] = r.Name
		}
	}
	return owners, nil
}

// validateScope refuses a root that names both an environment and the
// repository, secrets without either, or either without secrets.
func (r Root) validateScope() error {
	if r.Environment != "" && r.Repository {
		return fmt.Errorf("%w: root %s names both an environment and the repository", ErrMapping, r.Name)
	}
	hasSecrets, scoped := len(r.Secrets) > 0 || len(r.Manual) > 0, r.Environment != "" || r.Repository
	if hasSecrets && !scoped {
		return fmt.Errorf("%w: root %s has secrets without an environment or the repository", ErrMapping, r.Name)
	}
	if scoped && !hasSecrets {
		return fmt.Errorf("%w: root %s has an environment or the repository without secrets", ErrMapping, r.Name)
	}
	return nil
}

// Lookup returns the root named name.
func (m *Mapping) Lookup(name string) (Root, error) {
	names := make([]string, 0, len(m.Roots))
	for _, r := range m.Roots {
		if r.Name == name {
			return r, nil
		}
		names = append(names, r.Name)
	}
	return Root{}, fmt.Errorf("%w: no root %q; the roots are %s", ErrMapping, name, strings.Join(names, ", "))
}

// RepositorySecrets are every secret the repository itself must hold:
// the repository's manual ones and those of every repository root,
// sorted.
func (m *Mapping) RepositorySecrets() []string {
	names := slices.Clone(m.Repository.Manual)
	for _, r := range m.Roots {
		if r.Repository {
			names = append(names, r.Expected()...)
		}
	}
	slices.Sort(names)
	return names
}

// Environments are the roots that write environment secrets, grouped by
// environment, in the order the mapping first names each environment.
func (m *Mapping) Environments() ([]string, map[string][]Root) {
	var order []string
	roots := map[string][]Root{}
	for _, r := range m.Roots {
		if r.Environment == "" {
			continue
		}
		if _, ok := roots[r.Environment]; !ok {
			order = append(order, r.Environment)
		}
		roots[r.Environment] = append(roots[r.Environment], r)
	}
	return order, roots
}

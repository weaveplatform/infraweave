package suite

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// Target is what a suite's scenarios run against.
type Target string

const (
	// TargetProcess runs infraweave as subprocesses of the acceptance
	// harness, built from the checkout.
	TargetProcess Target = "process"
	// TargetDeployed runs the @target:deployed features against a platform
	// the suite deploys.
	TargetDeployed Target = "deployed"
)

// Kind is what a suite runs.
type Kind string

// KindFeatures runs godog features through the acceptance harness.
const KindFeatures Kind = ""

// Kinds are the suite kinds a suite file may name.
var Kinds = []Kind{KindFeatures}

// Clouds are the managed clouds a suite may select, in the order the lab
// provisions them.
var Clouds = []string{"aws", "azure", "google"}

// Suite is one file of test/lab/suites: what infraweave-lab run <name> runs.
type Suite struct {
	// Name is the file's base name without .yaml.
	Name string `yaml:"-"`
	// Kind is what the suite runs. Empty, the only kind today, runs godog
	// features through the acceptance harness; another kind is refused until
	// a ticket defines it, so strict decoding never admits one silently.
	Kind   Kind   `yaml:"kind,omitempty"`
	Target Target `yaml:"target"`
	// Partition is the partition whose scenarios the suite runs; empty runs
	// every scenario outside the labs.
	Partition string `yaml:"partition,omitempty"`
	// Tags is a Cucumber tag expression that narrows the partition.
	Tags string `yaml:"tags,omitempty"`
	// Features is the feature directory or file, relative to test/acceptance.
	Features string `yaml:"features"`
	// Clouds, Platform and Bounds are set together, by a managed cloud
	// suite only.
	Clouds []string `yaml:"clouds,omitempty"`
	// Platform is the cloud whose platform every cloud's pools register
	// with; a suite of one cloud may leave it to PlatformCloud.
	Platform string  `yaml:"platform,omitempty"`
	Bounds   *Bounds `yaml:"bounds,omitempty"`
	// Optional names the providers whose missing prerequisites skip their
	// run, reported as skipped; every other provider is required.
	Optional []string `yaml:"optional,omitempty"`
	// Digest is the SHA-256 of the file, which a deployment journal records.
	Digest string `yaml:"-"`
}

// Bounds are the resource, cost and time limits of a managed cloud suite.
type Bounds struct {
	Parallelism      int `yaml:"parallelism"`
	TTLMinutes       int `yaml:"ttlMinutes"`
	VCPUs            int `yaml:"vcpus"`
	PoolCapacity     int `yaml:"poolCapacity"`
	ProvisionSeconds int `yaml:"provisionSeconds"`
	ReadinessSeconds int `yaml:"readinessSeconds"`
	CleanupSeconds   int `yaml:"cleanupSeconds"`
}

// Limit is the inclusive range a suite file may request for one bound.
type Limit struct {
	Bound    string
	Low      int
	High     int
	selected func(*Bounds) int
}

// Limits cap what a reviewer approves before billable provisioning; each
// range matches test/terraform/lab/cloudlab.py's BOUND_LIMITS.
var Limits = []Limit{
	{"parallelism", 1, 3, func(b *Bounds) int { return b.Parallelism }},
	{"ttlMinutes", 30, 720, func(b *Bounds) int { return b.TTLMinutes }},
	{"vcpus", 2, 64, func(b *Bounds) int { return b.VCPUs }},
	{"poolCapacity", 1, 4, func(b *Bounds) int { return b.PoolCapacity }},
	{"provisionSeconds", 60, 5400, func(b *Bounds) int { return b.ProvisionSeconds }},
	{"readinessSeconds", 5, 1800, func(b *Bounds) int { return b.ReadinessSeconds }},
	{"cleanupSeconds", 60, 5400, func(b *Bounds) int { return b.CleanupSeconds }},
}

// ErrInvalidSuite is returned for a suite file that breaks its schema.
var ErrInvalidSuite = errors.New("invalid suite")

var (
	suiteName    = regexp.MustCompile(`^[a-z0-9-]+$`)
	providerName = regexp.MustCompile(`^[a-z0-9]+$`)
)

// PlatformCloud is the cloud that hosts the platform: Platform, or the only
// cloud of a suite of one. It is empty for a suite without clouds.
func (s Suite) PlatformCloud() string {
	if s.Platform == "" && len(s.Clouds) == 1 {
		return s.Clouds[0]
	}
	return s.Platform
}

// decodeStrict decodes the single YAML document in raw into out, refusing
// unknown keys, an empty file and a second document.
func decodeStrict(raw []byte, out any) error {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("%w: the file is empty", ErrInvalidSuite)
		}
		return fmt.Errorf("%w: %w", ErrInvalidSuite, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: the file holds more than one document", ErrInvalidSuite)
	}
	return nil
}

// parseSuite decodes and validates the suite file name.yaml holding raw.
// partitions are the partition names a suite may run.
func parseSuite(name string, raw []byte, partitions []string) (Suite, error) {
	var s Suite
	if !suiteName.MatchString(name) {
		return s, fmt.Errorf("%w: name %q is not lowercase letters, digits and dashes", ErrInvalidSuite, name)
	}
	if err := decodeStrict(raw, &s); err != nil {
		return s, fmt.Errorf("%s: %w", name, err)
	}
	s.Name = name
	sum := sha256.Sum256(raw)
	s.Digest = hex.EncodeToString(sum[:])
	if err := s.validate(partitions); err != nil {
		return s, fmt.Errorf("%s: %w", name, err)
	}
	return s, nil
}

func (s Suite) validate(partitions []string) error {
	if !slices.Contains(Kinds, s.Kind) {
		return fmt.Errorf("%w: kind %q is not a suite kind", ErrInvalidSuite, s.Kind)
	}
	if s.Target != TargetProcess && s.Target != TargetDeployed {
		return fmt.Errorf("%w: target %q is neither %s nor %s", ErrInvalidSuite, s.Target, TargetProcess, TargetDeployed)
	}
	if s.Partition != "" && !slices.Contains(partitions, s.Partition) {
		return fmt.Errorf("%w: partition %q is not in partitions.yaml", ErrInvalidSuite, s.Partition)
	}
	clean := path.Clean(s.Features)
	if clean != s.Features || clean != "features" && !strings.HasPrefix(clean, "features/") {
		return fmt.Errorf("%w: features %q is not a clean path under features", ErrInvalidSuite, s.Features)
	}
	if err := distinct("optional provider", s.Optional, providerName); err != nil {
		return err
	}
	return s.validateClouds()
}

// validateClouds holds a managed cloud suite to cloudlab.py's definition
// rules: distinct known clouds, every bound within its limit, no more
// parallelism than clouds, and a platform cloud among them.
func (s Suite) validateClouds() error {
	if len(s.Clouds) == 0 {
		if s.Bounds != nil || s.Platform != "" {
			return fmt.Errorf("%w: bounds and platform belong to a suite with clouds", ErrInvalidSuite)
		}
		return nil
	}
	if err := distinct("cloud", s.Clouds, nil); err != nil {
		return err
	}
	for _, c := range s.Clouds {
		if !slices.Contains(Clouds, c) {
			return fmt.Errorf("%w: cloud %q is not one of %s", ErrInvalidSuite, c, strings.Join(Clouds, ", "))
		}
	}
	if s.Bounds == nil {
		return fmt.Errorf("%w: a suite with clouds declares every resource, cost and time bound", ErrInvalidSuite)
	}
	for _, l := range Limits {
		if v := l.selected(s.Bounds); v < l.Low || v > l.High {
			return fmt.Errorf("%w: bound %s is %d, outside %d..%d", ErrInvalidSuite, l.Bound, v, l.Low, l.High)
		}
	}
	if s.Bounds.Parallelism > len(s.Clouds) {
		return fmt.Errorf("%w: parallelism exceeds the suite's clouds", ErrInvalidSuite)
	}
	if !slices.Contains(s.Clouds, s.PlatformCloud()) {
		return fmt.Errorf("%w: the platform must be one of the suite's clouds", ErrInvalidSuite)
	}
	return nil
}

// distinct reports the first empty, repeated or malformed entry of values.
func distinct(what string, values []string, pattern *regexp.Regexp) error {
	for i, v := range values {
		if pattern != nil && !pattern.MatchString(v) {
			return fmt.Errorf("%w: %s %q is not lowercase letters and digits", ErrInvalidSuite, what, v)
		}
		if slices.Contains(values[:i], v) {
			return fmt.Errorf("%w: %s %q is listed twice", ErrInvalidSuite, what, v)
		}
	}
	return nil
}

package capabilityprofile

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Partition is one job of the acceptance split, a pull request's CI job,
// which make accept PARALLEL_JOB_PARTITION= names, or a reserved group a
// capability profile runs.
type Partition struct {
	Name string `yaml:"name"`
	// Tags select the partition; dependency tags also provision its services.
	Tags []string `yaml:"tags"`
}

// Partitions is partitions.yaml: every partition in placement order and the
// tags that place no scenario.
type Partitions struct {
	// Labs are the partitions outside the pull request's required jobs. A
	// lab's scenario is placed there before any pull request partition sees
	// it, and every pull request partition, and a run of none, excludes it.
	Labs []Partition `yaml:"labs"`
	// PullRequest are the pull request's CI jobs, in placement order.
	PullRequest []Partition `yaml:"pullRequest"`
	// Fallback is the pull request partition that takes every scenario no
	// partition lists.
	Fallback string `yaml:"fallback"`
	Exempt   struct {
		Prefixes []string `yaml:"prefixes"`
		Tags     []string `yaml:"tags"`
	} `yaml:"exempt"`
}

// ErrUnlistedTag is returned for a scenario tag no partition lists.
var ErrUnlistedTag = errors.New("no partition lists the tag")

// Placing is every partition in the order Place tries them: the labs, then
// the pull request's.
func (p *Partitions) Placing() []Partition {
	return append(slices.Clone(p.Labs), p.PullRequest...)
}

// Names are the names of every partition, in placement order.
func (p *Partitions) Names() []string {
	names := make([]string, 0, len(p.Labs)+len(p.PullRequest))
	for _, q := range p.Placing() {
		names = append(names, q.Name)
	}
	return names
}

// IsExempt reports whether tag places no scenario in a partition.
func (p *Partitions) IsExempt(tag string) bool {
	return slices.Contains(p.Exempt.Tags, tag) || slices.ContainsFunc(p.Exempt.Prefixes, func(prefix string) bool {
		return strings.HasPrefix(tag, prefix)
	})
}

// Place returns the partition a scenario with tags runs in, or
// ErrUnlistedTag naming the first tag no partition lists.
func (p *Partitions) Place(tags []string) (string, error) {
	placing := p.Placing()
	for _, t := range tags {
		if !p.IsExempt(t) && !slices.ContainsFunc(placing, func(q Partition) bool {
			return slices.Contains(q.Tags, t)
		}) {
			return "", fmt.Errorf("%w: %s", ErrUnlistedTag, t)
		}
	}
	for _, q := range placing {
		if slices.ContainsFunc(tags, func(t string) bool { return slices.Contains(q.Tags, t) }) {
			return q.Name, nil
		}
	}
	return p.Fallback, nil
}

// validate holds partitions.yaml to one partition per name, each selected
// by at least one tag that no other partition lists, and a fallback among
// the pull request's.
func (p *Partitions) validate() error {
	if len(p.PullRequest) == 0 {
		return fmt.Errorf("%w: partitions.yaml lists no pull request partition", ErrInvalidDefinition)
	}
	seen := map[string]string{}
	var names []string
	for _, q := range p.Placing() {
		if !definitionName.MatchString(q.Name) || slices.Contains(names, q.Name) {
			return fmt.Errorf("%w: partition name %q is malformed or repeated", ErrInvalidDefinition, q.Name)
		}
		names = append(names, q.Name)
		if len(q.Tags) == 0 {
			return fmt.Errorf("%w: partition %s lists no tag", ErrInvalidDefinition, q.Name)
		}
		for _, t := range q.Tags {
			if owner, ok := seen[t]; ok || !strings.HasPrefix(t, "@") || p.IsExempt(t) {
				return fmt.Errorf("%w: tag %q of partition %s is malformed, exempt or listed by %q too", ErrInvalidDefinition, t, q.Name, owner)
			}
			seen[t] = q.Name
		}
	}
	if !slices.ContainsFunc(p.PullRequest, func(q Partition) bool { return q.Name == p.Fallback }) {
		return fmt.Errorf("%w: fallback %q is no pull request partition", ErrInvalidDefinition, p.Fallback)
	}
	return nil
}

package capabilityprofile

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// PlacementGroup is one group of gherkin-placement.yaml: a capability
// profile's placement tag group, named after the capability profile that
// runs it, or a parallel job partition, one of the pull request's CI jobs,
// which make accept PARALLEL_JOB_PARTITION= names.
type PlacementGroup struct {
	Name string `yaml:"name"`
	// Tags select the group; dependency tags also provision its services.
	Tags []string `yaml:"tags"`
}

// Placement is gherkin-placement.yaml: every placement group in placement
// order and the tags that place no gherkin feature scenario.
type Placement struct {
	// CapabilityProfileTags are the groups outside the pull request's
	// required jobs, each named after the capability profile that runs it. A
	// group's scenario is placed there before any parallel job partition sees
	// it, and every parallel job partition, and a run of none, excludes it.
	CapabilityProfileTags []PlacementGroup `yaml:"capabilityProfileTags"`
	// ParallelJobPartitions are the pull request's CI jobs, in placement
	// order.
	ParallelJobPartitions []PlacementGroup `yaml:"parallelJobPartitions"`
	// FallbackParallelJobPartition is the parallel job partition that takes
	// every scenario no group lists.
	FallbackParallelJobPartition string `yaml:"fallbackParallelJobPartition"`
	NonPlacingTags               struct {
		Prefixes []string `yaml:"prefixes"`
		Tags     []string `yaml:"tags"`
	} `yaml:"nonPlacingTags"`
}

// ErrUnlistedTag is returned for a scenario tag no placement group lists.
var ErrUnlistedTag = errors.New("no placement group lists the tag")

// Placing is every placement group in the order Place tries them: the
// capability profiles' tag groups, then the parallel job partitions.
func (p *Placement) Placing() []PlacementGroup {
	return append(slices.Clone(p.CapabilityProfileTags), p.ParallelJobPartitions...)
}

// Names are the names of every placement group, in placement order.
func (p *Placement) Names() []string {
	names := make([]string, 0, len(p.CapabilityProfileTags)+len(p.ParallelJobPartitions))
	for _, q := range p.Placing() {
		names = append(names, q.Name)
	}
	return names
}

// IsNonPlacing reports whether tag places no scenario in a placement group.
func (p *Placement) IsNonPlacing(tag string) bool {
	return slices.Contains(p.NonPlacingTags.Tags, tag) || slices.ContainsFunc(p.NonPlacingTags.Prefixes, func(prefix string) bool {
		return strings.HasPrefix(tag, prefix)
	})
}

// Place returns the placement group a scenario with tags runs in, or
// ErrUnlistedTag naming the first tag no group lists.
func (p *Placement) Place(tags []string) (string, error) {
	placing := p.Placing()
	for _, t := range tags {
		if !p.IsNonPlacing(t) && !slices.ContainsFunc(placing, func(q PlacementGroup) bool {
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
	return p.FallbackParallelJobPartition, nil
}

// validate holds gherkin-placement.yaml to one group per name, each
// selected by at least one tag that no other group lists, and a fallback
// among the parallel job partitions.
func (p *Placement) validate() error {
	if len(p.ParallelJobPartitions) == 0 {
		return fmt.Errorf("%w: %s lists no parallel job partition", ErrInvalidDefinition, PlacementFile)
	}
	seen := map[string]string{}
	var names []string
	for _, q := range p.Placing() {
		if !definitionName.MatchString(q.Name) || slices.Contains(names, q.Name) {
			return fmt.Errorf("%w: placement group name %q is malformed or repeated", ErrInvalidDefinition, q.Name)
		}
		names = append(names, q.Name)
		if len(q.Tags) == 0 {
			return fmt.Errorf("%w: placement group %s lists no tag", ErrInvalidDefinition, q.Name)
		}
		for _, t := range q.Tags {
			if owner, ok := seen[t]; ok || !strings.HasPrefix(t, "@") || p.IsNonPlacing(t) {
				return fmt.Errorf("%w: tag %q of placement group %s is malformed, non-placing or listed by %q too", ErrInvalidDefinition, t, q.Name, owner)
			}
			seen[t] = q.Name
		}
	}
	if !slices.ContainsFunc(p.ParallelJobPartitions, func(q PlacementGroup) bool { return q.Name == p.FallbackParallelJobPartition }) {
		return fmt.Errorf("%w: fallbackParallelJobPartition %q is no parallel job partition", ErrInvalidDefinition, p.FallbackParallelJobPartition)
	}
	return nil
}

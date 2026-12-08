package harness

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// partitions are the acceptance partitions of
// test/lab/hosting-environments. The capability profile files are embedded
// and test/lab/capabilityprofile's tests decode every one, so a
// failure here is a broken build, and the run stops rather than placing
// scenarios by a guess.
//
// ref: decision 0016
func partitions() *capabilityprofile.Partitions {
	c, err := capabilityprofile.Load()
	if err != nil {
		panic(fmt.Sprintf("acceptance partitions: %v", err))
	}
	return c.Partitions()
}

// Exempt reports whether tag places no scenario in a partition.
func Exempt(tag string) bool { return partitions().IsExempt(tag) }

// ErrUnknownPartition is returned for a partition name the table lacks.
var ErrUnknownPartition = errors.New("unknown acceptance partition")

// ErrUnlistedTag is returned for a scenario tag no partition lists.
var ErrUnlistedTag = capabilityprofile.ErrUnlistedTag

// Place returns the partition a scenario with tags runs in, or
// ErrUnlistedTag naming the first tag no partition lists.
func Place(tags []string) (string, error) {
	name, err := partitions().Place(tags)
	if err != nil {
		return "", fmt.Errorf("place: %w", err)
	}
	return name, nil
}

// TagExpression is the godog tag expression that selects the scenarios Place
// puts in the partition called name; empty selects every scenario but the
// labs'.
func TagExpression(name string) (string, error) {
	all := partitions()
	var not []string
	for _, p := range all.Placing() {
		if p.Name == name {
			// A scenario of an earlier partition belongs there, so it is
			// excluded here; godog joins "," as or and "&&" as and.
			terms := slices.Clone(not)
			if name != all.Fallback {
				terms = append(terms, strings.Join(p.Tags, ","))
			}
			return And(terms...), nil
		}
		for _, t := range p.Tags {
			not = append(not, "~"+t)
		}
	}
	if name == "" {
		var labs []string
		for _, p := range all.Labs {
			for _, t := range p.Tags {
				labs = append(labs, "~"+t)
			}
		}
		return strings.Join(labs, " && "), nil
	}
	return "", fmt.Errorf("%w %q", ErrUnknownPartition, name)
}

// And joins the non-empty godog tag expressions exprs, each of which a
// scenario must match.
func And(exprs ...string) string {
	var clauses []string
	for _, expr := range exprs {
		if expr == "" {
			continue
		}
		terms := strings.Split(expr, ",")
		if len(clauses) == 0 {
			clauses = terms
			continue
		}
		var combined []string
		for _, clause := range clauses {
			for _, term := range terms {
				combined = append(combined, clause+" && "+term)
			}
		}
		clauses = combined
	}
	// Godog splits comma alternatives before evaluating their && terms;
	// distribute conjunctions so exclusions and focus tags apply to every arm.
	return strings.Join(clauses, ",")
}

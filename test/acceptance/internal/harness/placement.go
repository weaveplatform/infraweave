package harness

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// placement is the gherkin placement of
// test/lab/hosting-environments/gherkin-placement.yaml. The capability
// profile files are embedded and test/lab/capabilityprofile's tests decode
// every one, so a failure here is a broken build, and the run stops rather
// than placing scenarios by a guess.
//
// ref: decision 0016
func placement() *capabilityprofile.Placement {
	c, err := capabilityprofile.Load()
	if err != nil {
		panic(fmt.Sprintf("gherkin placement: %v", err))
	}
	return c.Placement()
}

// Exempt reports whether tag places no scenario in a placement group.
func Exempt(tag string) bool { return placement().IsNonPlacing(tag) }

// ErrUnknownPartition is returned for a placement group name
// gherkin-placement.yaml lacks.
var ErrUnknownPartition = errors.New("unknown gherkin placement group")

// ErrUnlistedTag is returned for a scenario tag no placement group lists.
var ErrUnlistedTag = capabilityprofile.ErrUnlistedTag

// Place returns the placement group a scenario with tags runs in, or
// ErrUnlistedTag naming the first tag no group lists.
func Place(tags []string) (string, error) {
	name, err := placement().Place(tags)
	if err != nil {
		return "", fmt.Errorf("place: %w", err)
	}
	return name, nil
}

// TagExpression is the godog tag expression that selects the scenarios Place
// puts in the placement group called name; empty selects every scenario no
// capability profile tag group takes.
func TagExpression(name string) (string, error) {
	all := placement()
	var not []string
	for _, p := range all.Placing() {
		if p.Name == name {
			// A scenario of an earlier group belongs there, so it is
			// excluded here; godog joins "," as or and "&&" as and.
			terms := slices.Clone(not)
			if name != all.FallbackParallelJobPartition {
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
		for _, p := range all.CapabilityProfileTags {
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

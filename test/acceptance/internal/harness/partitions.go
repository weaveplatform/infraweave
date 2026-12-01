package harness

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Partition is one job of the acceptance split, a pull request's CI job
// or a scheduled lab's, named by the suffix make accept PARTITION= takes.
//
// ref: decision 0016
type Partition struct {
	Name string
	// Tags select the partition; dependency tags also provision its services.
	Tags []string
}

// Labs are partitions outside the pull request's required jobs: scheduled
// VCS providers' repositories of test/terraform/vcs, the required local
// Kubernetes batch of test/terraform/lab, its managed cloud worker
// batches, which attach the test/terraform/platform/workers roots, and the
// optional SCIM compliance run, which needs scim2-cli installed.
// A lab's scenario is placed there before any partition of Partitions
// sees it, and every partition of Partitions, and a run of none, excludes
// it.
//
// ref: decision 0016
var Labs = []Partition{
	{Name: "vcs-lab", Tags: []string{"@vcs-lab"}},
	{Name: "kubernetes-lab", Tags: []string{"@kubernetes-lab"}},
	{Name: "managed-cloud-workers", Tags: []string{"@managed-cloud-workers"}},
	{Name: "scim-compliance", Tags: []string{"@scim-compliance"}},
}

// Partitions are the pull request's CI jobs, in the order a scenario is
// placed: the first partition that lists one of its tags takes it, so a
// tagged plan-artifact and native VCS scenarios precede other @terraform work,
// and @run-credentials scenarios, which hand runs OIDC federation tokens or
// assumed cloud credentials, precede other run work. Other run scenarios go
// to runs; core takes every untagged scenario.
//
// ref: decision 0016
var Partitions = []Partition{
	{
		Name: "terraform-plans",
		Tags: []string{"@terraform-plans"},
	},
	{
		Name: "terraform-vcs",
		Tags: []string{"@terraform-vcs"},
	},
	{
		Name: "terraform",
		Tags: []string{"@terraform"},
	},
	{
		// Selects without provisioning: each of its scenarios also carries
		// the run dependencies it needs, such as @docker and @tofu.
		Name: "run-credentials",
		Tags: []string{"@run-credentials"},
	},
	{
		Name: "runs",
		Tags: []string{"@docker", "@tofu", "@terragrunt", "@kubernetes", "@flows-agent"},
	},
	{
		Name: "integrations",
		Tags: []string{
			"@vcs",
			"@github",
			"@gitlab",
			"@bitbucket-cloud",
			"@bitbucket-dc",
			"@azure-devops",
			"@ai",
		},
	},
	{Name: "identity", Tags: []string{"@identity"}},
	{Name: "core", Tags: []string{"@postgres", "@objectstore", "@oidc", "@saml", "@vault"}},
}

// Tags that place no scenario: @op:, @case: and @provider: name what a
// scenario evidences (specref parity --states), @lab: names the provider
// whose lab a @vcs-lab scenario reaches, @quarantine marks one that is known
// to be unreliable, and @runtime-config-reject sets the scenario's server
// policy without introducing a dependency. @webhook-controls selects the
// webhook-control cases and @plan-sanitization selects worker plan cases,
// without changing their dependency partitions. @policy-management and
// @policy-check likewise select editor/management cases without changing
// their dependencies.
var exemptPrefixes = []string{"@op:", "@case:", "@provider:", "@lab:"}

var exemptTags = []string{
	"@policies", "@policy-sampling", "@policy-evidence", "@policy-initialization", "@policy-login-oauth", "@policy-login-review", "@policy-login-failures",
	"@policy-projection-denial", "@worker-initialization",
	"@policy-approval-worker", "@policy-plan-worker", "@policy-trigger-worker",
	"@quarantine", "@runtime-config-reject", "@webhook-controls", "@plan-sanitization",
	"@policy-management", "@policy-attachments", "@policy-check", "@policy-approval",
	"@policy-push", "@policy-push-workers", "@policy-push-preparation", "@policy-push-forks",
	"@policy-push-recovery", "@policy-push-failures", "@policy-push-commits", "@policy-push-locks",
	"@policy-push-range", "@authorization-scheme", "@policy-task", "@policy-login", "@policy-login-member", "@policy-login-change",
}

// placing is every partition in the order Place tries them: the labs,
// then the pull request's.
func placing() []Partition { return append(slices.Clone(Labs), Partitions...) }

// Exempt reports whether tag places no scenario in a partition.
func Exempt(tag string) bool {
	return slices.Contains(exemptTags, tag) || slices.ContainsFunc(exemptPrefixes, func(p string) bool {
		return strings.HasPrefix(tag, p)
	})
}

// ErrUnknownPartition is returned for a partition name the table lacks.
var ErrUnknownPartition = errors.New("unknown acceptance partition")

// ErrUnlistedTag is returned for a scenario tag no partition lists.
var ErrUnlistedTag = errors.New("no partition lists the tag")

// Place returns the partition a scenario with tags runs in, or
// ErrUnlistedTag naming the first tag no partition lists.
func Place(tags []string) (string, error) {
	for _, t := range tags {
		if !Exempt(t) && !slices.ContainsFunc(placing(), func(p Partition) bool {
			return slices.Contains(p.Tags, t)
		}) {
			return "", fmt.Errorf("%w: %s", ErrUnlistedTag, t)
		}
	}
	for _, p := range placing() {
		if slices.ContainsFunc(tags, func(t string) bool { return slices.Contains(p.Tags, t) }) {
			return p.Name, nil
		}
	}
	return "core", nil
}

// TagExpression is the godog tag expression that selects the scenarios Place
// puts in the partition called name; empty selects every scenario but the
// labs'.
func TagExpression(name string) (string, error) {
	var not []string
	for _, p := range placing() {
		if p.Name == name {
			// A scenario of an earlier partition belongs there, so it is
			// excluded here; godog joins "," as or and "&&" as and.
			terms := slices.Clone(not)
			if name != "core" {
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
		for _, p := range Labs {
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

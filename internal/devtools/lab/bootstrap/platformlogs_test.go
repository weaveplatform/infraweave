package bootstrap_test

import (
	"slices"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/zclconf/go-cty/cty"
)

// readsLogs reports whether a statement of the CI role's platform policy
// allows action on the log group ARN group.
func readsLogs(t *testing.T, files []rootFile, ctx *hcl.EvalContext, action, group string) bool {
	t.Helper()
	doc, ok := block(files, "data", "aws_iam_policy_document", "platform")
	if !ok {
		t.Fatalf("%s has no platform policy document", workersAWS)
	}
	for _, s := range doc.Body.Blocks {
		actions, ok := s.Body.Attributes["actions"]
		if s.Type != "statement" || !ok || !slices.ContainsFunc(stringsOf(t, ctx, actions.Expr), func(a string) bool { return allowsAction(a, action) }) {
			continue
		}
		if slices.ContainsFunc(stringsOf(t, ctx, s.Body.Attributes["resources"].Expr), func(r string) bool { return iamGlob(r).MatchString(group) }) {
			return true
		}
	}
	return false
}

// The fips check reads the deployed server's start line from its log
// group through CloudWatch Logs filter-log-events, which IAM authorizes as
// logs:FilterLogEvents on the log group: the CI role may filter the
// platform's log groups and no other.
func TestUnitTheAWSWorkersRoleFiltersOnlyThePlatformsLogGroups(t *testing.T) {
	files := parseRoot(t, workersAWS)
	const in = "eu-north-1:000000000000"
	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{
		"local": cty.ObjectVal(map[string]cty.Value{
			"arn": cty.StringVal("arn:aws"), "in": cty.StringVal(in), "platform": cty.StringVal("iwlab-*"),
		}),
	}}
	group := func(name string) string { return "arn:aws:logs:" + in + ":log-group:" + name }
	if !readsLogs(t, files, ctx, "logs:FilterLogEvents", group("/infraweave/lab/iwlab-4cacfcc6c7")) {
		t.Error("the CI role may not filter the platform's log group")
	}
	for _, other := range []string{"/aws/eks/iw-workers-4cacfcc6c7/cluster", "/infraweave/other/iwlab-4cacfcc6c7", "/infraweave/lab/other"} {
		if readsLogs(t, files, ctx, "logs:FilterLogEvents", group(other)) {
			t.Errorf("the CI role may filter the log group %s", other)
		}
	}
}

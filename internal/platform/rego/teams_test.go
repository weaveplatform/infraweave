package rego

import "testing"

// A policy that never heard of Microsoft Teams answers what the recorded
// simulations do, which have no teams.
func TestUnitOnlyAPolicyWithATeamsRuleAnswersTeams(t *testing.T) {
	e := testEngine(t)
	for body, want := range map[string]int{
		"package infraweave": 0,
		"package infraweave\nteams contains {\"channel_id\":\"c\"} if input.none": 0,
		"package infraweave\nteams contains {\"channel_id\":\"c\"} if true":       1,
	} {
		got := decision(t, evaluate(t, e, Policy{Type: Notification, Engine: V1, Body: body}, `{}`))
		rules, answered := got["teams"].([]any)
		if answered != (want > 0) || len(rules) != want {
			t.Errorf("%q answers teams %v, want %d rules", body, got["teams"], want)
		}
	}
}

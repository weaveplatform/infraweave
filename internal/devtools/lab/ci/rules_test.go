package ci

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// Each test below breaks the valid fixture the way a workflow edit could
// and checks that its rule reports it.

func TestUnitCheckCapabilityProfilesRun(t *testing.T) {
	holds(t, RuleCapabilityProfilesRun, []breakage{
		{"gate.yml", `--capability-profile "$CAPABILITY_PROFILE" --fips --directory lab`, `--capability-profile "$CAPABILITY_PROFILE" --directory lab`},
		{"gate.yml", "          INFRAWEAVE_ACCEPT_REQUIRE_DOCKER: '1'\n          PARTITION", "          PARTITION"},
		{"own.yml", "--capability-profile own", "--capability-profile other"},
	},
		"no job runs local-machine/matrixed as the capability-profiles matrix, under --fips",
		"the run of local-machine/product-feature-acceptance does not require Docker",
		"no job of own.yml runs local-machine/own")
}

func TestUnitCheckNoLiteralCatalogue(t *testing.T) {
	holds(t, RuleNoLiteralCatalogue, []breakage{
		{"gate.yml", "matrix: ${{ fromJSON(needs.plan.outputs.parallel-job-partitions) }}", "matrix:\n        parallelJobPartition: [core, runs]"},
	}, "the matrix lists parallel job partition core by hand", "parallel job partition runs by hand")
}

func TestUnitCheckOutputsDeclared(t *testing.T) {
	holds(t, RuleOutputsDeclared, []breakage{
		{"gate.yml", "      skippable: ${{ steps.plan.outputs.skippable }}\n", ""},
	}, "not the plan's", "the jobs read plan outputs")
}

func TestUnitCheckGateNeeds(t *testing.T) {
	holds(t, RuleGateNeeds, []breakage{
		{"gate.yml", "parity, coverage, maps]\n    runs-on", "parity, coverage]\n    runs-on"},
	}, "not the plan's gate jobs", "the gate passes without maps")
}

func TestUnitCheckPlanGated(t *testing.T) {
	holds(t, RulePlanGated, []breakage{
		{"gate.yml", "if: needs.plan.outputs.deployed-server-journeys == 'true'", "if: needs.plan.outputs.go-tests == 'true'"},
		{
			"gate.yml",
			"deployed-server-journeys]\n    if: ${{ !cancelled() && !contains(needs.*.result, 'failure') }}\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout",
			"deployed-server-journeys]\n    if: always()\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout",
		},
	}, "deployed-server-journeys runs under \"needs.plan.outputs.go-tests == 'true'\"", `coverage runs under "always()"`)
}

func TestUnitCheckOneGatingRun(t *testing.T) {
	holds(t, RuleOneGatingRun, []breakage{
		{"gate.yml", "on:\n  pull_request:\n", "on:\n  pull_request:\n  merge_group:\n"},
	}, "gate.yml runs on merge_group", "not pull requests alone")
}

func TestUnitCheckPublishLanded(t *testing.T) {
	holds(t, RulePublishLanded, []breakage{
		{"publish.yml", "          - {os: ubuntu-latest, kind: fips}\n", ""},
		{"publish.yml", "path: maps/reads.json\n          retention-days: 90", "path: maps/reads.json\n          retention-days: 30"},
	}, "no job uploads selection-maps-${{ github.sha }} for 90 days", "saves the Go caches of [ubuntu-latest go windows-latest go]")
}

func TestUnitCheckGoCache(t *testing.T) {
	holds(t, RuleGoCache, []breakage{
		{
			"gate.yml",
			"cache: false\n      - uses: ./.github/actions/go-cache\n      - uses: ./.github/actions/go-mod-download\n      - uses: ./.github/actions/go-cache-age\n      - run: go build",
			"cache: true\n      - uses: ./.github/actions/go-cache\n      - uses: ./.github/actions/go-mod-download\n      - uses: ./.github/actions/go-cache-age\n      - run: go build",
		},
		{
			"gate.yml",
			"      - uses: ./.github/actions/go-cache\n        with:\n          kind: fips\n      - uses: ./.github/actions/go-mod-download\n      - uses: ./.github/actions/go-cache-age\n      - run: '\"$RUNNER_TEMP/bin/infraweave-lab\" mtimes'\n      - id: suite\n        run: |\n          make test FIPS=1",
			"      - uses: ./.github/actions/go-cache\n      - uses: ./.github/actions/go-mod-download\n      - uses: ./.github/actions/go-cache-age\n      - run: '\"$RUNNER_TEMP/bin/infraweave-lab\" mtimes'\n      - id: suite\n        run: |\n          make test FIPS=1",
		},
	}, "unit [go-cache]: setup-go restores its own cache", `the job named "go-unit-tests · fips=true" restores main's go cache`)
}

func TestUnitCheckTimings(t *testing.T) {
	holds(t, RuleTimings, []breakage{
		{"gate.yml", "coverage, maps, misses, gate]", "coverage, maps, misses]"},
	}, "timings needs")
}

func TestUnitCheckFIPSFailClosed(t *testing.T) {
	holds(t, RuleFIPSFailClosed, []breakage{
		{"gate.yml", "      fail-fast: false\n", ""},
		{"gate.yml", "name: fips-only\n    if: always()", "name: fips-only\n    if: success()"},
	}, "not every selected shard runs", "fips-only runs under \"success()\"")
}

func TestUnitCheckRecordsCollected(t *testing.T) {
	holds(t, RuleRecordsCollected, []breakage{
		{
			"gate.yml",
			"    name: coverage\n    needs: [plan, unit, product-feature-acceptance, go-acceptance-packages, local-machine-capability-profile, deployed-server-journeys]",
			"    name: coverage\n    needs: [plan, unit, product-feature-acceptance, go-acceptance-packages, local-machine-capability-profile]",
		},
	}, "coverage needs", "coverage downloads cover-* without waiting for deployed-server-journeys")
}

func TestUnitCheckReadsCollected(t *testing.T) {
	holds(t, RuleReadsCollected, []breakage{
		{
			"gate.yml",
			"          name: reads-local-machine-deployed-server-journeys\n",
			"          name: deployed-server-journeys-reads\n",
		},
		{"gate.yml", "          pattern: reads-*\n", "          pattern: reads-*\n          merge-multiple: true\n"},
	}, "deployed-server-journeys uploads cover-local-machine-deployed-server-journeys and no reads-local-machine-deployed-server-journeys",
		"maps merges the reads-* artifacts into one directory")
}

func TestUnitCheckCoverNames(t *testing.T) {
	holds(t, RuleCoverNames, []breakage{
		{"gate.yml", "name: cover-local-machine-go-acceptance-packages", "name: cover-native"},
	}, "cover-native names no capability profile")
}

func TestUnitCheckEvidence(t *testing.T) {
	holds(t, RuleEvidence, []breakage{
		{
			"gate.yml",
			"      - uses: actions/upload-artifact@v7\n        with:\n          name: validation-local-machine-deployed-server-journeys\n          path: ${{ runner.temp }}/validation/revision.json\n",
			"",
		},
	}, "deployed-server-journeys records results but uploads no validation- artifact")
}

func TestUnitCheckProvisionedCleanup(t *testing.T) {
	holds(t, RuleProvisionedCleanup, []breakage{
		{"gate.yml", `down --directory deployed'`, `down --directory elsewhere'`},
	}, "deployed-server-journeys provisions infrastructure and does not run infraweave-lab down on each run's --directory")
}

func TestUnitCheckMissReport(t *testing.T) {
	holds(t, RuleMissReport, []breakage{
		{"gate.yml", "    continue-on-error: true\n", ""},
		{"gate.yml", "      issues: write\n", "      issues: write\n      actions: read\n"},
	}, "never fail the run", "asks for actions permission")
}

func TestUnitCheckScheduledGated(t *testing.T) {
	holds(t, RuleScheduledGated, []breakage{
		{"nightly.yml", "    needs: [changed, matrix]\n    if: needs.changed.outputs.run == 'true'\n", "    needs: [changed, matrix]\n"},
	}, "providers runs tests on a schedule without a changed job's verdict")
}

// A scheduled changed step derives its inputs from a capability profile
// the catalogue holds and lists none by hand, unless its workflow is one
// of handListed, each of which exists and holds such a step.
func TestUnitCheckScheduledDerived(t *testing.T) {
	const step = "changed --hosting-environment local-machine --capability-profile providers"
	holds(t, RuleScheduledDerived, []breakage{
		{"nightly.yml", step, "changed --capability-profile providers"},
	}, "names --hosting-environment and --capability-profile together")
	holds(t, RuleScheduledDerived, []breakage{
		{"nightly.yml", step, step + " --paths test/"},
	}, "also lists --paths by hand")
	holds(t, RuleScheduledDerived, []breakage{
		{"nightly.yml", step, "changed --hosting-environment aws --capability-profile providers"},
	}, "names aws/providers, which the catalogue does not hold")
	holds(t, RuleScheduledDerived, []breakage{
		{"nightly.yml", step, "changed --packages ./internal/..."},
	}, "lists its inputs by hand, not by --hosting-environment and --capability-profile")
	holds(t, RuleScheduledDerived, []breakage{
		{"nightly.yml", step, "changed --hosting-environment local-machine --capability-profile \"$PROFILE\""},
		{"derived.yml", "", "on:\n  schedule: []\njobs:\n  c:\n    steps:\n      - run: 'infraweave-lab changed --hosting-environment x --capability-profile'\n"},
	}, "neither literal nor a variable")

	cfg := fixtureConfig(t)
	cfg.handListed = []string{"nightly.yml", "gone.yml"}
	got := check(fixture(t), cfg, RuleScheduledDerived)
	for _, want := range []string{
		"handListed names nightly.yml, which holds no scheduled changed step that lists its inputs by hand",
		"handListed names gone.yml, which does not exist",
	} {
		if !slices.ContainsFunc(got, func(f Finding) bool { return contains(f.String(), want) }) {
			t.Errorf("no finding says %q: %v", want, got)
		}
	}
	cfg.handListed = []string{"nightly.yml"}
	if got := check(fixture(t, breakage{"nightly.yml", step, "changed --packages ./internal/..."}), cfg, RuleScheduledDerived); len(got) != 0 {
		t.Errorf("a hand-listed workflow's hand-listed step: %v", got)
	}
}

func TestUnitCheckJobNames(t *testing.T) {
	holds(t, RuleJobNames, []breakage{
		{"gate.yml", "name: 'local-machine · go-acceptance-packages'", "name: native acceptance"},
		{"cloud.yml", "go test -run", "go vet -run"},
	}, `go-acceptance-packages is named "native acceptance"`, "cloud.yml has no job that runs tests")
}

// The paths and names other files and tools read from the gate's jobs are
// held exactly, each by the rule of the job that writes it.

func TestUnitCheckCoverNamesHoldsTheCoveragePaths(t *testing.T) {
	holds(t, RuleCoverNames, []breakage{
		{"gate.yml", "path: cover/accept", "path: cover/acceptance"},
		{"gate.yml", "path: cover/go-acceptance-packages", "path: cover/native"},
	}, "product-feature-acceptance uploads no cover- artifact from cover/accept",
		"go-acceptance-packages uploads no cover- artifact from cover/go-acceptance-packages")
}

func TestUnitCheckCapabilityProfilesRunHoldsTheRunDirectory(t *testing.T) {
	holds(t, RuleCapabilityProfilesRun, []breakage{
		{"gate.yml", "--capability-profile go-acceptance-packages --directory \"$RUNNER_TEMP/lab\"\n", "--capability-profile go-acceptance-packages --directory lab\n"},
	}, `go-acceptance-packages does not run infraweave-lab with --directory "$RUNNER_TEMP/lab"`)
}

func TestUnitCheckGoCacheHoldsThePackNames(t *testing.T) {
	holds(t, RuleGoCache, []breakage{
		{"gate.yml", "          name: native\n", "          name: acceptance\n"},
	}, `go-acceptance-packages packs its Go cache entries as "acceptance", not "native"`)
}

func TestUnitCheckFIPSFailClosedHoldsTheProgressDirectory(t *testing.T) {
	holds(t, RuleFIPSFailClosed, []breakage{
		{"gate.yml", "progress test/acceptance/out &", "progress out &"},
	}, "no step suite runs each shard's capability profile")
}

func TestUnitCheckRecordsCollectedHoldsTheParityPattern(t *testing.T) {
	holds(t, RuleRecordsCollected, []breakage{
		{"gate.yml", "pattern: cover-local-machine-product-feature-acceptance-*", "pattern: cover-local-machine-product-feature-acceptance-core"},
	}, "no parity job downloads cover-local-machine-product-feature-acceptance-*")
}

func TestUnitCheckOneGatingRunRefusesAnAutoMergeWorkflow(t *testing.T) {
	holds(t, RuleOneGatingRun, []breakage{
		{"auto-merge.yml", "", "on: workflow_dispatch\njobs: {}\n"},
	}, "auto-merge.yml exists")
}

// Every rule has a broken fixture its test checks.
func TestUnitEveryRuleHasATest(t *testing.T) {
	tested := []string{
		RuleCapabilityProfilesRun, RuleNoLiteralCatalogue, RuleOutputsDeclared, RuleGateNeeds, RulePlanGated, RuleOneGatingRun,
		RulePublishLanded, RuleGoCache, RuleTimings, RuleFIPSFailClosed, RuleRecordsCollected, RuleReadsCollected, RuleCoverNames, RuleEvidence,
		RuleProvisionedCleanup, RuleMissReport, RuleScheduledGated, RuleScheduledDerived, RuleJobNames,
	}
	if got := Rules(); !slices.Equal(got, tested) {
		t.Errorf("Rules() = %v; the tests cover %v", got, tested)
	}
}

// Without a gate workflow each rule that reads it says so, and the
// configured workflow names that do not exist are reported.
func TestUnitCheckWithoutAGate(t *testing.T) {
	w, err := Load(fstest.MapFS{"other.yml": {Data: []byte("on: push\njobs:\n  a:\n    steps: []\n")}})
	if err != nil {
		t.Fatal(err)
	}
	got := check(w, fixtureConfig(t), Rules()...)
	for _, want := range []string{
		"no workflow has a job named Quality gate", "pullRequestWorkflows names gate.yml, which does not exist",
		"scheduleExempt names cloud.yml", "unsettledWorkflows names unsettled.yml", "nightly.yml does not exist",
	} {
		if !slices.ContainsFunc(got, func(f Finding) bool { return contains(f.String(), want) }) {
			t.Errorf("no finding says %q: %v", want, got)
		}
	}
}

func TestUnitLoadRejectsAnUnparsableWorkflow(t *testing.T) {
	for name, raw := range map[string]string{
		"not yaml":    "jobs: [",
		"jobs no map": "on: push\njobs: []\n",
		"job no map":  "on: push\njobs:\n  a: [1]\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(fstest.MapFS{"w.yml": {Data: []byte(raw)}}); !errors.Is(err, ErrWorkflow) {
				t.Errorf("Load = %v, want ErrWorkflow", err)
			}
		})
	}
}

// A workflow's on names one event, lists several or maps them.
func TestUnitLoadReadsEveryShapeOfOn(t *testing.T) {
	w, err := Load(fstest.MapFS{
		"a.yml": {Data: []byte("on: push\njobs: {}\n")},
		"b.yml": {Data: []byte("on: [push, pull_request]\njobs: {}\n")},
		"c.yml": {Data: []byte("on:\n  schedule: []\njobs: {}\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	for file, event := range map[string]string{"a.yml": "push", "b.yml": "pull_request", "c.yml": "schedule"} {
		if !w.File(file).Triggers[event] {
			t.Errorf("%s does not run on %s", file, event)
		}
	}
	if w.File("d.yml") != nil || w.File("a.yml").Job("x") != nil {
		t.Error("a missing workflow or job is found")
	}
}

func TestUnitFindingNamesItsRule(t *testing.T) {
	f := Finding{File: "a.yml", Job: "b", Rule: "c", Message: "d"}
	if got := f.String(); got != "a.yml b [c]: d" {
		t.Errorf("String() = %q", got)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

// A gate workflow with nothing but its gate job breaks each rule that
// needs the jobs around it, and says which job is missing.
func TestUnitCheckABareGate(t *testing.T) {
	w, err := Load(fstest.MapFS{
		"gate.yml": {Data: []byte("on: [pull_request, push]\njobs:\n  gate:\n    name: Quality gate\n    steps: []\n")},
		"publish.yml": {Data: []byte("on:\n  push:\njobs:\n  find:\n    steps:\n      - run: '\"$RUNNER_TEMP/bin/infraweave-lab\" maps landed --commit x'\n" +
			"  other:\n    needs: [find, plan]\n    steps: []\n")},
		"own.yml": {Data: []byte("on: pull_request\njobs:\n  own:\n    steps: []\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := check(w, fixtureConfig(t), Rules()...)
	for _, want := range []string{
		"the gate workflow has no plan job", "lacks the FIPS shards' matrix job", "the gate workflow has no miss report",
		"the gate workflow has no coverage job", "the publish workflow saves no Go cache", "no job of own.yml runs local-machine/own",
		"other publishes after [find plan]", "the gate runs under \"\", not always()", "gate job plan does not exist",
		"no job runs local-machine/product-feature-acceptance as the parallel job partitions' matrix",
		"no timings job writes", "the gate workflow runs on [pull_request push]",
	} {
		if !slices.ContainsFunc(got, func(f Finding) bool { return strings.Contains(f.String(), want) }) {
			t.Errorf("no finding says %q", want)
		}
	}
}

// A capability profile a workflow of its own runs needs that workflow, on
// pull requests.
func TestUnitCheckOwnWorkflows(t *testing.T) {
	cfg := fixtureConfig(t)
	for name, files := range map[string]fstest.MapFS{
		"which does not exist":              {},
		"which is no pull request workflow": {"own.yml": {Data: []byte("on: push\njobs: {}\n")}},
	} {
		t.Run(name, func(t *testing.T) {
			files["gate.yml"] = &fstest.MapFile{Data: []byte("on: pull_request\njobs:\n  gate:\n    name: Quality gate\n")}
			w, err := Load(files)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(check(w, cfg, RuleCapabilityProfilesRun), func(f Finding) bool { return strings.Contains(f.Message, name) }) {
				t.Errorf("no finding says %q", name)
			}
		})
	}
}

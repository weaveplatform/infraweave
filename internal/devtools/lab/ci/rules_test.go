package ci

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// Each test below breaks the valid fixture the way a workflow edit could
// and checks that its rule reports it.

func TestUnitCheckCapabilityProfilesRun(t *testing.T) {
	holds(t, RuleCapabilityProfilesRun, []breakage{
		{"gate.yml", `--capability-profile "$CAPABILITY_PROFILE" --fips --directory lab`, `--capability-profile "$CAPABILITY_PROFILE" --directory lab`},
		{"gate.yml", "          INFRAWEAVE_ACCEPT_REQUIRE_DOCKER: '1'\n          PARTITION", "          PARTITION"},
		{"gate.yml", "    if: needs.test-selection.outputs.go-acceptance == 'true'", "    if: needs.test-selection.outputs.go-tests == 'true'"},
	},
		"no job runs local-machine/matrixed as the capability-profiles matrix, under --fips",
		"the run of local-machine/product-feature-acceptance does not require Docker",
		"no job runs local-machine/go-acceptance-packages as a job under the test selection's go-acceptance verdict")
}

func TestUnitCheckNoLiteralCatalogue(t *testing.T) {
	holds(t, RuleNoLiteralCatalogue, []breakage{
		{"gate.yml", "matrix: ${{ fromJSON(needs.test-selection.outputs.parallel-job-partitions) }}", "matrix:\n        parallelJobPartition: [core, runs]"},
	}, "the matrix lists parallel job partition core by hand", "parallel job partition runs by hand")
	holds(t, RuleNoLiteralCatalogue, []breakage{
		{
			"scheduled-runs.yml",
			"matrix: ${{ fromJSON(needs.changed.outputs.stress-matrix) }}",
			"matrix:\n        parallelJobPartition: [core]",
		},
	}, "scheduled-runs.yml stress [no-literal-catalogue]: the matrix lists parallel job partition core by hand")
}

func TestUnitCheckOutputsDeclared(t *testing.T) {
	holds(t, RuleOutputsDeclared, []breakage{
		{"gate.yml", "      skippable: ${{ steps.test-selection.outputs.skippable }}\n", ""},
	}, "not the test selection's", "the jobs read test selection outputs")
}

func TestUnitCheckGateNeeds(t *testing.T) {
	holds(t, RuleGateNeeds, []breakage{
		{"gate.yml", "parity, coverage, maps]\n    runs-on", "parity, coverage]\n    runs-on"},
	}, "not the test selection's gate jobs", "the gate passes without maps")
}

func TestUnitCheckSelectionGated(t *testing.T) {
	holds(t, RuleSelectionGated, []breakage{
		{"gate.yml", "if: needs.test-selection.outputs.deployed-server-journeys == 'true'", "if: needs.test-selection.outputs.go-tests == 'true'"},
		{"gate.yml", "    if: ${{ needs.test-selection.outputs.records-coverage == 'true' && !cancelled()", "    if: ${{ always()"},
		{
			"gate.yml",
			"    if: ${{ needs.test-selection.outputs.records-reads == 'true' && !cancelled() && !contains(needs.*.result, 'failure') }}\n    runs-on: ubuntu-latest\n    steps:\n      - name: Download the recorded reads",
			"    if: ${{ !cancelled() && !contains(needs.*.result, 'failure') }}\n    runs-on: ubuntu-latest\n    steps:\n      - name: Download the recorded reads",
		},
		{"gate.yml", "    if: ${{ !cancelled() && needs.test-selection.outputs.records-reads == 'true' }}", "    if: ${{ !cancelled() }}"},
	},
		"deployed-server-journeys runs under \"needs.test-selection.outputs.go-tests == 'true'\"",
		`coverage runs under "${{ always() && !contains(needs.*.result, 'failure') }}"`,
		`maps runs under "${{ !cancelled() && !contains(needs.*.result, 'failure') }}" after`,
		`timings runs under "${{ !cancelled() }}", not "${{ !cancelled() && needs.test-selection.outputs.records-reads == 'true' }}"`)
}

func TestUnitCheckOneGatingRun(t *testing.T) {
	holds(t, RuleOneGatingRun, []breakage{
		{"gate.yml", "on:\n  pull_request:\n", "on:\n  pull_request:\n  merge_group:\n"},
	}, "gate.yml runs on merge_group", "not pull requests and the publish workflow's call alone")
	// The publish workflow alone calls the gate, on a pushed commit no
	// landed run tested; another caller would run a second gating run.
	holds(t, RuleOneGatingRun, []breakage{
		{"again.yml", "", "name: again\non:\n  schedule:\n    - cron: '0 0 * * *'\njobs:\n  again:\n    uses: ./.github/workflows/gate.yml\n"},
		{"gate.yml", "  pull_request:\n  workflow_call:\n", "  pull_request:\n  workflow_dispatch:\n"},
	}, "again.yml again [one-gating-run]: again calls the gate; only publish.yml records a pushed commit with it",
		"runs on [pull_request workflow_dispatch], not pull requests and the publish workflow's call alone")
}

func TestUnitCheckPublishLanded(t *testing.T) {
	holds(t, RulePublishLanded, []breakage{
		{"publish.yml", "          - {os: ubuntu-latest, kind: fips}\n", ""},
		{"publish.yml", "path: maps/reads.json\n          retention-days: 90", "path: maps/reads.json\n          retention-days: 30"},
	}, "no job uploads selection-maps-${{ github.sha }} for 90 days", "saves the Go caches of [macos-latest go ubuntu-latest go windows-latest go]")
}

// A push no landed run tested runs the gate on the pushed commit, which
// records under the pushed commit what the selection maps and the
// coverage baseline of a pull request's run hold, and the publish
// workflow republishes the rest and saves its cache packs.
func TestUnitCheckPublishLandedRecordsThePushedCommit(t *testing.T) {
	holds(t, RulePublishLanded, []breakage{
		{"publish.yml", "    if: needs.find.outputs.run == ''\n", "    if: always()\n"},
		{"publish.yml", "      base: ${{ github.event.before }}\n", ""},
		{"publish.yml", "      actions: read\n      issues: write\n    uses:", "      actions: read\n    uses:"},
		{"publish.yml", "    name: maps\n    needs: [find, record]\n    if: ${{ !cancelled() && needs.find.result == 'success' }}", "    name: maps\n    needs: [find, record]"},
		{"publish.yml", "          MAPS: ${{ needs.record.outputs.maps }}\n", "          MAPS: ${{ needs.find.outputs.merge }}\n"},
		{"publish.yml", "          RUN: ${{ needs.find.outputs.run || github.run_id }}", "          RUN: ${{ needs.find.outputs.run }}"},
		{"publish.yml", " || needs.record.result == 'success' && needs.record.outputs.go-tests-mode == 'all')", ")"},
	},
		`publish.yml record [publish-landed]: record runs under "always()" after [find], not "needs.find.outputs.run == ''" after find`,
		`publish.yml record [publish-landed]: record passes base "", not "${{ github.event.before }}"`,
		`publish.yml record [publish-landed]: record grants issues "", and the gate's jobs ask for "write"`,
		`publish.yml maps [publish-landed]: maps runs under "", not after record ran or was skipped`,
		"publish.yml maps [publish-landed]: no step fetches, from the record the pushed commit's test selection read, what its run did not record",
		`publish.yml caches [publish-landed]: the cache packs come from "${{ needs.find.outputs.run }}", not the landed run or this one`,
		"publish.yml caches [publish-landed]: the caches are not saved from the pushed commit's run in mode all")
	holds(t, RulePublishLanded, []breakage{
		{"gate.yml", "      base:\n        type: string\n        required: true\n", ""},
		{"gate.yml", "      maps:\n        value: ${{ jobs.test-selection.outputs.maps }}\n", ""},
		{"gate.yml", "  group: quality-gate-${{ github.event_name == 'pull_request' && github.ref || github.sha }}", "  group: quality-gate-${{ github.ref }}"},
		{"gate.yml", `select-tests --head "$GITHUB_SHA" ${BASE:+--base "$BASE"} > "$selection"`, `select-tests --head "$GITHUB_SHA" > "$selection"`},
		{
			"gate.yml",
			"      - name: Record tested revision\n        if: always()\n        shell: bash\n        env:\n          PR_HEAD: ${{ github.event.pull_request.head.sha || inputs.head }}\n          PR_BASE: ${{ github.event.pull_request.base.sha || inputs.base }}\n        run: go run",
			"      - name: Record tested revision\n        if: always()\n        shell: bash\n        env:\n          PR_HEAD: ${{ github.event.pull_request.head.sha }}\n          PR_BASE: ${{ github.event.pull_request.base.sha || inputs.base }}\n        run: go run",
		},
	},
		"gate.yml  [publish-landed]: the gate's workflow_call takes the inputs [head], not [base head]",
		`gate.yml  [publish-landed]: the gate's workflow_call output maps is "", not "${{ jobs.test-selection.outputs.maps }}"`,
		`gate.yml  [publish-landed]: the gate's concurrency group is "quality-gate-${{ github.ref }}"; a pushed commit's run would cancel another's`,
		"gate.yml test-selection [publish-landed]: the test selection does not diff from the base input when the publish workflow calls the gate",
		`gate.yml unit [publish-landed]: PR_HEAD is "${{ github.event.pull_request.head.sha }}", which a pushed commit's run leaves empty`)
	// The maps check and the caches wait for the record they publish, and
	// a publish workflow that does not call the gate records nothing.
	holds(t, RulePublishLanded, []breakage{
		{"publish.yml", "    name: maps\n    needs: [find, record]\n", "    name: maps\n    needs: [find]\n"},
		{"publish.yml", "    name: tool cache\n    needs: [find]\n", "    name: tool cache\n    needs: [find, maps]\n"},
	}, "publish.yml maps [publish-landed]: maps does not wait for record, whose run uploads what it publishes",
		"publish.yml tool-cache [publish-landed]: tool-cache publishes after [find maps], not after the found run and the pushed commit's record alone")
	holds(t, RulePublishLanded, []breakage{
		{"publish.yml", "    uses: ./.github/workflows/gate.yml\n", "    uses: ./.github/workflows/other.yml\n"},
	}, "publish.yml  [publish-landed]: no job of the publish workflow runs the gate on a pushed commit no landed run tested")
}

// A workflow_call whose inputs are no mapping fails the load, naming the
// file.
func TestUnitLoadRefusesAnUnreadableWorkflowCall(t *testing.T) {
	_, err := Load(fstest.MapFS{"bad.yml": {Data: []byte("on:\n  workflow_call:\n    inputs: [head]\njobs: {}\n")}})
	if !errors.Is(err, ErrWorkflow) || !strings.Contains(err.Error(), "bad.yml: on.workflow_call") {
		t.Errorf("load = %v; want the workflow_call of bad.yml refused", err)
	}
}

func TestUnitCheckGoCache(t *testing.T) {
	holds(t, RuleGoCache, []breakage{
		{
			"gate.yml",
			"cache: false\n      - uses: ./.github/actions/go-cache\n        with:\n          commit: ${{ needs.test-selection.outputs.merge-base }}\n      - uses: ./.github/actions/go-mod-download\n      - uses: ./.github/actions/go-cache-age\n      - run: go build",
			"cache: true\n      - uses: ./.github/actions/go-cache\n        with:\n          commit: ${{ needs.test-selection.outputs.merge-base }}\n      - uses: ./.github/actions/go-mod-download\n      - uses: ./.github/actions/go-cache-age\n      - run: go build",
		},
		{
			"gate.yml",
			"      - uses: ./.github/actions/go-cache\n        with:\n          kind: fips\n          commit: ${{ needs.test-selection.outputs.merge-base }}\n      - uses: ./.github/actions/go-mod-download\n      - uses: ./.github/actions/go-cache-age\n      - run: '\"$RUNNER_TEMP/bin/infraweave-lab\" mtimes'\n      - id: suite\n        run: |\n          make test FIPS=1",
			"      - uses: ./.github/actions/go-cache\n        with:\n          commit: ${{ needs.test-selection.outputs.merge-base }}\n      - uses: ./.github/actions/go-mod-download\n      - uses: ./.github/actions/go-cache-age\n      - run: '\"$RUNNER_TEMP/bin/infraweave-lab\" mtimes'\n      - id: suite\n        run: |\n          make test FIPS=1",
		},
	}, "unit [go-cache]: setup-go restores its own cache", `the job named "go-unit-tests · fips=true" restores main's go cache`)
}

// The unit job narrows its packages in mode packages, so only a run of
// every package may pack the cache main's replaces; and the jobs that
// pack main's go cache pack it under one condition.
func TestUnitCheckGoCacheHoldsANarrowedRunToNoPack(t *testing.T) {
	holds(t, RuleGoCache, []breakage{
		{
			"gate.yml",
			"      - if: needs.test-selection.outputs.go-tests-mode == 'all'\n        uses: ./.github/actions/go-cache-pack\n        with:\n          name: unit",
			"      - uses: ./.github/actions/go-cache-pack\n        with:\n          name: unit",
		},
	}, `unit [go-cache]: step "" narrows the packages it tests on the cache it packs`,
		`go-acceptance-packages packs main's go cache under "needs.test-selection.outputs.go-tests-mode == 'all'"; [unit] pack it under ""`)
}

func TestUnitCheckTimings(t *testing.T) {
	holds(t, RuleTimings, []breakage{
		{"gate.yml", "coverage, maps, misses, gate]", "coverage, maps, misses]"},
	}, "timings needs")
	holds(t, RuleTimings, []breakage{
		{"gate.yml", "    if: ${{ !cancelled() && needs.test-selection.outputs.records-reads == 'true' }}", "    if: ${{ !cancelled() }}"},
	}, `gate.yml timings [timings]: no timings job writes the jobs' queue and run times whatever their result, under "${{ !cancelled() && needs.test-selection.outputs.records-reads == 'true' }}"`)
}

func TestUnitCheckFIPSFailClosed(t *testing.T) {
	holds(t, RuleFIPSFailClosed, []breakage{
		{"gate.yml", "      fail-fast: false\n", ""},
		{"gate.yml", "name: fips-only\n    if: ${{ always() && needs.test-selection.outputs.fips == 'true' }}", "name: fips-only\n    if: always()"},
	}, "not every selected shard runs", `fips-only runs under "always()", not "${{ always() && needs.test-selection.outputs.fips == 'true' }}"`)
}

func TestUnitCheckRecordsCollected(t *testing.T) {
	holds(t, RuleRecordsCollected, []breakage{
		{
			"gate.yml",
			"    name: coverage\n    needs: [test-selection, unit, product-feature-acceptance, go-acceptance-packages, local-machine-capability-profile, deployed-server-journeys]",
			"    name: coverage\n    needs: [test-selection, unit, product-feature-acceptance, go-acceptance-packages, local-machine-capability-profile]",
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
		{
			"gate.yml",
			"      - name: Download the recorded reads\n        run: |\n",
			"      - uses: actions/download-artifact@v8\n        with:\n          pattern: reads-*\n      - name: Download the recorded reads\n        run: |\n",
		},
	}, "deployed-server-journeys uploads cover-local-machine-deployed-server-journeys and no reads-local-machine-deployed-server-journeys",
		"maps downloads the reads-* artifacts by pattern")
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
	holds(t, RuleEvidence, []breakage{
		{
			"gate.yml",
			`        run: go run ./tools/infraweave-lab revision record --directory "$RUNNER_TEMP/validation"`,
			"        run: |\n" +
				"          jq -n --arg head \"$PR_HEAD\" --arg base \"$PR_BASE\" \\\n" +
				"            --arg checkout \"$(git rev-parse HEAD)\" --arg tree \"$(git rev-parse 'HEAD^{tree}')\" \\\n" +
				"            '{head:$head,base:$base,checkout:$checkout,tree:$tree}' > \"$RUNNER_TEMP/validation/revision.json\"",
		},
	}, "unit's validation- artifact is not recorded by infraweave-lab revision record or fips-gate record")
}

func TestUnitCheckProvisionedCleanup(t *testing.T) {
	holds(t, RuleProvisionedCleanup, []breakage{
		{"gate.yml", `down --directory deployed'`, `down --directory elsewhere'`},
	}, "deployed-server-journeys provisions infrastructure and does not run infraweave-lab down on each run's --directory")
}

func TestUnitCheckMissReport(t *testing.T) {
	holds(t, RuleMissReport, []breakage{
		{"gate.yml", "    continue-on-error: true\n", ""},
		{"gate.yml", "      actions: read\n      contents: read\n      issues: write\n", "      actions: write\n      contents: read\n      issues: write\n"},
		{"gate.yml", " --merged-results merged-results", ""},
	}, "never fail the run", `has actions permission "write", not read`, "lacks --merged-results")
}

func TestUnitCheckScheduledGated(t *testing.T) {
	holds(t, RuleScheduledGated, []breakage{
		{"nightly.yml", "    needs: [changed, matrix]\n    if: needs.changed.outputs.run == 'true'\n", "    needs: [changed, matrix]\n"},
	}, "providers runs tests on a schedule without a changed job's verdict")
}

// A scheduled changed step takes its inputs from a capability profile the
// catalogue holds or a scheduled run its files declare, and lists none by
// hand; a scheduled go test takes its package from them too.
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
	}, "lists its inputs by hand, not by --hosting-environment and --capability-profile or --scheduled-run")
	holds(t, RuleScheduledDerived, []breakage{
		{"nightly.yml", step, "changed --hosting-environment local-machine --capability-profile \"$PROFILE\""},
		{"derived.yml", "", "on:\n  schedule: []\njobs:\n  c:\n    steps:\n      - run: 'infraweave-lab changed --hosting-environment x --capability-profile'\n"},
	}, "neither literal nor a variable")
	holds(t, RuleScheduledDerived, []breakage{
		{"scheduled-runs.yml", "--scheduled-run stress'", "--parallel-job-partitions core,runs'"},
	}, "scheduled-runs.yml changed [scheduled-derived]: a changed step lists its inputs by hand")
	holds(t, RuleScheduledDerived, []breakage{
		{"scheduled-runs.yml", "--scheduled-run stress'", "--scheduled-run stress --parallel-job-partitions core'"},
	}, "also lists --parallel-job-partitions by hand")
	holds(t, RuleScheduledDerived, []breakage{
		{"scheduled-runs.yml", "--scheduled-run stress'", "--scheduled-run postgres-next'"},
	}, `no capability profile file declares "postgres-next"`)
	holds(t, RuleScheduledDerived, []breakage{
		{"scheduled-runs.yml", "--scheduled-run stress'", "--scheduled-run \"$RUN\"'"},
	}, "names a scheduled run that is not literal")
	holds(t, RuleScheduledDerived, []breakage{
		{"scheduled-runs.yml", `go test -run "^${TEST}$" "$PACKAGE"`, "go test -run '^TestAccIndex$' ./internal/index"},
	}, "scheduled-runs.yml upstream [scheduled-derived]: a scheduled go test names its package by hand")
}

func TestUnitCheckJobNames(t *testing.T) {
	holds(t, RuleJobNames, []breakage{
		{"gate.yml", "name: 'local-machine · go-acceptance-packages'", "name: native acceptance"},
		{"cloud.yml", "go test -run", "go vet -run"},
	}, `go-acceptance-packages is named "native acceptance"`, "cloud.yml has no job that runs tests")
	// A scheduled go test is a test job whatever its function is called.
	holds(t, RuleJobNames, []breakage{
		{"scheduled-runs.yml", "name: 'local-machine · ${{ matrix.capabilityProfile }} · vendors=upstream'", "name: vendors-upstream"},
	}, `upstream is named "vendors-upstream"`)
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

// A pull_request trigger that lists paths, or paths to ignore, decides by
// hand what runs on a pull request; the valid fixture sets neither.
func TestUnitCheckNoPullRequestPathFilters(t *testing.T) {
	holds(t, RuleNoPullRequestPathFilters, []breakage{
		{"gate.yml", "on:\n  pull_request:\n", "on:\n  pull_request:\n    paths: ['internal/**']\n"},
		{"filtered.yml", "", "on:\n  pull_request:\n    paths-ignore: ['docs/**']\n  push:\n    paths: ['go.mod']\njobs: {}\n"},
	},
		"gate.yml  [no-pull-request-path-filters]: on.pull_request sets paths",
		"filtered.yml  [no-pull-request-path-filters]: on.pull_request sets paths-ignore")
}

// The docs check starts with the run and runs whatever the test selection says: a
// job that waits for the sel, a step under a condition, or a gate that
// does not need it would let a documentation change pass unchecked.
func TestUnitCheckDocsAlways(t *testing.T) {
	holds(t, RuleDocsAlways, []breakage{
		{"gate.yml", "    name: Docs check\n    runs-on: ubuntu-latest", "    name: Docs check\n    needs: [test-selection]\n    runs-on: ubuntu-latest"},
		{"gate.yml", "      - run: make docs-check", "      - if: needs.test-selection.outputs.everything == 'true'\n        run: make docs-check"},
		{
			"gate.yml",
			"    needs: [test-selection, docs, unit, product-feature-acceptance, go-acceptance-packages, local-machine-capability-profile, deployed-server-journeys, fips-only, parity, coverage, maps]",
			"    needs: [test-selection, unit, product-feature-acceptance, go-acceptance-packages, local-machine-capability-profile, deployed-server-journeys, fips-only, parity, coverage, maps]",
		},
	}, `docs runs on "ubuntu-latest" after [test-selection] under ""`, "docs runs make docs-check under a condition", "the gate does not need docs as a job the test selection never skips")
	cfg := fixtureConfig(t)
	cfg.gateJobs = slices.DeleteFunc(slices.Clone(cfg.gateJobs), func(g testselection.GateJob) bool { return g.Job == "docs" })
	if got := check(fixture(t), cfg, RuleDocsAlways); len(got) != 1 || !contains(got[0].Message, "the gate does not need docs") {
		t.Errorf("a docs job outside the test selection's gate jobs: %v", got)
	}
	w := fixture(t, breakage{"gate.yml", "      - run: make docs-check", "      - run: make check-docs"})
	if got := check(w, fixtureConfig(t), RuleDocsAlways); len(got) != 1 || !contains(got[0].Message, "no job of the gate workflow runs make docs-check") {
		t.Errorf("a gate workflow without the docs check: %v", got)
	}
}

func TestUnitCheckOneGatingRunRefusesAnAutoMergeWorkflow(t *testing.T) {
	holds(t, RuleOneGatingRun, []breakage{
		{"auto-merge.yml", "", "on: workflow_dispatch\njobs: {}\n"},
	}, "auto-merge.yml exists")
}

// Every rule has a broken fixture its test checks.
func TestUnitEveryRuleHasATest(t *testing.T) {
	tested := []string{
		RuleCapabilityProfilesRun, RuleNoLiteralCatalogue, RuleOutputsDeclared, RuleGateNeeds, RuleSelectionGated, RuleOneGatingRun,
		RulePublishLanded, RuleGoCache, RuleTimings, RuleFIPSFailClosed, RuleRecordsCollected, RuleReadsCollected, RuleCoverNames, RuleEvidence,
		RuleProvisionedCleanup, RuleMissReport, RuleScheduledGated, RuleScheduledDerived, RuleJobNames, RuleNoPullRequestPathFilters,
		RuleDocsAlways, RuleCloudIdentifiers,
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
		"scheduleExempt names cloud.yml", "nightly.yml does not exist",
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
			"  other:\n    needs: [find, test-selection]\n    steps: []\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := check(w, fixtureConfig(t), Rules()...)
	for _, want := range []string{
		"the gate workflow has no test selection job", "lacks the FIPS shards' matrix job", "the gate workflow has no miss report",
		"the gate workflow has no coverage job", "the publish workflow saves no Go cache",
		"other publishes after [find test-selection]", "the gate runs under \"\", not always()", "gate job test-selection does not exist",
		"no job runs local-machine/product-feature-acceptance as the parallel job partitions' matrix",
		"no timings job writes", "the gate workflow runs on [pull_request push]",
	} {
		if !slices.ContainsFunc(got, func(f Finding) bool { return strings.Contains(f.String(), want) }) {
			t.Errorf("no finding says %q", want)
		}
	}
}

// coverageSteps follows the coverage job's runner in the valid gate fixture.
const coverageSteps = "\n    steps:\n      - uses: actions/checkout@v7\n        with:\n          fetch-depth: 0\n      - uses: actions/setup-go"

func TestUnitCheckGoCacheHoldsTheToolsCacheToJobsThatRunNoTest(t *testing.T) {
	holds(t, RuleGoCache, []breakage{
		{"gate.yml", "      - run: make cover\n", "      - run: make cover\n      - run: make test\n"},
	},
		"coverage restores the tools cache and runs tests, which need main's whole Go cache")
	holds(t, RuleGoCache, []breakage{
		{
			"gate.yml",
			"          kind: tools\n          commit: ${{ needs.test-selection.outputs.merge-base }}\n",
			"          kind: tool\n          commit: ${{ needs.test-selection.outputs.merge-base }}\n",
		},
	}, `go-cache restores kind "tool", which nothing publishes`)
	holds(t, RuleGoCache, []breakage{
		{"gate.yml", "ubuntu-latest" + coverageSteps, "macos-latest" + coverageSteps},
	}, `coverage restores the tools cache on "macos-latest"; it is built on ubuntu-latest alone`)
}

func TestUnitCheckPublishLandedHoldsTheToolCache(t *testing.T) {
	holds(t, RulePublishLanded, []breakage{
		{"publish.yml", "          GOCACHE=\"$cache\" go build ./tools/...\n", "          go build ./tools/...\n"},
		{"publish.yml", "          path: ${{ steps.build.outputs.build }}\n", "          path: ${{ steps.unpack.outputs.build }}\n"},
	}, "no step builds ./tools/... into a clean GOCACHE", "the tools cache is not saved from the directory step build wrote")
	holds(t, RulePublishLanded, []breakage{
		{"publish.yml", "go-cache-v1-tools-${{ runner.os }}", "go-cache-v1-tool-${{ runner.os }}"},
	}, "the publish workflow does not save go-cache-v1-tools-")
}

// The miss report restores main's Go cache, keyed on the test selection's merge
// base, so it needs the test selection and starts only when the test selection passed.
func TestUnitCheckMissReportNeedsTheSelection(t *testing.T) {
	holds(t, RuleMissReport, []breakage{
		{"gate.yml", "    needs: [test-selection, product-feature-acceptance, local-machine", "    needs: [product-feature-acceptance, local-machine"},
		{"gate.yml", "!cancelled() && needs.test-selection.result == 'success' && contains(", "!cancelled() && contains("},
	}, "the miss report needs [deployed-server-journeys local-machine-capability-profile product-feature-acceptance], not the test selection and every",
		`the miss report runs under "${{ github.event_name == 'pull_request' && !cancelled() && contains(needs.*.result, 'failure') }}"`)
}

// unitRestore is the unit job's restore in the valid gate fixture.
const unitRestore = "cache: false\n      - uses: ./.github/actions/go-cache\n        with:\n          commit: ${{ needs.test-selection.outputs.merge-base }}\n      - uses: ./.github/actions/go-mod-download\n      - uses: ./.github/actions/go-cache-age\n      - run: go build"

// Every restore of main's build and test cache names the commit the job
// tests: a gate job the test selection's merge base, which the test selection job takes from
// the merge commit's first parent, and the go-cache action keys on that
// alone. The pull request's recorded base, the key before, can lag behind
// the commit the checkout merges into.
func TestUnitCheckGoCacheKeysOnTheMergeBase(t *testing.T) {
	const base = "${{ github.event.pull_request.base.sha }}"
	holds(t, RuleGoCache, []breakage{
		{"gate.yml", unitRestore, strings.Replace(unitRestore, "${{ needs.test-selection.outputs.merge-base }}", base, 1)},
	}, `gate.yml unit [go-cache]: unit restores main's Go cache of "`+base+`", not of the test selection's merge base ${{ needs.test-selection.outputs.merge-base }}`)
	holds(t, RuleGoCache, []breakage{
		{
			"actions/go-cache/action.yml",
			"key: ${{ steps.name.outputs.prefix }}${{ inputs.commit }}",
			"key: ${{ steps.name.outputs.prefix }}${{ github.event.pull_request.base.sha || github.sha }}",
		},
	}, "./.github/actions/go-cache  [go-cache]: no step restores the build and test cache under ${{ steps.name.outputs.prefix }}${{ inputs.commit }}")
	holds(t, RuleGoCache, []breakage{
		{"actions/go-cache/action.yml", "  commit:\n    default: ''", "  commit:\n    default: ${{ github.sha }}"},
	}, `the commit input defaults to "${{ github.sha }}"`)
	unloaded := fixture(t)
	unloaded.Actions = nil
	if found := check(unloaded, fixtureConfig(t), RuleGoCache); !slices.ContainsFunc(found, func(f Finding) bool {
		return strings.Contains(f.Message, "the go-cache action is not loaded")
	}) {
		t.Errorf("workflows without their actions pass: %v", found)
	}
	holds(t, RuleGoCache, []breakage{
		{"gate.yml", "          commit=$(git rev-parse --verify 'HEAD^1')\n", "          commit=" + base + "\n"},
		{"gate.yml", "          kind: tools\n          commit: ${{ steps.merge-base.outputs.commit }}\n", "          kind: tools\n          commit: " + base + "\n"},
	}, "gate.yml test-selection [go-cache]: no step merge-base names the merge commit's first parent",
		`the test selection job restores main's Go cache of "`+base+`", not of its merge-base step's`)
	holds(t, RuleGoCache, []breakage{
		{"gate.yml", "        with:\n          build: 'false'\n", "        with:\n          build: 'false'\n          commit: " + base + "\n"},
	}, `docs restores no build and test cache, yet names commit "`+base+`"`)
	holds(t, RuleGoCache, []breakage{
		{"pushed.yml", "", "on:\n  push:\njobs:\n  build:\n    runs-on: ubuntu-latest\n    steps:\n" +
			"      - uses: ./.github/actions/go-cache\n        with:\n          commit: " + base + "\n"},
	}, `pushed.yml build [go-cache]: build restores main's Go cache of "`+base+`", not of the commit it runs on, ${{ github.sha }}`)
}

// The test selection job waits for the merge base's go cache when the unit jobs
// run, reading the publish run with actions: read, inside a timeout that
// holds the wait's bound.
func TestUnitCheckGoCacheHoldsTheSelectionToTheWait(t *testing.T) {
	holds(t, RuleGoCache, []breakage{
		{"gate.yml", "      - if: steps.test-selection.outputs.go-tests == 'true'\n        env:\n          GH_TOKEN", "      - env:\n          GH_TOKEN"},
		{"gate.yml", "    timeout-minutes: 80\n", "    timeout-minutes: 35\n"},
		{"gate.yml", "    permissions:\n      actions: read\n    outputs:", "    outputs:"},
	}, "no step after the test selection waits, when the unit jobs run, for the go cache of the merge base",
		`the test selection job's timeout-minutes is "35", not the test selection's 10, the landed run wait's 45 and the go cache wait's 25`,
		`the test selection job's actions permission is ""`)
}

// The test selection job waits, before it selects, for the run that
// landed the merge base: a step that waits after the selection, or on a
// condition, leaves a selection made before that run passed to diff from
// an older record.
func TestUnitCheckGoCacheHoldsTheSelectionToTheLandedRunWait(t *testing.T) {
	const wait = "      - env:\n          GH_TOKEN: ${{ github.token }}\n          MERGE_BASE: ${{ steps.merge-base.outputs.commit }}\n" +
		"        run: '\"$RUNNER_TEMP/bin/infraweave-lab\" maps wait --commit \"$MERGE_BASE\" | tee -a \"$GITHUB_STEP_SUMMARY\"'\n"
	const missing = "no step before the test selection waits, with maps wait, for the landed run of the merge base"
	holds(t, RuleGoCache, []breakage{{"gate.yml", wait, ""}}, missing)
	holds(t, RuleGoCache, []breakage{{"gate.yml", wait, "      - if: github.event_name == 'pull_request'\n        " + strings.TrimPrefix(wait, "      - ")}}, missing)
	holds(t, RuleGoCache, []breakage{
		{"gate.yml", wait, ""},
		{
			"gate.yml", "          \"$lab\" select-tests --read \"$selection\" --format github-output | tee -a \"$GITHUB_OUTPUT\"\n",
			"          \"$lab\" select-tests --read \"$selection\" --format github-output | tee -a \"$GITHUB_OUTPUT\"\n" + wait,
		},
	}, missing)
}

// The merge base is a test selection job output of its own, from the merge-base
// step.
func TestUnitCheckOutputsDeclaredHoldsTheMergeBase(t *testing.T) {
	holds(t, RuleOutputsDeclared, []breakage{
		{"gate.yml", "      merge-base: ${{ steps.merge-base.outputs.commit }}\n", "      merge-base: ${{ github.event.pull_request.base.sha }}\n"},
	}, `output merge-base is "${{ github.event.pull_request.base.sha }}", not the merge-base step's`)
}

// gocache wait reads the publish workflow's runs and its cache job's legs
// by name, so the rule holds both to the names it reads.
func TestUnitCheckPublishLandedNamesWhatTheWaitReads(t *testing.T) {
	holds(t, RulePublishLanded, []breakage{
		{"publish.yml", "    name: Publish Go's ${{ matrix.kind }} cache (${{ matrix.os }})\n", "    name: caches\n"},
	}, `the cache job is named "caches"; gocache wait reads its legs by`)
	cfg := fixtureConfig(t)
	cfg.publishWorkflow = "selection-maps.yml"
	found := check(fixture(t), cfg, RulePublishLanded)
	if !slices.ContainsFunc(found, func(f Finding) bool {
		return f.Message == "the publish workflow is publish.yml; gocache wait reads the runs of selection-maps.yml"
	}) {
		t.Errorf("a publish workflow of another name passes: %v", found)
	}
}

// A cover- artifact named for the hosting environment matrix,
// cover-${{ matrix.hosting-environment }}-<name>, names a capability
// profile when <name> is one of every hosting environment the matrix may
// hold: its literal values, or every cloud hosting environment for a
// matrix a job output decides.
func TestUnitCheckCoverNamesTakesTheHostingEnvironmentMatrix(t *testing.T) {
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg := defaultConfig(c)
	upload := func(name string) string {
		return "      - uses: actions/upload-artifact@v7\n        with:\n          name: cover-${{ matrix.hosting-environment }}-" + name + "\n          path: p\n"
	}
	wf, err := parse("cloud.yml", []byte("on: workflow_dispatch\njobs:\n"+
		"  decided:\n    strategy:\n      matrix:\n        hosting-environment: ${{ fromJSON(needs.changed.outputs.platform) }}\n    runs-on: ubuntu-latest\n    steps:\n"+
		upload("cross-cloud-workers")+upload("policy-workflows")+
		"  literal:\n    strategy:\n      matrix:\n        hosting-environment: [aws, local-machine]\n    runs-on: ubuntu-latest\n    steps:\n"+
		upload("cross-cloud-workers")+
		"  clouds:\n    strategy:\n      matrix:\n        hosting-environment: [aws, gcp]\n    runs-on: ubuntu-latest\n    steps:\n"+
		upload("deployed-server-journeys")))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range coverNames(&Workflows{Files: []*Workflow{wf}}, &cfg) {
		if f.File == "cloud.yml" {
			got = append(got, f.Job+": "+f.Message)
		}
	}
	want := []string{
		"decided: cover-${{ matrix.hosting-environment }}-policy-workflows names no capability profile, cover-<hosting-environment>-<capability-profile>",
		"literal: cover-${{ matrix.hosting-environment }}-cross-cloud-workers names no capability profile, cover-<hosting-environment>-<capability-profile>",
	}
	if !slices.Equal(got, want) {
		t.Errorf("findings = %q, want %q", got, want)
	}
}

func TestUnitCheckCloudIdentifiers(t *testing.T) {
	mask := `          CLOUD_IDENTIFIERS: |
            ${{ secrets.WORKERS_AWS_ROLE }}
            ${{ secrets.WORKERS_AZURE_TENANT_ID }}
`
	for message, breaks := range map[string][]breakage{
		"signed-in uses a cloud's secrets and runs no infraweave-lab identifiers mask": {
			{"cloud.yml", "identifiers mask --file", "version --file"},
		},
		"signed-in reads secrets in Early before it masks them": {
			{"cloud.yml", "      - name: Mask", "      - name: Early\n        run: echo\n        env:\n          ROLE: ${{ secrets.WORKERS_AWS_ROLE }}\n      - name: Mask"},
		},
		"signed-in masks nothing of WORKERS_AZURE_TENANT_ID": {
			{"cloud.yml", mask, strings.ReplaceAll(mask, "            ${{ secrets.WORKERS_AZURE_TENANT_ID }}\n", "")},
		},
		"signed-in uploads run/evidence without an infraweave-lab identifiers check that passed": {
			{"cloud.yml", "if: always() && steps.identifiers.outcome == 'success'", "if: always()"},
		},
		"signed-in uploads run/evidence, which its infraweave-lab identifiers check does not search": {
			{"cloud.yml", `"$RUNNER_TEMP/run/evidence" `, ""},
		},
		"signed-in uploads run/cover-X-journeys, which its infraweave-lab identifiers check does not search": {
			{"cloud.yml", ` "$RUNNER_TEMP/run/cover-*"`, ""},
		},
	} {
		holds(t, RuleCloudIdentifiers, breaks, message)
	}
}

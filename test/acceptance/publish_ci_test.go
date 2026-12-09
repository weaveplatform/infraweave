package acceptance

import (
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// A push to main runs no test: it publishes what the landed pull request's
// run of the same tree recorded under the pushed commit, the selection
// maps with the misses confirmed since, the coverage baseline and every
// system's Go cache under the names the plan, baseline fetch and go-cache
// read, and then checks the newest maps.
func TestUnitCIPushToMainPublishesTheLandedRun(t *testing.T) {
	publish := workflowAt(t, "selection-maps.yml")
	find := publish.Jobs["find"]
	if !slices.ContainsFunc(find.Steps, func(s partitionStep) bool {
		return s.ID == "find" &&
			strings.Contains(s.Run, `infraweave-lab" maps landed --commit "$GITHUB_SHA" --output "$GITHUB_OUTPUT"`)
	}) {
		t.Error("publish does not take the landed pull request's last passing run of the pushed tree through maps landed")
	}
	for _, s := range find.Steps {
		if strings.Contains(s.Run, "gh api") {
			t.Errorf("the find job looks the run up in shell beside maps landed: %s", s.Run)
		}
	}
	for _, name := range []string{"maps", "caches"} {
		if !slices.Equal(publish.Jobs[name].Needs, []string{"find"}) {
			t.Errorf("%s publishes without the found run", name)
		}
	}
	maps := publish.Jobs["maps"].Steps
	for _, want := range []struct {
		what  string
		check func(partitionStep) bool
	}{
		{"rekeys the read map to the pushed commit and joins no misses", func(s partitionStep) bool {
			return strings.Contains(s.Run, `"$lab" maps publish -o "$RUNNER_TEMP/selection-maps" --commit "$GITHUB_SHA" "$RUNNER_TEMP/landed-maps"`) &&
				!strings.Contains(s.Run, "--misses")
		}},
		{"rekeys the coverage baseline to the pushed commit", func(s partitionStep) bool {
			return strings.Contains(s.Run, `"$lab" baseline publish -o "$RUNNER_TEMP/coverage-baseline" --commit "$GITHUB_SHA"`)
		}},
		{"uploads the read map, alone, that the plan reads", func(s partitionStep) bool {
			return s.With["name"] == "selection-maps-${{ github.sha }}" && s.With["retention-days"] == "90" &&
				s.With["path"] == "${{ runner.temp }}/selection-maps/reads.json"
		}},
		{"uploads the baseline the coverage job reads", func(s partitionStep) bool {
			return s.With["name"] == "coverage-baseline-${{ github.sha }}" && s.With["retention-days"] == "90"
		}},
		{"checks the newest maps whatever it published", func(s partitionStep) bool {
			return strings.Contains(s.Run, "infraweave-lab\" maps check") && s.If == ""
		}},
	} {
		if !slices.ContainsFunc(maps, want.check) {
			t.Errorf("publish no longer %s", want.what)
		}
	}
	for _, s := range maps {
		if strings.Contains(s.Run, "selector-misses-") {
			t.Errorf("publish joins confirmed misses: %+v", s)
		}
	}

	raw, err := repofiles.Read(t, ".github/workflows/selection-maps.yml")
	if err != nil {
		t.Fatal(err)
	}
	var matrix struct {
		Jobs map[string]struct {
			Strategy struct {
				Matrix struct {
					Include []struct {
						OS   string `yaml:"os"`
						Kind string `yaml:"kind"`
					} `yaml:"include"`
				} `yaml:"matrix"`
			} `yaml:"strategy"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &matrix); err != nil {
		t.Fatal(err)
	}
	legs := matrix.Jobs["caches"].Strategy.Matrix.Include
	systems := make([]string, 0, len(legs))
	for _, leg := range legs {
		systems = append(systems, leg.OS+" "+leg.Kind)
	}
	if want := []string{"macos-latest go", "ubuntu-latest fips", "ubuntu-latest go", "windows-latest go"}; !slices.Equal(slices.Sorted(slices.Values(systems)), want) {
		t.Errorf("publish saves the Go caches of %v, want %v: every unit system's and Linux's FIPS", systems, want)
	}
	caches := publish.Jobs["caches"].Steps
	if !slices.ContainsFunc(caches, func(s partitionStep) bool {
		return strings.Contains(s.Run, `pattern="go-cache-$KIND-$RUNNER_OS-$RUNNER_ARCH-*"`) &&
			strings.Contains(s.Run, `GOCACHE="$RUNNER_TEMP/lab-cache" go build`) && strings.Contains(s.Run, "gocache unpack --directory \"$build\"")
	}) {
		t.Error("publish does not unpack the landed run's packs of the job's system and kind into a cache infraweave-lab's build stays out of")
	}
	for key, path := range map[string]string{
		"go-cache-v1-${{ matrix.kind }}-${{ runner.os }}-${{ runner.arch }}-${{ github.sha }}": "${{ steps.unpack.outputs.build }}",
		"go-modules-v1-${{ runner.os }}-${{ hashFiles('go.sum') }}":                            "${{ steps.unpack.outputs.downloads }}",
	} {
		if !slices.ContainsFunc(caches, func(s partitionStep) bool {
			return strings.HasPrefix(s.Uses, "actions/cache/save@") && s.With["key"] == key && s.With["path"] == path
		}) {
			t.Errorf("publish does not save %s, which go-cache restores", key)
		}
	}
	restore, err := repofiles.Read(t, ".github/actions/go-cache/action.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{`prefix=go-cache-v1-${KIND}-${RUNNER_OS}-${RUNNER_ARCH}-`, `modules=go-modules-v1-${RUNNER_OS}-`} {
		if !strings.Contains(string(restore), name) {
			t.Errorf("go-cache no longer restores the names publish saves: %s", name)
		}
	}
}

package ci

import (
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// The repository's workflows run the catalogue: each rule finds nothing.
func TestUnitWorkflowsRunTheCatalogue(t *testing.T) {
	w, err := Load(repofiles.FS(t, ".github/workflows"))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.LoadActions(repofiles.FS(t, ".github/actions")); err != nil {
		t.Fatal(err)
	}
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	found := Check(w, c)
	for _, name := range Rules() {
		t.Run(name, func(t *testing.T) {
			for _, f := range found {
				if f.Rule == name {
					t.Error(f)
				}
			}
		})
	}
}

// The Makefile runs every parallel job partition infraweave-lab matrix
// prints and the Go acceptance packages through infraweave-lab run.
func TestUnitMakefileRunsTheCatalogue(t *testing.T) {
	raw, err := repofiles.Read(t, "Makefile")
	if err != nil {
		t.Fatal(err)
	}
	makefile := strings.ReplaceAll(string(raw), "\r\n", "\n")
	for _, want := range []string{
		"--parallel-job-partition $(PARALLEL_JOB_PARTITION) $(LAB_FIPS)", "$(LAB) matrix parallel-job-partitions --names",
		"$(LAB) run --hosting-environment local-machine --capability-profile go-acceptance-packages $(LAB_FIPS)", "PACKAGES ?= ./...",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("the Makefile lacks %s", want)
		}
	}
	_, recipe, ok := strings.Cut(makefile, "\naccept-go-packages:\n")
	if !ok {
		t.Fatal("the Makefile has no accept-go-packages target")
	}
	recipe, _, _ = strings.Cut(recipe, "\n\n")
	if !strings.Contains(recipe, "$(LAB) run --hosting-environment local-machine --capability-profile go-acceptance-packages") {
		t.Errorf("accept-go-packages runs %q, not infraweave-lab's run of go-acceptance-packages", recipe)
	}
}

// go-cache restores the caches the publish workflow saves, by the prefix
// of each key up to the commit.
func TestUnitGoCacheRestoresWhatPublishSaves(t *testing.T) {
	raw, err := repofiles.Read(t, ".github/actions/go-cache/action.yml")
	if err != nil {
		t.Fatal(err)
	}
	restore := string(raw)
	for key, prefix := range map[string]string{
		"go-cache-v1-${{ matrix.kind }}-${{ runner.os }}-${{ runner.arch }}-${{ github.sha }}": "prefix=go-cache-v1-${KIND}-${RUNNER_OS}-${RUNNER_ARCH}-",
		"go-modules-v1-${{ runner.os }}-${{ hashFiles('go.sum') }}":                            "modules=go-modules-v1-${RUNNER_OS}-",
	} {
		if _, saved := SavedCaches[key]; !saved || !strings.Contains(restore, prefix) {
			t.Errorf("publish saves %s: %t; go-cache restores %s: %t", key, saved, prefix, strings.Contains(restore, prefix))
		}
	}
}

func TestUnitTaxonomyJobNameGrammar(t *testing.T) {
	for name, want := range map[string]bool{
		"local-machine · go-acceptance-packages":                                                                 true,
		"local-machine · ${{ matrix.capabilityProfile }}":                                                        true,
		"${{ matrix.hosting-environment }} · object-storage-drivers":                                             true,
		"local-machine · product-feature-acceptance · parallel-job-partition=${{ matrix.parallelJobPartition }}": true,
		"local-machine · ${{ matrix.capabilityProfile }} · fips=true${{ matrix.parallelJobPartition && " +
			"format(' · parallel-job-partition={0}', matrix.parallelJobPartition) || '' }}": true,
		"accept-native":                                false,
		"Deployed suite":                               false,
		"SCIM compliance (scim2-tester)":               false,
		"local-machine - go-acceptance-packages":       false,
		"${{ matrix.cloud }} · object-storage-drivers": false,
		"cloud · object-storage-drivers":               false,
	} {
		if got := taxonomyJobName.MatchString(name); got != want {
			t.Errorf("the grammar admits %q: %t, want %t", name, got, want)
		}
	}
}

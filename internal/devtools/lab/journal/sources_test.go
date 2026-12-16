package journal_test

import (
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

func TestUnitSourcesRepositoryRoundTripsItsOwner(t *testing.T) {
	for _, o := range []string{owner, journal.NewOwner(), "iw-lab-a", "iw-lab-ends-sources"} {
		name := journal.SourcesRepository(o)
		if name != "infraweave-lab-"+o+"-sources" {
			t.Errorf("SourcesRepository(%q) = %q", o, name)
		}
		if got, ok := journal.SourcesOwner(name); !ok || got != o {
			t.Errorf("SourcesOwner(%q) = %q, %t; want %q", name, got, ok, o)
		}
	}
}

func TestUnitSourcesOwnerRefusesOtherLabRepositories(t *testing.T) {
	hex := strings.Repeat("0a", 16)
	for _, name := range []string{
		// A local run's repositories: infraweave-lab-<Unix time>-<run>.
		"infraweave-lab-1765000000-abc",
		"infraweave-lab-1765000000-abc-other",
		"infraweave",
		"infraweave-lab-iw-lab-" + hex + "-sources-2",
		"x-infraweave-lab-iw-lab-" + hex + "-sources",
		"infraweave-lab-iw-lab-" + strings.Repeat("a", 61) + "-sources",
		"infraweave-lab-iw-lab-UPPER-sources",
		"infraweave-lab--sources",
	} {
		if got, ok := journal.SourcesOwner(name); ok {
			t.Errorf("SourcesOwner(%q) = %q, true; want it refused", name, got)
		}
	}
}

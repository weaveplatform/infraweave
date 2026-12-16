package acceptance

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/cucumber/godog"
	messages "github.com/cucumber/messages/go/v34"
)

// A scenario names the Git repository it seeds, never the backend that
// holds it: Gitea on the local machine, the run's GitHub repository on a
// cloud deployment. A deployed scenario's stack tracks its repository
// through the {<name>.source} members, which name either, and never
// through a bare {<name>.url}, which only Gitea has.
func TestUnitNoFeatureNamesAGiteaRepository(t *testing.T) {
	features, err := godog.TestSuite{Options: &godog.Options{Paths: []string{"features"}}}.RetrieveFeatures()
	if err != nil {
		t.Fatal(err)
	}
	gitea := regexp.MustCompile(`(?i)\bgitea\b`)
	url := regexp.MustCompile(`\{[a-z0-9-]+\.url\}`)
	seeded := 0
	for _, f := range features {
		for _, p := range f.Pickles {
			deployed := slices.ContainsFunc(p.Tags, func(tag *messages.PickleTag) bool { return tag.Name == deployedTag })
			for _, st := range p.Steps {
				if gitea.MatchString(st.Text) {
					t.Errorf("%s: %q: the step %q names Gitea", f.Uri, p.Name, st.Text)
				}
				if strings.HasPrefix(st.Text, `a Git repository "`) {
					seeded++
				}
				if deployed && url.MatchString(st.Text) {
					t.Errorf("%s: %q: the deployed step %q tracks a bare clone URL", f.Uri, p.Name, st.Text)
				}
			}
		}
	}
	if seeded == 0 {
		t.Fatal("no scenario seeds a Git repository")
	}
}

package journal

import "regexp"

// sourcesPattern is the name of a run's source repository in the test
// organization, with its owner as the one group: the name is the
// repository's owner marker, since a repository carries no label.
var sourcesPattern = regexp.MustCompile(`^infraweave-lab-(iw-lab-[a-z0-9-]{1,60})-sources$`)

// SourcesRepository is the name of owner's source repository in the test
// organization, infraweave-lab-<owner>-sources.
func SourcesRepository(owner string) string { return "infraweave-lab-" + owner + "-sources" }

// SourcesOwner is the owner whose source repository name is, and ok
// false for any other name, such as a local run's repository or one
// whose name only contains a source repository's.
func SourcesOwner(name string) (owner string, ok bool) {
	m := sourcesPattern.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}
	return m[1], true
}

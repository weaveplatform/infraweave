package testselection

import (
	"slices"
	"strings"
)

// releaseFiles are the files release-please edits on its pull request,
// the changelog and manifest of release type go; no test records reading
// either. The worker chart's version is stamped when it is packaged,
// so release-please leaves the chart alone.
var releaseFiles = []string{"CHANGELOG.md", ".release-please-manifest.json"}

// docsDir holds the documentation tree.
const docsDir = "docs"

// releaseBranchPrefix starts the head branch of every pull request
// release-please opens.
const releaseBranchPrefix = "release-please--"

// classOf labels a change by its paths: ClassReleaseOnly when each is one
// of releaseFiles, ClassDocumentationOnly when each is one of those, a
// path under docsDir or a markdown file at the root, and otherwise empty.
// A change with no path has no class.
func classOf(changed []string) string {
	if len(changed) == 0 {
		return ""
	}
	release, docs := true, true
	for _, p := range changed {
		r := IsReleaseFile(p)
		release = release && r
		docs = docs && (r || under(p, docsDir) || !strings.Contains(p, "/") && strings.HasSuffix(p, ".md"))
	}
	switch {
	case release:
		return ClassReleaseOnly
	case docs:
		return ClassDocumentationOnly
	}
	return ""
}

// IsReleaseFile reports whether path is one release-please edits.
func IsReleaseFile(path string) bool { return slices.Contains(releaseFiles, path) }

// IsReleasePullRequest reports whether headRef, a pull request's head
// branch, is one release-please opens.
func IsReleasePullRequest(headRef string) bool {
	return strings.HasPrefix(headRef, releaseBranchPrefix)
}

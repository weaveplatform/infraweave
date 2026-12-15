package plan

import (
	"slices"
	"strings"
)

// releaseFiles are the files release-please edits on its pull request:
// the changelog and manifest of release type go, and the worker chart
// whose $.version and $.appVersion release-please-config.json names as
// extra files.
var releaseFiles = []string{"CHANGELOG.md", ".release-please-manifest.json", "deploy/helm/infraweave-workers/Chart.yaml"}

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
		r := slices.Contains(releaseFiles, p)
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

// isReleasePullRequest reports whether headRef, a pull request's head
// branch, is one release-please opens.
func isReleasePullRequest(headRef string) bool {
	return strings.HasPrefix(headRef, releaseBranchPrefix)
}

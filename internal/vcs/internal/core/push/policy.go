package push

import (
	"path"
	"strings"

	"github.com/bmatcuk/doublestar/v4"

	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

const (
	Track     = "track"
	Propose   = "propose"
	Ignored   = "ignored"
	Duplicate = "duplicate"
	Capped    = "capped"
	Expired   = "expired"
	Refused   = "refused"
	NoAction  = "none"

	NoAffectedFiles = "NO_AFFECTED_FILES_IN_PROJECT_ROOT"
	TagsIgnored     = "TAGS_IGNORED_BY_DEFAULT"
	RunLimitReached = "RUN_LIMIT_REACHED"
)

// Decision is the default push behavior before lifecycle admission. Recording
// ignored triggers and custom push-policy decisions belong to later consumers.
type Decision struct{ Outcome, Reason string }

// recordIgnored is deliberately narrower than every capped decision: other-
// branch proposals and non-push/non-tag inputs leave no ignored-trigger row.
func recordIgnored(event vcsapi.Event, stack stacksapi.Settings, decision Decision) bool {
	if decision.Outcome == Ignored && (decision.Reason == CustomPolicy || decision.Reason == CustomPolicyNoTrigger || decision.Reason == DisabledByLabel) {
		return true
	}
	if decision.Outcome == Ignored && event.Type == "tag" && decision.Reason == TagsIgnored {
		return true
	}
	return event.Type == "push" && event.Branch == stack.Branch &&
		(decision.Outcome == Ignored && decision.Reason == NoAffectedFiles || decision.Outcome == Capped && decision.Reason == RunLimitReached)
}

// Project is what the default rule reads of a stack or a module: the branch
// it tracks, its project root, nil or empty for the repository's root, and
// the additional globs whose files also affect it, of which a module has
// none.
type Project struct {
	Branch string
	Root   *string
	Globs  []string
}

// StackProject is stack as the default rule reads it.
func StackProject(stack stacksapi.Settings) Project {
	return Project{Branch: stack.Branch, Root: stack.ProjectRoot, Globs: stack.AdditionalProjectGlobs}
}

// Default applies only the default branch/path behavior to project, a stack
// or a module. It does not interpret pull requests, comments or policy
// source. Tag ignores stand on their own.
func Default(event vcsapi.Event, project Project, files []string) Decision {
	if (event.Type == "tag" || event.Type == "push") && port.ZeroCommit(event.Head) {
		return Decision{Outcome: NoAction}
	}
	if event.Type == "tag" {
		return Decision{Ignored, TagsIgnored}
	}
	if event.Type != "push" || port.ZeroCommit(event.Head) {
		return Decision{Outcome: NoAction}
	}
	if !affected(project, files) {
		if event.Branch == project.Branch {
			return Decision{Ignored, NoAffectedFiles}
		}
		return Decision{Outcome: NoAction}
	}
	if event.Branch == project.Branch {
		return Decision{Outcome: Track}
	}
	return Decision{Outcome: Propose}
}

func affected(project Project, files []string) bool {
	root := ""
	if project.Root != nil {
		root = strings.Trim(path.Clean(*project.Root), "/")
		if root == "." {
			root = ""
		}
	}
	for _, file := range files {
		file = strings.TrimPrefix(path.Clean(strings.TrimLeft(file, "/")), "./")
		if file == "." || file == ".." || strings.HasPrefix(file, "../") {
			continue
		}
		if root == "" || file == root || strings.HasPrefix(file, root+"/") {
			return true
		}
		for _, pattern := range project.Globs {
			if matches, err := doublestar.Match(strings.TrimLeft(pattern, "/"), file); err == nil && matches {
				return true
			}
		}
	}
	return false
}

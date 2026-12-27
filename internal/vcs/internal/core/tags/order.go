package tags

import (
	"cmp"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Newest is the names of listed, in its order, with the tags of one commit
// that stand together ordered by version, the highest first: a provider dates
// a tag by its commit, so it says nothing of which of those is newer.
func Newest(listed []port.Tag) []string {
	ordered := slices.Clone(listed)
	for start := 0; start < len(ordered); {
		end := start + 1
		for end < len(ordered) && ordered[start].Commit != "" && ordered[end].Commit == ordered[start].Commit {
			end++
		}
		slices.SortStableFunc(ordered[start:end], func(a, b port.Tag) int { return port.CompareVersions(b.Name, a.Name) })
		start = end
	}
	out := make([]string, 0, len(ordered))
	for _, tag := range ordered {
		if !slices.Contains(out, tag.Name) {
			out = append(out, tag.Name)
		}
	}
	return out
}

// merge is listed with the tags held already keeps their order: a push says
// when a tag was made, which a listing by commit date does not. A tag a push
// did not announce goes before the older tag the listing puts after it.
func merge(held, listed []string) []string {
	out := slices.DeleteFunc(slices.Clone(held), func(name string) bool { return !slices.Contains(listed, name) })
	for i := len(listed) - 1; i >= 0; i-- {
		if slices.Contains(out, listed[i]) {
			continue
		}
		at := len(out)
		if i+1 < len(listed) {
			at = slices.Index(out, listed[i+1])
		}
		out = slices.Insert(out, at, listed[i])
	}
	return out
}

// path is a repository's coordinates as one key.
func path(namespace, name string) string { return strings.Join([]string{namespace, name}, "/") }

// byNeed orders repositories without a list first, then by when they are due.
func byNeed(a, b Repository) int {
	if a.Listed != b.Listed {
		if a.Listed {
			return 1
		}
		return -1
	}
	return cmp.Or(a.DueAt.Compare(b.DueAt), strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
}

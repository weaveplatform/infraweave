package sourcetest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// Tags fails t unless p lists the tags of r newest first with the commit
// each names, the tags of one commit in any order, and at most the limit;
// and unless a repository it does not reach, and one with no integration,
// fail as the port names them. r holds the tag v1 on its first commit, and
// tag adds one to a commit.
func Tags(t *testing.T, p port.Tagger, r Repository, tag func(name, commit string)) {
	t.Helper()
	tag("v2", r.Base)
	tag("v9", r.Head)
	tag("v10", r.Head)
	got, err := p.Tags(t.Context(), r.Repo, 100)
	if err != nil || len(got) != 4 {
		t.Fatalf("Tags = %v, %v; want four", got, err)
	}
	slices.SortFunc(got[:2], func(a, b port.Tag) int { return strings.Compare(a.Name, b.Name) })
	want := []port.Tag{{Name: "v10", Commit: r.Head}, {Name: "v9", Commit: r.Head}, {Name: "v2", Commit: r.Base}}
	if !slices.Equal(got[:3], want) || got[3].Name != "v1" || got[3].Commit == "" {
		t.Errorf("Tags = %+v, want %+v and v1", got, want)
	}
	if got, err := p.Tags(t.Context(), r.Repo, 3); err != nil || len(got) != 3 || got[2].Name != "v2" {
		t.Errorf("Tags of three = %v, %v", got, err)
	}
	none := r.Repo
	none.Integration = nil
	for refused, repo := range map[error]port.Repository{port.ErrNotFound: r.Missing, port.ErrNoIntegration: none} {
		if _, err := p.Tags(t.Context(), repo, 100); !errors.Is(err, refused) {
			t.Errorf("Tags = %v, want %v", err, refused)
		}
	}
}

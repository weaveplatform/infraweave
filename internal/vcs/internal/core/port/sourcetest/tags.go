package sourcetest

import (
	"errors"
	"slices"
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
	for _, newest := range got[:2] {
		if newest.Commit != r.Head || !slices.Contains([]string{"v9", "v10"}, newest.Name) {
			t.Errorf("a newest tag = %+v, want v9 or v10 on %s", newest, r.Head)
		}
	}
	if got[2] != (port.Tag{Name: "v2", Commit: r.Base}) || got[3].Name != "v1" || got[3].Commit == "" {
		t.Errorf("the older tags = %+v, want v2 on %s and v1", got[2:], r.Base)
	}
	if got, err := p.Tags(t.Context(), r.Repo, 3); err != nil || len(got) != 3 || got[2].Name != "v2" {
		t.Errorf("Tags of three = %v, %v", got, err)
	}
	if _, err := p.Tags(t.Context(), r.Missing, 100); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("Tags of a repository out of reach = %v", err)
	}
	none := r.Repo
	none.Integration = nil
	if _, err := p.Tags(t.Context(), none, 100); !errors.Is(err, port.ErrNoIntegration) {
		t.Errorf("Tags through no integration = %v", err)
	}
}

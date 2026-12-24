package github_test

import (
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/vcs/githubfake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port/sourcetest"
)

func TestUnitTags(t *testing.T) {
	l := newLab(t)
	repo := l.fake.Repo("acme", "infra")
	sourcetest.Tags(t, l.gh, l.repo, func(name, commit string) { repo.Tag(name, commit, name) })
	l.fake.Fail(githubfake.RateLimited, time.Hour)
	if _, err := l.gh.Tags(t.Context(), l.repo.Repo, 100); !isRateLimited(err) {
		t.Errorf("Tags over the rate limit = %v", err)
	}
}

func isRateLimited(err error) bool {
	_, ok := errors.AsType[*port.RateLimited](err)
	return ok
}

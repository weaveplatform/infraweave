package azuredevops_test

import (
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/vcs/adapters/azuredevops/azuredevopsfake"
	"github.com/weaveplatform/infraweave/internal/vcs/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/core/port/sourcetest"
)

func TestUnitTags(t *testing.T) {
	l := newLab(t)
	repo := l.fake.Repo("Platform", "infra")
	sourcetest.Tags(t, l.az, l.repo, func(name, commit string) { repo.Tag(name, commit, name) })
	l.fake.Fail(azuredevopsfake.RateLimited, time.Hour)
	if _, err := l.az.Tags(t.Context(), l.repo.Repo, 100); !isRateLimited(err) {
		t.Errorf("Tags over the rate limit = %v", err)
	}
}

func isRateLimited(err error) bool {
	_, ok := errors.AsType[*port.RateLimited](err)
	return ok
}

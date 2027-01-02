package bitbucketcloud_test

import (
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/vcs/adapters/bitbucketcloud/bitbucketcloudfake"
	"github.com/weaveplatform/infraweave/internal/vcs/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/core/port/sourcetest"
)

func TestUnitTags(t *testing.T) {
	l := newLab(t)
	repo := l.fake.Repo("acme", "infra")
	sourcetest.Tags(t, l.bb, l.repo, func(name, commit string) { repo.Tag(name, commit, name) })
	l.fake.Fail(bitbucketcloudfake.RateLimited, time.Hour)
	if _, err := l.bb.Tags(t.Context(), l.repo.Repo, 100); !isRateLimited(err) {
		t.Errorf("Tags over the rate limit = %v", err)
	}
}

func isRateLimited(err error) bool {
	_, ok := errors.AsType[*port.RateLimited](err)
	return ok
}

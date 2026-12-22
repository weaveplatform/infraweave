package gitlab_test

import (
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/vcs/gitlabfake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/gitlab"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// TestUnitMintFreeTier checks that a project under a GitLab.com namespace
// on Free mints no token and is ErrFreeTier, which the run is lent the
// integration's token for, rather than ErrCannotMint.
func TestUnitMintFreeTier(t *testing.T) {
	l := newLab(t)
	l.fake.Subscribe("acme", "free")
	_, err := l.gl.Mint(t.Context(), l.repo.Repo, "infraweave-run-1", time.Now().Add(36*time.Hour))
	if !errors.Is(err, gitlab.ErrFreeTier) || !errors.Is(err, port.ErrCannotMint) ||
		errors.Is(err, gitlab.ErrCannotMint) {
		t.Fatalf("minting on GitLab.com Free = %v", err)
	}
	if got := l.fake.Minted(); len(got) != 0 {
		t.Errorf("minted = %+v", got)
	}
}

// TestUnitMintPaidTier checks that a project under a GitLab.com namespace
// on Premium or Ultimate mints its token, and that a refusal there is
// ErrCannotMint, not ErrFreeTier.
func TestUnitMintPaidTier(t *testing.T) {
	for _, plan := range []string{"premium", "ultimate", "ultimate_trial"} {
		t.Run(plan, func(t *testing.T) {
			l := newLab(t)
			l.fake.Subscribe("acme", plan)
			expires := time.Now().Add(36 * time.Hour)
			c, err := l.gl.Mint(t.Context(), l.repo.Repo, "infraweave-run-1", expires)
			if err != nil || c.ID == "" {
				t.Fatalf("minting on GitLab.com %s = %+v, %v", plan, c, err)
			}
			l.fake.AddMember("acme/platform", "infra", "group_7_bot", gitlabfake.Maintainer)
			bot := integrationOf(l.fake.AddBotToken("group_7_bot", "api"), l.srv.URL)
			repo := l.repo.Repo
			repo.Integration = &bot
			_, err = l.gl.Mint(t.Context(), repo, "run", expires)
			if !errors.Is(err, gitlab.ErrCannotMint) || errors.Is(err, gitlab.ErrFreeTier) {
				t.Errorf("a refusal on GitLab.com %s = %v", plan, err)
			}
		})
	}
}

package github_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/vcs/githubfake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/github"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

func TestUnitAnAnnotatedTagPushResolvesItsCommit(t *testing.T) {
	l := newLab(t)
	// The tag's name moves on after the push, which the answer ignores.
	l.fake.Repo("acme", "infra").Tag("v2", l.repo.Head, "later")
	got, err := l.gh.ResolveTag(t.Context(), l.repo.Repo, l.repo.TagObject)
	if err != nil || got.Hash != l.repo.Tagged || got.Message != "first" || got.Tag != "" {
		t.Fatalf("ResolveTag(tag object) = %+v, %v", got, err)
	}
	if _, err := l.gh.ResolveRef(t.Context(), l.repo.Repo, l.repo.TagObject); !errors.Is(err, port.ErrNotFound) {
		t.Fatalf("the fake resolves a tag object as a commit, which GitHub refuses: %v", err)
	}
	if got, err := l.gh.ResolveTag(t.Context(), l.repo.Repo, l.repo.Head); err != nil || got.Hash != l.repo.Head {
		t.Fatalf("ResolveTag(lightweight tag) = %+v, %v", got, err)
	}
}

func TestUnitAnUnresolvableTagHeadIsRefused(t *testing.T) {
	l := newLab(t)
	for name, c := range map[string]struct {
		repo port.Repository
		head string
		want error
	}{
		"an unknown object":     {l.repo.Repo, strings.Repeat("f", 40), port.ErrNotFound},
		"an unknown repository": {l.repo.Missing, l.repo.TagObject, port.ErrNotFound},
		"a tag's name":          {l.repo.Repo, "v1", kernel.ErrUnavailable},
	} {
		if _, err := l.gh.ResolveTag(t.Context(), c.repo, c.head); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	l.fake.Fail(githubfake.ServerError, 0)
	if _, err := l.gh.ResolveTag(t.Context(), l.repo.Repo, l.repo.TagObject); err == nil || errors.Is(err, port.ErrNotFound) {
		t.Errorf("a failed lookup = %v", err)
	}
}

func TestUnitATagChainEndsAtACommitOrIsRefused(t *testing.T) {
	outer := strings.Repeat("a", 40)
	for name, c := range map[string]struct {
		answer func(l *lab, head string, call int) (sha, target, kind string)
		ok     bool
	}{
		"a tag of a tag": {func(l *lab, _ string, _ int) (string, string, string) { return outer, l.repo.TagObject, "tag" }, true},
		"another object": {func(l *lab, _ string, _ int) (string, string, string) { return l.repo.Head, l.repo.Tagged, "commit" }, false},
		"no target":      {func(_ *lab, head string, _ int) (string, string, string) { return head, "", "commit" }, false},
		"a tree":         {func(l *lab, head string, _ int) (string, string, string) { return head, l.repo.Tagged, "tree" }, false},
		"an endless chain": {func(_ *lab, head string, call int) (string, string, string) {
			return head, fmt.Sprintf("%040x", call+1), "tag"
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			calls := 0
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, head, ok := strings.Cut(r.URL.Path, "/git/tags/")
				if !ok || head == l.repo.TagObject {
					l.fake.Handler().ServeHTTP(w, r)
					return
				}
				calls++
				sha, target, kind := c.answer(l, head, calls)
				w.Header().Set("Content-Type", "application/json")
				if err := json.NewEncoder(w).Encode(map[string]any{"sha": sha, "object": map[string]string{"sha": target, "type": kind}}); err != nil {
					t.Error(err)
				}
			})
			got, err := github.NewOver(memory{h}).ResolveTag(t.Context(), l.repo.Repo, outer)
			if c.ok && (err != nil || got.Hash != l.repo.Tagged) || !c.ok && !errors.Is(err, kernel.ErrUnavailable) {
				t.Fatalf("ResolveTag = %+v, %v", got, err)
			}
		})
	}
}

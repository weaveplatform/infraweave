package vcs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// tagSteps change a GitLab project's tags and read the ones a stack or a
// module lists.
type tagSteps struct {
	w      *harness.World
	gitlab *gitlabSteps
	hooks  *gitlabWebhookSteps
}

func (s *tagSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the GitLab project "([^"]+)" has the tag "([^"]+)" on "(\w+)"$`, s.tag)
	sc.Step(`^GitLab deletes the tag "([^"]+)" of the project "([^"]+)" on "(\w+)" in delivery "(\w+)" for integration "(\w+)" through ([AB])$`, s.untag)
	sc.Step(`^token "(\w+)" eventually reads the repository tags "([^"]*)" of the (stack|module) "([^"]+)" through ([AB])$`, s.eventually)
}

func (s *tagSteps) tag(project, tag, commit string) error {
	namespace, name, err := s.gitlab.split(project)
	if err != nil {
		return err
	}
	s.gitlab.fake.Repo(namespace, name).Tag(tag, s.w.IDs[commit], tag)
	return nil
}

func (s *tagSteps) untag(ctx context.Context, tag, project, commit, name, integration, replica string) error {
	namespace, repository, err := s.gitlab.split(project)
	if err != nil {
		return err
	}
	s.gitlab.fake.Repo(namespace, repository).DeleteTag(tag)
	delivery, err := s.gitlab.fake.TagWebhook(namespace, repository, tag, s.w.IDs[commit], strings.Repeat("0", 40))
	if err != nil {
		return fmt.Errorf("tag deletion fixture: %w", err)
	}
	delivery.ID = kernel.NewULID().UUID()
	s.hooks.deliveries[name] = delivery
	return s.hooks.sendDelivery(ctx, integration, replica, s.hooks.secret.Reveal(), delivery)
}

func (s *tagSteps) eventually(ctx context.Context, token, tags, kind, id, replica string) error {
	want := []string{}
	if tags != "" {
		want = strings.Split(tags, ", ")
	}
	return deps.Eventually(ctx, "the repository tags of "+kind+" "+id, func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, "/api/v1/"+kind+"s/"+id, nil)
		if err != nil {
			return false, err //nolint:wrapcheck // the harness names the request
		}
		var v struct {
			RepositoryTags []string `json:"repositoryTags"`
		}
		if r.Status != http.StatusOK || json.Unmarshal(r.Body, &v) != nil || !slices.Equal(v.RepositoryTags, want) {
			return false, fmt.Errorf("%w: %s %s lists the tags %v: %d", harness.ErrStep, kind, id, v.RepositoryTags, r.Status)
		}
		return true, nil
	})
}

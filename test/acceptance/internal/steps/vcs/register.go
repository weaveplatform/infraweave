package vcs

import (
	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// Register registers the vcs area's steps on sc, each step group sharing
// the scenario's World w. Each provider's steps are also one of w.Fakes,
// which starts the stand-in the scenario's tags name before its servers.
func Register(sc *godog.ScenarioContext, w *harness.World) {
	git := &giteaSteps{w: w}
	sources := &sourceSteps{w: w, gitea: git}
	github := &githubSteps{w: w}
	gitlab := &gitlabSteps{w: w}
	bitbucketCloud := &bitbucketCloudSteps{w: w}
	bitbucketDC := &bitbucketDCSteps{w: w}
	azureDevOps := &azureDevOpsSteps{w: w}
	lab := &labSteps{w: w}
	w.Fakes = append(w.Fakes, git, github, gitlab, bitbucketCloud, bitbucketDC, azureDevOps, lab)
	sources.register(sc)
	github.register(sc)
	gitlab.register(sc)
	bitbucketCloud.register(sc)
	bitbucketDC.register(sc)
	azureDevOps.register(sc)
	lab.register(sc)
	(&vcsSteps{w: w}).register(sc)
	registerAccountSteps(sc, w)
	(&webhookSteps{w: w}).register(sc)
	gitlabHooks := &gitlabWebhookSteps{w: w, provider: gitlab}
	gitlabHooks.register(sc)
	(&deliverySteps{w: w, gitlab: gitlab, hooks: gitlabHooks}).register(sc)
	(&pushSteps{w: w, gitlab: gitlab, hooks: gitlabHooks}).register(sc)
	(&ignoredSteps{w: w, gitlab: gitlab, hooks: gitlabHooks}).register(sc)
	(&tagSteps{w: w, gitlab: gitlab, hooks: gitlabHooks}).register(sc)
	(&pullRequestSteps{w: w, gitlab: gitlab, hooks: gitlabHooks}).register(sc)
	(&bitbucketWebhookSteps{w: w, cloud: bitbucketCloud, dc: bitbucketDC}).register(sc)
	registerOptionSteps(sc, w)
	registerPushLimitSteps(sc, w)
	(&webhookControlSteps{w: w, gitlab: gitlab, cloud: bitbucketCloud, dc: bitbucketDC, azure: azureDevOps, github: github}).register(sc)
	(&githubWebhookSteps{w: w, github: github}).register(sc)
	(&azureWebhookSteps{w: w, azure: azureDevOps}).register(sc)
	(&deploymentSteps{w: w, github: github, gitlab: gitlab}).register(sc)
	checks := &checkSteps{w: w, github: github, gitlab: gitlab, cloud: bitbucketCloud, dc: bitbucketDC, azure: azureDevOps}
	checks.register(sc)
	(&checkActionSteps{w: w, github: github, checks: checks}).register(sc)
	comments := &commentSteps{w: w, github: github, gitlab: gitlab, peers: &checkSteps{w: w, cloud: bitbucketCloud, dc: bitbucketDC, azure: azureDevOps}}
	comments.register(sc)
	(&eventSteps{comments: comments}).register(sc)
	(&repositoryLifecycleSteps{w: w, github: github, gitlab: gitlab, hooks: gitlabHooks}).register(sc)
}

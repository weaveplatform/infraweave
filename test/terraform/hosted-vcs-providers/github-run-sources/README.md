# A cloud run's sources repository

The `run-sources` stage of every cloud hosting environment
(`test/lab/hosting-environments/<cloud>/environment.yaml`). A cloud run
applies it once its hosting deployment is ready, before any capability
profile runs, and destroys it first on teardown. It creates one private
repository in the test organization, `infraweave-lab-<owner>-sources`,
which the hosting environment's test GitHub App reaches because the App is
installed on all the organization's repositories.

Each scenario that writes source files pushes them to an orphan branch of
its own in this repository, so a deployed infraweave clones them from
GitHub through the App, never from a container on the runner. The
repository's name is its owner marker: the reaper's GitHub sweeper reads
the owner back from it and deletes a repository whose run is gone.

| Input | Where the run takes it from |
|---|---|
| `organization` | `TF_VAR_organization`, from `LAB_GITHUB_ORGANIZATION` |
| `token` | `TF_VAR_token`, from `LAB_GITHUB_ADMIN_TOKEN` |
| `ownership` | the run's variables file, as for every other stage |

| Output | What reads it |
|---|---|
| `sources` | the deployment manifest's `sources` section: provider, organization, name and HTTPS clone URL |
| `inventory` | teardown, which reads the `github:repository` entry back through the GitHub API until it is absent |

The state is the run's, in the S3 backend infraweave-lab configures at
init under `runs/<owner>/run-sources/`.

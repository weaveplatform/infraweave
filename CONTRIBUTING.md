# Contributing

Thanks for considering a contribution. Please follow the
[code of conduct](CODE_OF_CONDUCT.md) in all interactions.

- **Issues.** File bugs and feature requests with the issue templates.
- **Pull requests.** Titles follow [Conventional Commits](https://www.conventionalcommits.org/)
  (`feat:`, `fix:`, `docs:`, `chore:` …); release-please builds the changelog and
  the version from them, and a check enforces the format.
- **Before pushing,** run `make gate`. CI runs the same targets and the quality
  gate is the required check.
- **Merging** goes through the merge queue on `main`. Once the required
  checks pass on the pull request, a maintainer adds it to the queue;
  dependency pull requests from Dependabot, `deps-refresh.yml` and the
  runner image updates open and wait for a maintainer the same way. The
  queue groups up to three pull requests, runs the full quality gate on
  the merge commit and merges only what passes; a pull request that fails
  there is removed from the queue with the failing check named. The
  queue's ruleset is listed in
  [the test strategy](docs/testing/README.md#repository-settings).

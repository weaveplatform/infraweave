# Contributing

Thanks for considering a contribution. Please follow the
[code of conduct](CODE_OF_CONDUCT.md) in all interactions.

- **Issues.** File bugs and feature requests with the issue templates.
- **Pull requests.** Titles follow [Conventional Commits](https://www.conventionalcommits.org/)
  (`feat:`, `fix:`, `docs:`, `chore:` …); release-please builds the changelog and
  the version from them, and a check enforces the format.
- **Before pushing,** run `make gate`. CI runs the same targets and the quality
  gate is the required check.
- **Merging.** The ruleset requires a branch to be up to date with `main`,
  so a pull request's run tests exactly the tree that lands, and that run
  is the only gating run; there is no merge queue. Once the required
  checks pass, a maintainer merges the pull request by squash; dependency
  pull requests from Dependabot, `deps-refresh.yml` and the runner image
  updates wait for a maintainer the same way. The ruleset is listed in
  [the test strategy](docs/testing/README.md#ruleset).

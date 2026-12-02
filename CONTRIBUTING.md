# Contributing

Thanks for considering a contribution. Please follow the
[code of conduct](CODE_OF_CONDUCT.md) in all interactions.

- **Issues.** File bugs and feature requests with the issue templates.
- **Pull requests.** Titles follow [Conventional Commits](https://www.conventionalcommits.org/)
  (`feat:`, `fix:`, `docs:`, `chore:` …); release-please builds the changelog and
  the version from them, and a check enforces the format.
- **Before pushing,** run `make gate`. CI runs the same targets and the quality
  gate is the required check.
- **Merging** goes through the merge queue on `main`: once the `Quality gate`
  check passes on the pull request, add it to the queue (or turn on
  auto-merge). The queue squashes up to three pull requests into a group,
  runs the full quality gate on the merge commit and merges only what
  passes; a pull request that fails there is removed from the queue with
  the failing check named. The queue's ruleset and the "Allow auto-merge"
  setting are listed in
  [the test strategy](docs/testing/README.md#repository-settings).

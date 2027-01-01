@postgres @vcs
Feature: A stack's tracked commit
  A stack on a raw Git repository keeps its branch's head and the commit
  its runs use. Creating the stack, or changing its repository, branch or
  provider, sets both to the branch's head, set by infraweave. Syncing
  moves both to the head again; setting the current commit pins the
  tracked commit to any commit of the repository, set by the caller, and
  leaves the head where it is. A space writer syncs and sets; a space
  reader is refused, and a stack the caller cannot read answers as one
  that does not exist. A commit the repository lacks is refused at /sha,
  and a repository whose host does not answer is unavailable. The accountAdmin key
  is space-admin on the account's top space; the noRole key holds only the
  bindings a scenario gives it. Stack infra lives in legacy and stack
  hidden in team. A raw Git repository's branches list by its URL.

  The @vcs-provider-integration scenarios run only in the scheduled vcs
  provider integration run, each against the real provider its
  version control provider tag names: a private repository the run
  provisioned and pushed the lab history to, through an integration of
  the run's credentials. A stack on it tracks main's
  head, pins the history's base, and syncs back to the head. Their names
  carry the scenario's prefix and their integrations live in its space, so
  they also run against a deployed server. The GitHub one's integration is
  the account's default, which lives in the top space; its stack names
  no integration, so it reads the default, and the scenario's cleanup
  deletes the stack, then the integration.

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"{prefix}Team","description":"","inheritEntities":true,"parentSpace":"{space}"}' through A
    And the answer's id is the space "team"
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Infra",{infra.source},"space":"legacy"},"manageState":false}' through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Hidden",{infra.source},"space":"{team}"},"manageState":false}' through A

  @op:stackCreate @op:stack @op:stackSyncCommit @op:stackSetCurrentCommit @case:success
  Scenario: A new stack tracks its branch's head, a sync follows a push, and a set pins an earlier commit
    Then token "h" eventually reads the stack "{prefix}infra" tracking the commit kept as "seed" through A
    And the answer's tracked commit was set by infraweave
    When a commit to "main" of "infra" changing "main.tf"
    And the head of "main" of "infra" is kept as "pushed"
    And token "h" sends "POST /api/v1/stacks/{prefix}infra/sync-commit" through B
    Then it answers 200
    And the answer tracks the commit kept as "pushed" at the branch head kept as "pushed"
    And the answer's tracked commit was set by infraweave
    When token "h" sends "POST /api/v1/stacks/{prefix}infra/set-current-commit" with '{"sha":"{seed}"}' through A
    Then it answers 200
    And the answer tracks the commit kept as "seed" at the branch head kept as "pushed"
    And the answer's tracked commit was not set by infraweave
    When token "h" sends "GET /api/v1/stacks/{prefix}infra" through B
    Then the answer tracks the commit kept as "seed" at the branch head kept as "pushed"
    And the accountAdmin account's audit trail holds by the accountAdmin key:
      | action                   | of                  | times |
      | stack.sync_commit        | STACK {prefix}infra | 1     |
      | stack.set_current_commit | STACK {prefix}infra | 1     |

  @op:stackSyncCommit @op:stackSetCurrentCommit @case:denial
  Scenario: A space reader is refused, and a stack the caller cannot read does not exist
    Given the noRole key is space-reader on the space "legacy"
    When token "m" sends "POST /api/v1/stacks/{prefix}infra/sync-commit" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SYNC_COMMIT"'
    When token "m" sends "POST /api/v1/stacks/{prefix}infra/set-current-commit" with '{"sha":"{seed}"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"STACK_SET_CURRENT_COMMIT"'
    When token "m" sends "POST /api/v1/stacks/{prefix}hidden/sync-commit" through A
    Then it answers a 404 problem "not-found"
    When token "m" sends "POST /api/v1/stacks/{prefix}hidden/set-current-commit" with '{"sha":"{seed}"}' through B
    Then it answers a 404 problem "not-found"
    Given the noRole key is space-writer on the space "legacy"
    When token "m" sends "POST /api/v1/stacks/{prefix}infra/sync-commit" through A
    Then it answers 200

  @op:stackSyncCommit @op:stackSetCurrentCommit @case:failure
  Scenario: A commit the repository lacks is refused, and a host that does not answer is unavailable
    When token "h" sends "POST /api/v1/stacks/{prefix}infra/set-current-commit" with '{"sha":"0123456789abcdef0123456789abcdef01234567"}' through A
    Then it answers a 422 problem "validation-failed"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Gone","repository":"gone","branch":"main","provider":"GIT","repositoryURL":"https://127.0.0.1:1/gone.git","space":"legacy"},"manageState":false}' through B
    Then it answers 201
    When token "h" sends "POST /api/v1/stacks/gone/sync-commit" through A
    Then it answers a 503 problem "service-unavailable"
    And the problem's detail names "did not answer"
    When token "h" sends "POST /api/v1/stacks/gone/set-current-commit" with '{"sha":"{seed}"}' through B
    Then it answers a 503 problem "service-unavailable"

  @op:branches @case:success
  Scenario: A user pages a raw Git repository's branches by its URL
    When a commit to "dev" of "infra" changing "dev.tf"
    And token "h" sends "GET /api/v1/branches?provider=GIT&namespace=&repository=infra&repositoryURL={infra.url}&limit=1" through A
    Then it answers 200
    And the answer's items is '["dev"]'
    And the answer's nextCursor is kept as "next"
    When token "h" sends "GET /api/v1/branches?provider=GIT&namespace=&repository=infra&repositoryURL={infra.url}&limit=1&cursor={next}" through B
    Then it answers 200
    And the answer's items is '["main"]'
    And the answer leaves out "nextCursor"

  @vcs-provider-integration @version-control-provider:github @target:deployed
  Scenario: A private stack on GitHub tracks its branch, pins an earlier commit and syncs back
    Given the version control provider's repository
    When token "h" sends "POST /api/v1/github-enterprise-integrations" with '{"apiHost":"{labHost}","appID":"{labUser}","privateKey":"{labKey}","customInput":{"name":"{prefix}Lab App","spaceID":"{top}","isDefault":true}}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Lab","namespace":"{labNamespace}","repository":"{labRepository}","branch":"main","provider":"GITHUB","space":"{team}"},"manageState":false}' through B
    Then it answers 201
    And token "h" eventually reads the stack "{prefix}lab" tracking the commit kept as "labHead" through A
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/set-current-commit" with '{"sha":"{labBase}"}' through B
    Then it answers 200
    And the answer tracks the commit kept as "labBase" at the branch head kept as "labHead"
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/sync-commit" through A
    Then it answers 200
    And the answer tracks the commit kept as "labHead" at the branch head kept as "labHead"

  @vcs-provider-integration @version-control-provider:gitlab @target:deployed
  Scenario: A private stack on GitLab tracks its branch, pins an earlier commit and syncs back
    Given the version control provider's repository
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{labHost}","privateToken":"{labToken}","customInput":{"name":"{prefix}Lab","spaceID":"{space}"}}' through A
    Then it answers 201
    And the answer's id names "lab"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Lab","namespace":"{labNamespace}","repository":"{labRepository}","branch":"main","provider":"GITLAB","vcsIntegrationId":"{lab}","space":"{team}"},"manageState":false}' through B
    Then it answers 201
    And token "h" eventually reads the stack "{prefix}lab" tracking the commit kept as "labHead" through A
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/set-current-commit" with '{"sha":"{labBase}"}' through B
    Then it answers 200
    And the answer tracks the commit kept as "labBase" at the branch head kept as "labHead"
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/sync-commit" through A
    Then it answers 200
    And the answer tracks the commit kept as "labHead" at the branch head kept as "labHead"

  @vcs-provider-integration @version-control-provider:bitbucket-cloud @target:deployed
  Scenario: A private stack on Bitbucket Cloud tracks its branch, pins an earlier commit and syncs back
    Given the version control provider's repository
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"{labUser}","apiToken":"{labToken}","customInput":{"name":"{prefix}Lab","spaceID":"{space}"}}' through A
    Then it answers 201
    And the answer's id names "lab"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Lab","namespace":"{labNamespace}","repository":"{labRepository}","branch":"main","provider":"BITBUCKET_CLOUD","vcsIntegrationId":"{lab}","space":"{team}"},"manageState":false}' through B
    Then it answers 201
    And token "h" eventually reads the stack "{prefix}lab" tracking the commit kept as "labHead" through A
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/set-current-commit" with '{"sha":"{labBase}"}' through B
    Then it answers 200
    And the answer tracks the commit kept as "labBase" at the branch head kept as "labHead"
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/sync-commit" through A
    Then it answers 200
    And the answer tracks the commit kept as "labHead" at the branch head kept as "labHead"

  @vcs-provider-integration @version-control-provider:bitbucket-data-center @target:deployed
  Scenario: A private stack on Bitbucket Data Center tracks its branch, pins an earlier commit and syncs back
    Given the version control provider's repository
    When token "h" sends "POST /api/v1/bitbucket-datacenter-integrations" with '{"apiHost":"{labHost}","userFacingHost":"{labHost}","accessToken":"{labToken}","username":"{labUser}","customInput":{"name":"{prefix}Lab","spaceID":"{space}"}}' through A
    Then it answers 201
    And the answer's id names "lab"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Lab","namespace":"{labNamespace}","repository":"{labRepository}","branch":"main","provider":"BITBUCKET_DATACENTER","vcsIntegrationId":"{lab}","space":"{team}"},"manageState":false}' through B
    Then it answers 201
    And token "h" eventually reads the stack "{prefix}lab" tracking the commit kept as "labHead" through A
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/set-current-commit" with '{"sha":"{labBase}"}' through B
    Then it answers 200
    And the answer tracks the commit kept as "labBase" at the branch head kept as "labHead"
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/sync-commit" through A
    Then it answers 200
    And the answer tracks the commit kept as "labHead" at the branch head kept as "labHead"

  @vcs-provider-integration @version-control-provider:azure-devops @target:deployed
  Scenario: A private stack on Azure DevOps tracks its branch, pins an earlier commit and syncs back
    Given the version control provider's repository
    When token "h" sends "POST /api/v1/azure-dev-ops-repo-integrations" with '{"organizationURL":"{labHost}","personalAccessToken":"{labToken}","accessibleProjects":["{labNamespace}"],"customInput":{"name":"{prefix}Lab","spaceID":"{space}"}}' through A
    Then it answers 201
    And the answer's id names "lab"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Lab","namespace":"{labNamespace}","repository":"{labRepository}","branch":"main","provider":"AZURE_DEVOPS","vcsIntegrationId":"{lab}","space":"{team}"},"manageState":false}' through B
    Then it answers 201
    And token "h" eventually reads the stack "{prefix}lab" tracking the commit kept as "labHead" through A
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/set-current-commit" with '{"sha":"{labBase}"}' through B
    Then it answers 200
    And the answer tracks the commit kept as "labBase" at the branch head kept as "labHead"
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/sync-commit" through A
    Then it answers 200
    And the answer tracks the commit kept as "labHead" at the branch head kept as "labHead"

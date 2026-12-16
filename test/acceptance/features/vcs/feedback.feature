@postgres @objectstore @github @gitlab @bitbucket-cloud @bitbucket-data-center @azure-devops @docker
Feature: Repository runs report native checks and deployments
  Real launchers plan and apply the pinned Terraform and OpenTofu releases.
  The event sink and durable VCS jobs report historical run states through
  the providers' native APIs. Proposed and no-change runs create no deployment.
  ref: decision 0012
  ref: decision 0016

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database, with an operator key
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And token "h" eventually reads the OpenTofu versions through B as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Builders","space":"{space}","certificateSigningRequest":"{csr}"}' through A
    And it answers 201
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B

  @terraform @case:checkout-label @terraform-vcs
  Scenario Outline: The checkout label preserves the integration source behavior when useGitCheckout is false
    Given a "GitLab" check stack "infra" using "terraform" with mode "INDIVIDUAL" and options '{}'
    When token "h" sends "GET /api/v1/gitlab-integrations/{checkIntegration}" through A
    Then it answers 200
    And the answer's useGitCheckout is 'false'
    When token "h" sends "PATCH /api/v1/stacks/infra" with '{"labels":<labels>}' through B
    Then it answers 200
    And the check repository holds authenticated uploads
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{checkCommit}"}' through A
    Then it answers 200
    And the answer's id names "checkout"
    And the check repository has a held authenticated upload
    When the check repository releases authenticated uploads
    Then token "h" eventually reads the run "checkout" in the state "FINISHED" through B
    And check events for run "checkout" have settled

    Examples:
      | labels                          |
      | []                              |
      | ["feature:enable_git_checkout"] |

  Scenario Outline: A recovered native deployment follows confirmation and apply while excluded runs stay silent
    Given a "<provider>" deployment stack "infra" using "<vendor>" with labels '[]'
    And the "<provider>" deployment API loses its next successful create response
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    Then it answers 200
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And the "<provider>" deployment for run "run" on commit "seed" in environment "infraweave/infra" has statuses "<pending>"
    And a deployment report for run "run" succeeded after retry
    And the launcher "l" is killed
    And the relay holds the state backend's writes
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then it answers 200
    And deployment events for run "run" have settled
    And the "<provider>" deployment for run "run" on commit "seed" in environment "infraweave/infra" has statuses "<queued>"
    When the launcher "l" starts again and resumes its worker
    Then token "h" eventually reads the run "run" in the state "APPLYING" through B
    And the relay holds 1 write of the state of the run "run"
    And deployment events for run "run" have settled
    And the "<provider>" deployment for run "run" on commit "seed" in environment "infraweave/infra" has statuses "<applying>"
    When the relay releases the state backend's writes
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And deployment events for run "run" have settled
    And the "<provider>" deployment for run "run" on commit "seed" in environment "infraweave/infra" has statuses "<success>"
    And the "<provider>" repository has exactly 1 native deployments and 1 environments
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    Then it answers 200
    And the answer's id names "unchanged"
    And token "h" eventually reads the run "unchanged" in the state "FINISHED" through A
    And deployment events for run "unchanged" have settled
    And the "<provider>" repository has exactly 1 native deployments and 1 environments
    When the deployment repository changes its resource input to "two" as commit "changed"
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{changed}"}' through A
    Then it answers 200
    And the answer's id names "proposed"
    And token "h" eventually reads the run "proposed" in the state "FINISHED" through B
    And deployment events for run "proposed" have settled
    And the "<provider>" repository has exactly 1 native deployments and 1 environments
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{changed}"}' through B
    Then it answers 200
    And the answer's id names "discarded"
    And token "h" eventually reads the run "discarded" in the state "UNCONFIRMED" through A
    And the "<provider>" deployment for run "discarded" on commit "changed" in environment "infraweave/infra" has statuses "<pending>"
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{discarded}"}' through A
    Then it answers 200
    And token "h" eventually reads the run "discarded" in the state "DISCARDED" through B
    And deployment events for run "discarded" have settled
    And the "<provider>" deployment for run "discarded" on commit "changed" in environment "infraweave/infra" has statuses "<discarded>"
    And the "<provider>" repository has exactly 2 native deployments and 1 environments

    @terraform @terraform-vcs
    Examples:
      | provider | vendor    | pending | queued          | applying                     | success                              | discarded         |
      | GitHub   | terraform | pending | pending, queued | pending, queued, in_progress  | pending, queued, in_progress, success | pending, failure  |
      | GitLab   | terraform | running | running         | running                      | running, success                     | running, canceled |

    @tofu
    Examples:
      | provider | vendor   | pending | queued          | applying                     | success                              | discarded         |
      | GitHub   | opentofu | pending | pending, queued | pending, queued, in_progress  | pending, queued, in_progress, success | pending, failure  |
      | GitLab   | opentofu | running | running         | running                      | running, success                     | running, canceled |

  Scenario Outline: GitHub environment labels override the name or disable deployment reporting
    Given a "GitHub" deployment stack "overridden" using "<vendor>" with labels '["ghenv:prod"]'
    When token "h" sends "POST /api/v1/stacks/overridden/runs" with '{"commitSha":"{seed}"}' through A
    Then it answers 200
    And the answer's id names "overridden"
    And token "h" eventually reads the run "overridden" in the state "UNCONFIRMED" through B
    And the "GitHub" deployment for run "overridden" on commit "seed" in environment "prod" has statuses "pending"
    When token "h" sends "POST /api/v1/stacks/overridden/runs/discard" with '{"run":"{overridden}"}' through A
    Then it answers 200
    And token "h" eventually reads the run "overridden" in the state "DISCARDED" through B
    And deployment events for run "overridden" have settled
    And the "GitHub" deployment for run "overridden" on commit "seed" in environment "prod" has statuses "pending, failure"
    Given a "GitHub" deployment stack "disabled" using "<vendor>" with labels '["ghenv:-"]'
    When token "h" sends "POST /api/v1/stacks/disabled/runs" with '{"commitSha":"{seed}"}' through B
    Then it answers 200
    And the answer's id names "disabled"
    And token "h" eventually reads the run "disabled" in the state "UNCONFIRMED" through A
    And deployment events for run "disabled" have settled
    And the "GitHub" repository has exactly 1 native deployments and 1 environments

    @terraform @terraform-vcs
    Examples:
      | vendor    |
      | terraform |

    @tofu
    Examples:
      | vendor   |
      | opentofu |

  # ref: decisions 0011, 0012 D10/D11/DV047, 0015, 0016 and 0021
  Scenario Outline: Native individual checks follow real proposed and tracked plans and honor both options
    Given a "<provider>" check stack "infra" using "<vendor>" with mode "INDIVIDUAL" and options '{}'
    And the launcher "l" is killed
    And the check repository holds authenticated uploads
    And the check repository loses its next successful check response
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{checkCommit}"}' through A
    Then it answers 200
    And the answer's id names "checkRun"
    And the "<provider>" check "infraweave/infra" for run "checkRun" on commit "checkCommit" has states "<queued>"
    And a check report "infraweave/infra" for run "checkRun" succeeded after retry
    When the launcher "l" starts again and resumes its worker
    Then the check repository has a held authenticated upload
    And the "<provider>" check "infraweave/infra" for run "checkRun" on commit "checkCommit" has states "<progress>"
    When the check repository releases authenticated uploads
    Then token "h" eventually reads the run "checkRun" in the state "FINISHED" through B
    And check events for run "checkRun" have settled
    And the "<provider>" check "infraweave/infra" for run "checkRun" on commit "checkCommit" has states "<success>"
    And the check "infraweave/infra" for run "checkRun" and stack "infra" has summary containing "1 added"
    When the launcher "l" is killed
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{checkCommit}"}' through B
    Then it answers 200
    And the answer's id names "trackedCheck"
    And the "<provider>" check "infraweave/infra/tracked" for run "trackedCheck" on commit "checkCommit" has states "<queued>"
    When the launcher "l" starts again and resumes its worker
    Then token "h" eventually reads the run "trackedCheck" in the state "UNCONFIRMED" through A
    And the "<provider>" check "infraweave/infra/tracked" for run "trackedCheck" on commit "checkCommit" has states "<progress>"
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{trackedCheck}"}' through A
    Then it answers 200
    And token "h" eventually reads the run "trackedCheck" in the state "FINISHED" through B
    And check events for run "trackedCheck" have settled
    And the "<provider>" check "infraweave/infra/tracked" for run "trackedCheck" on commit "checkCommit" has states "<success>"
    When the check integration uses mode "INDIVIDUAL" and options '{"individualSkipUnchanged":true}'
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{checkCommit}"}' through A
    Then it answers 200
    And the answer's id names "unchangedCheck"
    And token "h" eventually reads the run "unchangedCheck" in the state "FINISHED" through B
    And check events for run "unchangedCheck" have settled
    And no native check belongs to run "unchangedCheck"
    When the check integration uses mode "INDIVIDUAL" and options '{"individualFailuresOnly":true}'
    And the check repository changes to a failing configuration as commit "checkFailure"
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{checkFailure}"}' through B
    Then it answers 200
    And the answer's id names "failedCheck"
    And token "h" eventually reads the run "failedCheck" in the state "FAILED" through A
    And check events for run "failedCheck" have settled
    And the "<provider>" check "infraweave/infra" for run "failedCheck" on commit "checkFailure" has states "<failure>"

    @terraform @terraform-vcs
    Examples:
      | provider        | vendor    | queued     | progress              | success                           | failure |
      | GitHub          | terraform | queued     | queued, in_progress   | queued, in_progress, success      | failure |
      | GitLab          | terraform | pending    | pending, running      | pending, running, success         | failed  |
      | Bitbucket Cloud | terraform | INPROGRESS | INPROGRESS            | INPROGRESS, SUCCESSFUL            | FAILED  |
      | Bitbucket DC    | terraform | INPROGRESS | INPROGRESS            | INPROGRESS, SUCCESSFUL            | FAILED  |
      | Azure DevOps    | terraform | pending    | pending               | pending, succeeded                | failed  |

    @tofu
    Examples:
      | provider | vendor   | queued  | progress         | success                   | failure |
      | GitLab   | opentofu | pending | pending, running | pending, running, success | failed  |

  # ref: decisions 0012 D11/DV047, 0015 and 0016
  Scenario Outline: Aggregates summarize both real stack outcomes and conclude absent kinds without individual checks
    Given a "<provider>" check stack "healthy" using "terraform" with mode "AGGREGATED" and options '{}'
    And a "<provider>" check stack "broken" using "terraform" with mode "AGGREGATED" and options '{}'
    And the check stack "broken" fails before planning
    When token "h" sends "POST /api/v1/stacks/healthy/runs" with '{"runType":"PROPOSED","commitSha":"{checkCommit}"}' through A
    Then it answers 200
    And the answer's id names "healthyCheck"
    When token "h" sends "POST /api/v1/stacks/broken/runs" with '{"runType":"PROPOSED","commitSha":"{checkCommit}"}' through B
    Then it answers 200
    And the answer's id names "brokenCheck"
    And token "h" eventually reads the run "healthyCheck" in the state "FINISHED" through A
    And token "h" eventually reads the run "brokenCheck" in the state "FAILED" through B
    And check events for run "healthyCheck" have settled
    And check events for run "brokenCheck" have settled
    And the check repository contains a "infraweave/proposed" check in native state "<failure>" with summary containing "healthy: FINISHED"
    And the check repository contains a "infraweave/proposed" check in native state "<failure>" with summary containing "broken: FAILED"
    And the check repository contains a "infraweave/tracked" check in native state "<skipped>" with summary containing "0 runs"
    And the check repository contains a "infraweave/modules" check in native state "<skipped>" with summary containing "0 runs"
    And the check repository contains no check named "infraweave/healthy"
    And the check repository contains no check named "infraweave/broken"

    @terraform @terraform-vcs
    Examples:
      | provider        | failure | skipped       |
      | GitHub          | failure | skipped       |
      | GitLab          | failed  | skipped       |
      | Bitbucket Cloud | FAILED  | SUCCESSFUL    |
      | Bitbucket DC    | FAILED  | SUCCESSFUL    |
      | Azure DevOps    | failed  | notApplicable |

  # ref: decision 0012 D10/D11/DV047 and decision 0016
  @terraform @terraform-vcs
  Scenario: GitHub ALL exposes per-run checks and promotion actions beside shared aggregates
    Given a "GitHub" check stack "infra" using "terraform" with mode "ALL" and options '{}'
    And the check stack "infra" sets GitHub promotion to "false"
    And the launcher "l" is killed
    And the check repository holds authenticated uploads
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{checkCommit}"}' through A
    Then it answers 200
    And the answer's id names "actionCheck"
    And the GitHub check "infraweave/infra" for run "actionCheck" has actions ""
    When the check stack "infra" sets GitHub promotion to "true"
    And the launcher "l" starts again and resumes its worker
    Then the check repository has a held authenticated upload
    And the GitHub check "infraweave/infra" for run "actionCheck" has actions "preview, deploy"
    When the check repository releases authenticated uploads
    Then token "h" eventually reads the run "actionCheck" in the state "FINISHED" through B
    And check events for run "actionCheck" have settled
    And the check repository contains a "infraweave/proposed" check in native state "success" with summary containing "infra: FINISHED"
    And the GitHub check "infraweave/infra" for run "actionCheck" has actions "preview, deploy"
    When the check stack "infra" sets GitHub promotion to "false"
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{checkCommit}"}' through B
    Then it answers 200
    And the answer's id names "noActions"
    And token "h" eventually reads the run "noActions" in the state "FINISHED" through A
    And check events for run "noActions" have settled
    And the GitHub check "infraweave/infra" for run "noActions" has actions ""

  # ref: decisions 0012 D9/D11/D18 and 0016
  @terraform @terraform-vcs
  Scenario: A real GitLab push posts the admitted run and failed checks for every capped stack
    Given a "GitLab" check stack "first" using "terraform" with mode "INDIVIDUAL" and options '{}'
    And a "GitLab" check stack "second" using "terraform" with mode "INDIVIDUAL" and options '{}'
    And a "GitLab" check stack "third" using "terraform" with mode "INDIVIDUAL" and options '{}'
    And token "h" sends "POST /api/v1/account/update-vcs-event-triggered-runs-limit" with '{"limit":1}' through B
    And it answers 200
    When GitLab pushes a changed commit to the check repository
    Then the check push's tracked run is kept as "pushCheck"
    And token "h" eventually reads the run "pushCheck" in the state "UNCONFIRMED" through A
    And the check push records 2 native cap failures naming limit 1
    When token "h" sends "POST /api/v1/stacks/{checkPushStack}/runs/discard" with '{"run":"{pushCheck}"}' through B
    Then it answers 200
    And token "h" eventually reads the run "pushCheck" in the state "DISCARDED" through A
    And check events for run "pushCheck" have settled
  @case:plan-comments
  Scenario Outline: Labelled plans recover one masked comment per run and follow current shared heads
    Given a "<provider>" plan-comment stack "infra" using "<vendor>" with labels '["feature:add_plan_pr_comment"]'
    And the comment fixture sends shared, moved and closed requests through A
    And the comment API loses its next successful create response
    When a real "PROPOSED" plan of comment stack "infra" is run as "first" with "masked" output through A
    Then token "h" eventually reads the run "first" in the state "FINISHED" through B
    And comment events for run "first" have settled
    And a comment report for run "first" recovered after a lost create
    And run "first" has one masked native plan comment on each request "12, 13"
    And run "first" has a native plan comment result "FINISHED" on request 12
    And comment requests "14, 15" have no native comments
    When comment request 12 moves to another real commit through B
    And a real "TRACKED" plan of comment stack "infra" is run as "second" with "plain" output through B
    Then token "h" eventually reads the run "second" in the state "UNCONFIRMED" through A
    And comment events for run "second" have settled
    And run "second" has a native plan comment result "UNCONFIRMED" on request 13
    And run "second" has no native comment on request 12
    And comment request 13 has 2 comments and its previous plan is "<previous>"
    And comment requests "14, 15" have no native comments
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{second}"}' through A
    Then it answers 200
    And token "h" eventually reads the run "second" in the state "DISCARDED" through B
    And comment events for run "second" have settled
    Given a "<provider>" plan-comment stack "silent" using "<vendor>" with labels '[]'
    When a real "PROPOSED" plan of comment stack "silent" is run as "silent" with "plain" output through A
    Then token "h" eventually reads the run "silent" in the state "FINISHED" through B
    And comment events for run "silent" have settled
    And unlabelled run "silent" has real stored planning output and no native comment
    And comment request 13 has 2 comments and its previous plan is "<previous>"

    @terraform @terraform-vcs
    Examples:
      | provider | vendor    | previous  |
      | GitHub   | terraform | outdated  |
      | GitLab   | terraform | unchanged |
      | Bitbucket Cloud | terraform | unchanged |
      | Bitbucket DC | terraform | unchanged |
      | Azure DevOps | terraform | unchanged |

    @tofu
    Examples:
      | provider | vendor   | previous  |
      | GitHub   | opentofu | outdated  |
      | GitLab   | opentofu | unchanged |

  @case:plan-comments
  Scenario Outline: An oversized stored planning log keeps its exact tail within the native comment budget
    Given a "<provider>" plan-comment stack "infra" using "<vendor>" with labels '["feature:add_plan_pr_comment"]'
    And the comment fixture opens request 12 at the current head through A
    When a real "PROPOSED" plan of comment stack "infra" is run as "large" with "oversized" output through B
    Then token "h" eventually reads the run "large" in the state "FINISHED" through A
    And comment events for run "large" have settled
    And run "large" has a native plan comment result "FINISHED" on request 12
    And run "large" has an oversized native comment tail on request 12

    @terraform @terraform-vcs
    Examples:
      | provider | vendor    |
      | GitHub   | terraform |
      | GitLab   | terraform |

    @tofu
    Examples:
      | provider | vendor   |
      | GitHub   | opentofu |
      | GitLab   | opentofu |

  # ref: decision 0012 D10/D24, HOOK-17
  @case:check-actions @case:success
  Scenario Outline: Signed GitHub check buttons create fresh runs without promoting source pointers
    Given a recorded GitHub action check on "<host>" using "<vendor>"
    And the action sender has repository permission "write"
    When the recorded check sends action "preview" as delivery "previewOne" through A
    Then it answers 202
    And action delivery "previewOne" creates one fresh "PROPOSED" run kept as "buttonRunOne"
    And token "h" eventually reads the run "buttonRunOne" in the state "FINISHED" through B
    When action delivery "previewOne" is duplicated through B
    Then it answers 200
    And all action deliveries settle without changing the stack's tracked pointers
    When action delivery "previewOne" is replayed through B
    Then it answers 202
    And replayed action delivery "previewOne" retains its successful effect
    When the recorded check sends action "preview" as delivery "previewTwo" through B
    Then it answers 202
    And action delivery "previewTwo" creates one fresh "PROPOSED" run kept as "buttonRunTwo"
    And token "h" eventually reads the run "buttonRunTwo" in the state "FINISHED" through A
    When the recorded check sends action "deploy" as delivery "deployOne" through A
    Then it answers 202
    And action delivery "deployOne" creates one fresh "TRACKED" run kept as "buttonRunThree"
    And token "h" eventually reads the run "buttonRunThree" in the state "UNCONFIRMED" through B
    When action delivery "deployOne" is replayed through A
    Then it answers 202
    And replayed action delivery "deployOne" retains its successful effect
    When token "h" sends "POST /api/v1/stacks/actions/runs/confirm" with '{"run":"{buttonRunThree}"}' through A
    Then it answers 200
    And token "h" eventually reads the run "buttonRunThree" in the state "FINISHED" through B
    And all action deliveries settle without changing the stack's tracked pointers
    And the action source fetched through the configured native GitHub host

    @terraform @provider:github-public @terraform-vcs
    Examples:
      | host   | vendor    |
      | public | terraform |

    @tofu @provider:github-public
    Examples:
      | host   | vendor   |
      | public | opentofu |

    @terraform @terraform-vcs
    Examples:
      | host       | vendor    |
      | enterprise | terraform |

    @tofu
    Examples:
      | host       | vendor   |
      | enterprise | opentofu |

  @case:check-actions @case:failure
  Scenario Outline: Disabled promotion refuses both forged buttons after the check was recorded
    Given a recorded GitHub action check on "<host>" using "terraform"
    And the action sender has repository permission "write"
    And the check stack "actions" sets GitHub promotion to "false"
    When the recorded check sends action "preview" as delivery "disabledPreview" through A
    Then it answers 202
    When the recorded check sends action "deploy" as delivery "disabledDeploy" through B
    Then it answers 202
    And the action deliveries create no run and log refusal "disabled" exactly 2 times
    And the action source fetched through the configured native GitHub host

    @terraform @provider:github-public @terraform-vcs
    Examples:
      | host   |
      | public |

    @terraform @terraform-vcs
    Examples:
      | host       |
      | enterprise |

  @case:check-actions @case:failure
  Scenario Outline: Read-only collaborators cannot deploy a recorded check
    Given a recorded GitHub action check on "<host>" using "opentofu"
    And the action sender has repository permission "read"
    When the recorded check sends action "deploy" as delivery "readOnly" through A
    Then it answers 202
    And the action deliveries create no run and log refusal "insufficient_permission" exactly 1 times
    And the action source fetched through the configured native GitHub host

    @tofu @provider:github-public
    Examples:
      | host   |
      | public |

    @tofu
    Examples:
      | host       |
      | enterprise |

  @case:check-actions @case:failure
  Scenario Outline: A signed external ID cannot reach a foreign or stale stack
    Given a recorded GitHub action check on "<host>" using "terraform"
    And the action sender has repository permission "write"
    When the recorded check sends forged "<target>" action through B
    Then it answers 202
    And the action deliveries create no run and log refusal "invalid_target" exactly 1 times
    And the action source fetched through the configured native GitHub host

    @terraform @provider:github-public @terraform-vcs
    Examples:
      | host   | target            |
      | public | foreign account   |
      | public | other repository  |
      | public | other integration |
      | public | stale external ID |

    @terraform @terraform-vcs
    Examples:
      | host       | target            |
      | enterprise | foreign account   |
      | enterprise | other repository  |
      | enterprise | other integration |
      | enterprise | stale external ID |

  @vcs-provider-integration @terraform @case:success @target:process-only
  Scenario Outline: Real lab plans keep one native comment per run and hide the earlier GitHub plan
    Given a live "<provider>" lab integration and stack with plan comments "enabled"
    When the live lab pushes a "PROPOSED" commit
    Then the live signed push creates exactly one "PROPOSED" run kept as "first"
    When the live lab opens its pull request without another run
    Then the live request has the current pushed head before planning completes
    And the live native check for run "first" is pending before its worker reports
    And token "h" eventually reads the run "first" in the state "FINISHED" through A
    And the live native check for run "first" reaches success in its original resource
    And the live request has exactly one native plan comment for run "first"
    When the live lab pushes a "PROPOSED" commit
    Then the live signed push creates exactly one "PROPOSED" run kept as "second"
    And the live request has the current pushed head before planning completes
    And the live native check for run "second" is pending before its worker reports
    And token "h" eventually reads the run "second" in the state "FINISHED" through B
    And the live native check for run "second" reaches success in its original resource
    And the live request keeps both runs "first" and "second" with its earlier GitHub plan minimized
    And an ordinary live pull request comment is stored and starts no run

    @version-control-provider:github
    Examples: github
      | provider |
      | github |

    @version-control-provider:gitlab
    Examples: gitlab
      | provider |
      | gitlab |

    @version-control-provider:bitbucket-cloud
    Examples: bitbucket-cloud
      | provider |
      | bitbucket-cloud |

    @version-control-provider:bitbucket-data-center
    Examples: bitbucket-data-center
      | provider |
      | bitbucket-data-center |

    @version-control-provider:azure-devops
    Examples: azure-devops
      | provider |
      | azure-devops |

  @vcs-provider-integration @terraform @case:policy-live-exit @target:process-only
  Scenario Outline: Real upstream proposals retain both policy dialects and one native plan comment
    Given a live "<provider>" lab integration and stack with plan comments "enabled"
    And token "h" sends "GET /api/v1/policy-runtime" through A
    And it answers 200
    And the runtime version matches the pinned OPA module
    And token "h" sends "POST /api/v1/policies" with '{"name":"Live push","type":"GIT_PUSH","space":"{space}","engineType":"REGO_V1","body":"package infraweave\npropose if input.push.branch != input.stack.branch\npropose if input.pull_request.action == \"opened\"\nflag contains \"live-push\" if propose\n"}' through A
    And it answers 201
    And the answer's id names "livePush"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{livePush}" through B
    And it answers 200
    And token "h" sends "POST /api/v1/policies" with '{"name":"Live plan V1","type":"PLAN","space":"{space}","engineType":"REGO_V1","body":"package infraweave\nnative if { input.terraform.resource_changes[_].address == \"terraform_data.lab\"; count(input.terraform.terraform_version) > 0 }\nwarn contains \"Review actual live plan V1\" if native\ndeny contains \"Missing actual live plan\" if not native\nflag contains \"live-plan-v1\" if native\n"}' through A
    And it answers 201
    And the answer's id names "livePlanV1"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{livePlanV1}" through B
    And it answers 200
    And token "h" sends "POST /api/v1/policies" with '{"name":"Live plan V0","type":"PLAN","space":"{space}","engineType":"REGO_V0","body":"package infraweave\nimport future.keywords\nnative { input.terraform.resource_changes[_].address == \"terraform_data.lab\"; count(input.terraform.terraform_version) > 0 }\nwarn[\"Review actual live plan V0\"] { native }\ndeny[\"Missing actual live plan\"] { not native }\nflag[\"live-plan-v0\"] { native }\n"}' through A
    And it answers 201
    And the answer's id names "livePlanV0"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{livePlanV0}" through B
    And it answers 200
    When the live lab pushes a "PROPOSED" commit
    Then the live signed push creates exactly one "PROPOSED" run kept as "policyRun"
    When the live lab opens its pull request without another run
    Then the live request has the current pushed head before planning completes
    And the live native check for run "policyRun" is pending before its worker reports
    And token "h" eventually reads the run "policyRun" in the state "FINISHED" through A
    And the answer's PLAN receipt outcomes are "ALLOW, ALLOW"
    And the answer's plan policy outcomes are '[{"deny":[],"warn":["Review actual live plan V0","Review actual live plan V1"]}]'
    And the live run "policyRun" retains these policy owners and receipts:
      | policy     | name         | type     | engine  | outcome | flag         |
      | livePush   | Live push    | GIT_PUSH | REGO_V1 | PUSH    | live-push    |
      | livePlanV0 | Live plan V0 | PLAN     | REGO_V0 | ALLOW   | live-plan-v0 |
      | livePlanV1 | Live plan V1 | PLAN     | REGO_V1 | ALLOW   | live-plan-v1 |
    And the live native check for run "policyRun" reaches success in its original resource
    And the live request has exactly one native plan comment for run "policyRun"

    @version-control-provider:github
    Examples: github
      | provider |
      | github |

    @version-control-provider:gitlab
    Examples: gitlab
      | provider |
      | gitlab |

    @version-control-provider:bitbucket-cloud
    Examples: bitbucket-cloud
      | provider |
      | bitbucket-cloud |

    @version-control-provider:bitbucket-data-center
    Examples: bitbucket-data-center
      | provider |
      | bitbucket-data-center |

    @version-control-provider:azure-devops
    Examples: azure-devops
      | provider |
      | azure-devops |

  @vcs-provider-integration @tofu @case:policy-live-exit @target:process-only
  Scenario Outline: Real upstream replacements discard an OpenTofu plan and trigger an isolated target
    Given a live "<provider>" lab integration and stack with plan comments "disabled"
    And token "h" sends "PATCH /api/v1/stacks/{prefix}lab" with '{"vendorConfig":{"terraform":null,"opentofu":{}}}' through B
    And it answers 200
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Lab target","namespace":"{liveNamespace}","repository":"{liveOther}","branch":"main","provider":"{liveProvider}","space":"{space}","vcsIntegrationId":"{liveIntegration}","workerPool":"{pool}","autodeploy":true,"labels":["ghenv:-","glenv:-"],"vendorConfig":{"opentofu":{}}},"manageState":true}' through A
    And it answers 201
    And the live stack "{prefix}lab-target" has its tracked commit kept as "liveTargetHead"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Live replacement","type":"GIT_PUSH","space":"{space}","engineType":"REGO_V1","body":"package infraweave\ntrack if input.push.branch == input.stack.branch\npriority := \"high\"\ncancel contains run.id if { track; some run in input.in_progress }\nflag contains \"live-push\" if track\n"}' through A
    And it answers 201
    And the answer's id names "livePush"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{livePush}" through B
    And it answers 200
    And token "h" sends "POST /api/v1/policies" with '{"name":"Live OpenTofu plan","type":"PLAN","space":"{space}","engineType":"REGO_V0","body":"package infraweave\nimport future.keywords\nnative { input.opentofu.resource_changes[_].address == \"terraform_data.lab\"; count(input.opentofu.opentofu_version) > 0 }\nwarn[\"Review actual live OpenTofu plan\"] { native }\ndeny[\"Missing actual live OpenTofu plan\"] { not native }\nflag[\"live-plan-v0\"] { native }\n"}' through A
    And it answers 201
    And the answer's id names "livePlanV0"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{livePlanV0}" through B
    And it answers 200
    When the live lab pushes a "TRACKED" commit
    Then the live signed push creates exactly one "TRACKED" run kept as "livePrior"
    And the live native check for run "livePrior" is pending before its worker reports
    And token "h" eventually reads the run "livePrior" in the state "UNCONFIRMED" through B
    And the answer's PLAN receipt outcomes are "ALLOW"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Live terminal target","type":"TRIGGER","space":"{space}","engineType":"REGO_V1","body":"package infraweave\ntrigger contains \"{prefix}lab-target\" if { input.run.id == \"{livePrior}\"; input.run.state == \"DISCARDED\"; \"live-plan-v0\" in input.run.flags; some target in input.stacks; target.id == \"{prefix}lab-target\" }\nflag contains \"live-trigger\" if count(trigger) > 0\n"}' through A
    And it answers 201
    And the answer's id names "liveTrigger"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{liveTrigger}" through B
    And it answers 200
    When the live lab pushes a "TRACKED" commit
    Then the live signed push creates exactly one "TRACKED" run kept as "liveReplacement"
    And run "livePrior" records push cancellation in favor of "liveReplacement" with state "DISCARDED" through A
    And the live native check for run "liveReplacement" is pending before its worker reports
    And token "h" eventually reads the run "liveReplacement" in the state "UNCONFIRMED" through B
    And the answer's priorityPreset is '"high"'
    And the answer's PLAN receipt outcomes are "ALLOW"
    And token "h" eventually reads the single policy-triggered run of stack "{prefix}lab-target" from stack "{prefix}lab" run "livePrior" as "liveChild" through A
    And token "h" eventually reads the run "liveChild" in the state "FINISHED" through B
    And the answer's commit hash is "{liveTargetHead}"
    And the answer's flags is '[]'
    And the answer's triggeredBy is '"policy/{prefix}lab/{livePrior}"'
    And token "h" eventually reads TRIGGER outcomes "TRIGGER" for run "livePrior" through A
    And the live run "livePrior" retains these policy owners and receipts:
      | policy      | name                 | type     | engine  | outcome | flag         |
      | livePush    | Live replacement     | GIT_PUSH | REGO_V1 | PUSH    | live-push    |
      | livePlanV0  | Live OpenTofu plan   | PLAN     | REGO_V0 | ALLOW   | live-plan-v0 |
      | liveTrigger | Live terminal target | TRIGGER  | REGO_V1 | TRIGGER | live-trigger |
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/runs/discard" with '{"run":"{liveReplacement}"}' through B
    Then it answers 200
    And token "h" eventually reads the run "liveReplacement" in the state "DISCARDED" through A
    And check events for run "liveReplacement" have settled

    @version-control-provider:github
    Examples: github
      | provider |
      | github |

    @version-control-provider:gitlab
    Examples: gitlab
      | provider |
      | gitlab |

    @version-control-provider:bitbucket-cloud
    Examples: bitbucket-cloud
      | provider |
      | bitbucket-cloud |

    @version-control-provider:bitbucket-data-center
    Examples: bitbucket-data-center
      | provider |
      | bitbucket-data-center |

    @version-control-provider:azure-devops
    Examples: azure-devops
      | provider |
      | azure-devops |

  @vcs-provider-integration @terraform @case:policy-live-exit @target:process-only
  Scenario Outline: Real upstream edit and revert pushes preserve every touched path
    Given a live "<provider>" lab integration and stack with plan comments "disabled"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Live reverted range","type":"GIT_PUSH","space":"{space}","engineType":"REGO_V1","body":"package infraweave\ncomplete if { input.push.branch == input.stack.branch; count(input.push.commits) == 2; input.push.affected_files == [\"main.tf\"] }\ntrack if complete\nflag contains \"live-range\" if complete\n"}' through A
    And it answers 201
    And the answer's id names "liveRange"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{liveRange}" through B
    And it answers 200
    When the live lab pushes an edit and revert with equal endpoint trees
    Then the live signed push creates exactly one "TRACKED" run kept as "rangeRun"
    And the live native check for run "rangeRun" is pending before its worker reports
    And token "h" eventually reads the run "rangeRun" in the state "FINISHED" through A
    And the live run "rangeRun" retains these policy owners and receipts:
      | policy    | name                | type     | engine  | outcome | flag       |
      | liveRange | Live reverted range | GIT_PUSH | REGO_V1 | PUSH    | live-range |
    And the live native check for run "rangeRun" reaches success in its original resource

    @version-control-provider:github
    Examples: github
      | provider |
      | github |

    @version-control-provider:gitlab
    Examples: gitlab
      | provider |
      | gitlab |

    @version-control-provider:bitbucket-cloud
    Examples: bitbucket-cloud
      | provider |
      | bitbucket-cloud |

    @version-control-provider:bitbucket-data-center
    Examples: bitbucket-data-center
      | provider |
      | bitbucket-data-center |

    @version-control-provider:azure-devops
    Examples: azure-devops
      | provider |
      | azure-devops |

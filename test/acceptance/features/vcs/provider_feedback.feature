@postgres @objectstore @docker @vcs-provider-integration
Feature: Hosted providers keep native checks, plan comments and policy evidence
  Each scenario runs against the real provider its version control
  provider tag names: a private repository the run provisioned, an
  integration of the run's credentials and a stack on a worker pool.
  Proposed runs keep one native plan comment each, GitHub minimizing the
  earlier one; policies of both Rego dialects leave their receipts on the
  run; a replacing push discards an OpenTofu plan, whose native check
  then fails, and triggers an isolated stack; and an edit and revert push
  keeps every touched path.

  Every example runs on the process target and on a deployed one. On
  the process target the scenario's launcher runs the stack's runs and
  the scenario holds their reports; on a deployed target the
  deployment's attached worker pool runs them, and the check is seen
  pending or the provider's own record of it shows it pending.
  ref: decision 0012
  ref: decision 0016

  Background:
    Given the release indexes serve this deployment's runs
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads a Terraform version through A
    And token "h" eventually reads an OpenTofu version through B
    And the live lab's worker pool is ready

  @terraform @case:success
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

    @version-control-provider:github @target:deployed
    Examples: github
      | provider |
      | github |

    @version-control-provider:gitlab @target:deployed
    Examples: gitlab
      | provider |
      | gitlab |

    @version-control-provider:bitbucket-cloud @target:deployed
    Examples: bitbucket-cloud
      | provider |
      | bitbucket-cloud |

    @version-control-provider:bitbucket-data-center @target:deployed
    Examples: bitbucket-data-center
      | provider |
      | bitbucket-data-center |

    @version-control-provider:azure-devops @target:deployed
    Examples: azure-devops
      | provider |
      | azure-devops |

  @terraform @case:policy-live-exit
  Scenario Outline: Real upstream proposals retain both policy dialects and one native plan comment
    Given a live "<provider>" lab integration and stack with plan comments "enabled"
    And token "h" sends "GET /api/v1/policy-runtime" through A
    And it answers 200
    And the runtime version matches the pinned OPA module
    And token "h" sends "POST /api/v1/policies" with '{"name":"{prefix}Live push","type":"GIT_PUSH","space":"{space}","engineType":"REGO_V1","body":"package infraweave\npropose if input.push.branch != input.stack.branch\npropose if input.pull_request.action == \"opened\"\nflag contains \"live-push\" if propose\n"}' through A
    And it answers 201
    And the answer's id names "livePush"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{livePush}" through B
    And it answers 200
    And token "h" sends "POST /api/v1/policies" with '{"name":"{prefix}Live plan V1","type":"PLAN","space":"{space}","engineType":"REGO_V1","body":"package infraweave\nnative if { input.terraform.resource_changes[_].address == \"terraform_data.lab\"; count(input.terraform.terraform_version) > 0 }\nwarn contains \"Review actual live plan V1\" if native\ndeny contains \"Missing actual live plan\" if not native\nflag contains \"live-plan-v1\" if native\n"}' through A
    And it answers 201
    And the answer's id names "livePlanV1"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{livePlanV1}" through B
    And it answers 200
    And token "h" sends "POST /api/v1/policies" with '{"name":"{prefix}Live plan V0","type":"PLAN","space":"{space}","engineType":"REGO_V0","body":"package infraweave\nimport future.keywords\nnative { input.terraform.resource_changes[_].address == \"terraform_data.lab\"; count(input.terraform.terraform_version) > 0 }\nwarn[\"Review actual live plan V0\"] { native }\ndeny[\"Missing actual live plan\"] { not native }\nflag[\"live-plan-v0\"] { native }\n"}' through A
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
    And the answer's PLAN receipt outcomes are "WARN, WARN"
    And the answer's plan policy outcomes are '[{"deny":[],"warn":["Review actual live plan V0","Review actual live plan V1"]}]'
    And the live run "policyRun" retains these policy owners and receipts:
      | policy     | name                 | type     | engine  | outcome | flag         |
      | livePush   | {prefix}Live push    | GIT_PUSH | REGO_V1 | PUSH    | live-push    |
      | livePlanV0 | {prefix}Live plan V0 | PLAN     | REGO_V0 | WARN    | live-plan-v0 |
      | livePlanV1 | {prefix}Live plan V1 | PLAN     | REGO_V1 | WARN    | live-plan-v1 |
    And the live native check for run "policyRun" reaches success in its original resource
    And the live request has exactly one native plan comment for run "policyRun"

    @version-control-provider:github @target:deployed
    Examples: github
      | provider |
      | github |

    @version-control-provider:gitlab @target:deployed
    Examples: gitlab
      | provider |
      | gitlab |

    @version-control-provider:bitbucket-cloud @target:deployed
    Examples: bitbucket-cloud
      | provider |
      | bitbucket-cloud |

    @version-control-provider:bitbucket-data-center @target:deployed
    Examples: bitbucket-data-center
      | provider |
      | bitbucket-data-center |

    @version-control-provider:azure-devops @target:deployed
    Examples: azure-devops
      | provider |
      | azure-devops |

  @tofu @case:policy-live-exit
  Scenario Outline: Real upstream replacements discard an OpenTofu plan and trigger an isolated target
    Given a live "<provider>" lab integration and stack with plan comments "disabled"
    And token "h" sends "PATCH /api/v1/stacks/{prefix}lab" with '{"vendorConfig":{"terraform":null,"opentofu":{}}}' through B
    And it answers 200
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}Lab target","namespace":"{liveNamespace}","repository":"{liveOther}","branch":"main","provider":"{liveProvider}","space":"{space}","vcsIntegrationId":"{liveIntegration}","workerPool":"{pool}","autodeploy":true,"labels":["ghenv:-","glenv:-"],"vendorConfig":{"opentofu":{}}},"manageState":true}' through A
    And it answers 201
    And the live stack "{prefix}lab-target" has its tracked commit kept as "liveTargetHead"
    And token "h" sends "POST /api/v1/policies" with '{"name":"{prefix}Live replacement","type":"GIT_PUSH","space":"{space}","engineType":"REGO_V1","body":"package infraweave\ntrack if input.push.branch == input.stack.branch\npriority := \"high\"\ncancel contains run.id if { track; some run in input.in_progress }\nflag contains \"live-push\" if track\n"}' through A
    And it answers 201
    And the answer's id names "livePush"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{livePush}" through B
    And it answers 200
    And token "h" sends "POST /api/v1/policies" with '{"name":"{prefix}Live OpenTofu plan","type":"PLAN","space":"{space}","engineType":"REGO_V0","body":"package infraweave\nimport future.keywords\nnative { input.opentofu.resource_changes[_].address == \"terraform_data.lab\"; count(input.opentofu.opentofu_version) > 0 }\nwarn[\"Review actual live OpenTofu plan\"] { native }\ndeny[\"Missing actual live OpenTofu plan\"] { not native }\nflag[\"live-plan-v0\"] { native }\n"}' through A
    And it answers 201
    And the answer's id names "livePlanV0"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{livePlanV0}" through B
    And it answers 200
    When the live lab pushes a "TRACKED" commit
    Then the live signed push creates exactly one "TRACKED" run kept as "livePrior"
    And the live native check for run "livePrior" is pending before its worker reports
    And token "h" eventually reads the run "livePrior" in the state "UNCONFIRMED" through B
    And the answer's PLAN receipt outcomes are "WARN"
    And token "h" sends "POST /api/v1/policies" with '{"name":"{prefix}Live terminal target","type":"TRIGGER","space":"{space}","engineType":"REGO_V1","body":"package infraweave\ntrigger contains \"{prefix}lab-target\" if { input.run.id == \"{livePrior}\"; input.run.state == \"DISCARDED\"; \"live-plan-v0\" in input.run.flags; some target in input.stacks; target.id == \"{prefix}lab-target\" }\nflag contains \"live-trigger\" if count(trigger) > 0\n"}' through A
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
    And the answer's PLAN receipt outcomes are "WARN"
    And token "h" eventually reads the single policy-triggered run of stack "{prefix}lab-target" from stack "{prefix}lab" run "livePrior" as "liveChild" through A
    And token "h" eventually reads the run "liveChild" in the state "FINISHED" through B
    And the answer's commit hash is "{liveTargetHead}"
    And the answer's flags is '[]'
    And the answer's triggeredBy is '"policy/{prefix}lab/{livePrior}"'
    And token "h" eventually reads TRIGGER outcomes "TRIGGER" for run "livePrior" through A
    And the live run "livePrior" retains these policy owners and receipts:
      | policy      | name                         | type     | engine  | outcome | flag         |
      | livePush    | {prefix}Live replacement     | GIT_PUSH | REGO_V1 | PUSH    | live-push    |
      | livePlanV0  | {prefix}Live OpenTofu plan   | PLAN     | REGO_V0 | WARN    | live-plan-v0 |
      | liveTrigger | {prefix}Live terminal target | TRIGGER  | REGO_V1 | TRIGGER | live-trigger |
    When token "h" sends "POST /api/v1/stacks/{prefix}lab/runs/discard" with '{"run":"{liveReplacement}"}' through B
    Then it answers 200
    And token "h" eventually reads the run "liveReplacement" in the state "DISCARDED" through A
    And the live native check for run "liveReplacement" reaches its failed outcome

    @version-control-provider:github @target:deployed
    Examples: github
      | provider |
      | github |

    @version-control-provider:gitlab @target:deployed
    Examples: gitlab
      | provider |
      | gitlab |

    @version-control-provider:bitbucket-cloud @target:deployed
    Examples: bitbucket-cloud
      | provider |
      | bitbucket-cloud |

    @version-control-provider:bitbucket-data-center @target:deployed
    Examples: bitbucket-data-center
      | provider |
      | bitbucket-data-center |

    @version-control-provider:azure-devops @target:deployed
    Examples: azure-devops
      | provider |
      | azure-devops |

  @terraform @case:policy-live-exit
  Scenario Outline: Real upstream edit and revert pushes preserve every touched path
    Given a live "<provider>" lab integration and stack with plan comments "disabled"
    And token "h" sends "POST /api/v1/policies" with '{"name":"{prefix}Live reverted range","type":"GIT_PUSH","space":"{space}","engineType":"REGO_V1","body":"package infraweave\ncomplete if { input.push.branch == input.stack.branch; count(input.push.commits) == 2; input.push.affected_files == [\"main.tf\"] }\ntrack if complete\nflag contains \"live-range\" if complete\n"}' through A
    And it answers 201
    And the answer's id names "liveRange"
    And token "h" sends "PUT /api/v1/stacks/{prefix}lab/policies/{liveRange}" through B
    And it answers 200
    When the live lab pushes an edit and revert with equal endpoint trees
    Then the live signed push creates exactly one "TRACKED" run kept as "rangeRun"
    And the live native check for run "rangeRun" is pending before its worker reports
    And token "h" eventually reads the run "rangeRun" in the state "FINISHED" through A
    And the live run "rangeRun" retains these policy owners and receipts:
      | policy    | name                        | type     | engine  | outcome | flag       |
      | liveRange | {prefix}Live reverted range | GIT_PUSH | REGO_V1 | PUSH    | live-range |
    And the live native check for run "rangeRun" reaches success in its original resource

    @version-control-provider:github @target:deployed
    Examples: github
      | provider |
      | github |

    @version-control-provider:gitlab @target:deployed
    Examples: gitlab
      | provider |
      | gitlab |

    @version-control-provider:bitbucket-cloud @target:deployed
    Examples: bitbucket-cloud
      | provider |
      | bitbucket-cloud |

    @version-control-provider:bitbucket-data-center @target:deployed
    Examples: bitbucket-data-center
      | provider |
      | bitbucket-data-center |

    @version-control-provider:azure-devops @target:deployed
    Examples: azure-devops
      | provider |
      | azure-devops |

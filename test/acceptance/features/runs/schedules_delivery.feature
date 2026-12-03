@postgres @objectstore @vcs @docker @tofu
Feature: Scheduling, drift detection and stack dependencies deliver together
  Two infraweave servers share one database, and a real launcher of the
  private pool "pool" runs each run with the newest OpenTofu the version
  catalogue lists. Stacks a, b and c share one repository, each in its own
  project root, deploy automatically and keep their state in infraweave.
  They form the chain a -> b -> c: b's input TF_VAR_upstream references
  a's output release through an expression that upper-cases it, and c's
  input TF_VAR_upstream references b's output release as it is through a
  FILE_MOUNT reference, which reaches the run as an environment variable
  too; each dependant's plan hook prints the value it received. c also reads the
  host file "world", which the launcher mounts read-only into every run,
  so a scenario changes what c's configuration finds outside the tool by
  rewriting it. A scheduled run of a fires once across both servers with
  its own runtime configuration, and b then c run after it with the new
  values. A drift detection of c finds the change, marks c and the
  changed resource, and a clean drift run clears the marks; with
  reconcile set, the change is applied by a tracked run, after which the
  next drift run is clean. a, which b depends on, is neither destroyed nor
  deleted. A stack on the public worker pool keeps its schedule and drift
  detection, whose fires create nothing and move to the next cron time. A
  schedule or drift detection "falls due" when its next fire time is set
  to now, so a scenario reaches a cron time without waiting for it. The
  release indexes serve the recorded fixtures; the accountAdmin key is
  space-admin on the account's top space.
  ref: decision 0011
  ref: decision 0016
  ref: decision 0021
  ref: decision 0024

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database, with an operator key and the settings '{"worker":{"public_pool":{"enabled":true}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Gitea repository "infra" with the files:
      | a/main.tf | variable "release" {\n  type    = string\n  default = "one"\n}\n\noutput "release" {\n  value = var.release\n}\n |
      | b/main.tf | variable "upstream" {\n  type = string\n}\n\noutput "release" {\n  value = "b-${var.upstream}"\n}\n |
      | c/main.tf | variable "upstream" {\n  type = string\n}\n\noutput "release" {\n  value = var.upstream\n}\n\nresource "terraform_data" "world" {\n  input = trimspace(file("/mnt/world/world.txt"))\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the launchers started from now on mount the host file "world", holding "calm", at "/mnt/world/world.txt"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"A","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","projectRoot":"a","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"B","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","projectRoot":"b","autodeploy":true,"vendorConfig":{"opentofu":{}},"beforePlan":["echo \"b received: $TF_VAR_upstream\""]},"manageState":true}' through B
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"C","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","projectRoot":"c","autodeploy":true,"vendorConfig":{"opentofu":{}},"beforePlan":["echo \"c received: $TF_VAR_upstream\""]},"manageState":true}' through A
    And it answers 201
    And token "h" eventually reads the stack "a" tracking the commit kept as "seed" through B
    And token "h" eventually reads the stack "b" tracking the commit kept as "seed" through A
    And token "h" eventually reads the stack "c" tracking the commit kept as "seed" through B
    And token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"b","dependsOnStackId":"a"}' through A
    And the answer's id names "ab"
    And token "h" sends "POST /api/v1/stack-dependencies/{ab}/references" with '{"outputName":"release","inputName":"TF_VAR_upstream","expression":"value.upperAscii()"}' through B
    And it answers 201
    And token "h" sends "POST /api/v1/stack-dependencies" with '{"stackId":"c","dependsOnStackId":"b"}' through B
    And the answer's id names "bc"
    And token "h" sends "POST /api/v1/stack-dependencies/{bc}/references" with '{"outputName":"release","inputName":"TF_VAR_upstream","type":"FILE_MOUNT"}' through A
    And it answers 201

  @op:stackScheduledRunCreate @op:stackScheduledRun @op:stackIntegrationDriftDetectionCreate @op:stackIntegrationDriftDetectionPatch @op:stack @op:searchStacks @op:runChangesV2 @op:runTrigger @op:run @case:success
  Scenario: A scheduled run feeds the chain once across two servers, drift detection finds, marks, clears and reconciles a change outside the tool, and the upstream is not destroyed
    When token "h" sends "POST /api/v1/stacks/a/runs" with '{"commitSha":"{seed}"}' through A
    Then it answers 200
    And the answer's id names "afirst"
    And token "h" eventually reads the run "afirst" in the state "FINISHED" through B
    When token "h" sends "GET /api/v1/stacks/b/runs" through A
    Then the answer's first run names "bfirst"
    And token "h" eventually reads the run "bfirst" in the state "FINISHED" through B
    And token "h" reads the run "bfirst"'s PLANNING log through A, which holds "b received: ONE" and not "Error"
    When token "h" sends "GET /api/v1/stacks/c/runs" through B
    Then the answer's first run names "cfirst"
    And token "h" eventually reads the run "cfirst" in the state "FINISHED" through A
    And token "h" reads the run "cfirst"'s PLANNING log through B, which holds "c received: b-ONE" and not "Error"
    When token "h" sends "POST /api/v1/stacks/a/scheduled-runs" with '{"name":"Release","cronSchedule":["0 0 1 1 *"],"runtimeConfig":{"environment":[{"key":"TF_VAR_release","value":"two"}]}}' through B
    Then it answers 201
    And the answer's id names "release"
    When the schedule "release" falls due
    Then the schedule "release" eventually fired 1 time
    And the schedule "release" created 1 run
    And the schedule "release"'s latest run names "asched"
    And token "h" eventually reads the run "asched" in the state "FINISHED" through A
    And the answer's triggeredBy is '"schedule/{release}"'
    When token "h" sends "GET /api/v1/stacks/b/runs" through B
    Then the answer's first run names "bsched"
    When token "h" sends "GET /api/v1/runs/{bsched}" through A
    Then the answer's workflowId is '"{asched}"'
    And the answer's triggeredBy is '"dependencies/a"'
    And token "h" eventually reads the run "bsched" in the state "FINISHED" through B
    And token "h" reads the run "bsched"'s PLANNING log through A, which holds "b received: TWO" and not "Error"
    When token "h" sends "GET /api/v1/stacks/c/runs" through A
    Then the answer's first run names "csched"
    When token "h" sends "GET /api/v1/runs/{csched}" through B
    Then the answer's workflowId is '"{asched}"'
    And token "h" eventually reads the run "csched" in the state "FINISHED" through A
    And token "h" reads the run "csched"'s PLANNING log through B, which holds "c received: b-TWO" and not "Error"
    And the schedule "release" eventually fired 1 time
    When token "h" sends "GET /api/v1/stacks/a/scheduled-run?id={release}" through A
    Then it answers 200
    And the answer's nextSchedule is the first time after now of '0 0 1 1 *' in "UTC"
    When token "h" sends "POST /api/v1/stacks/c/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":false}' through B
    Then it answers 200
    Given the host file "world" now holds "stormy"
    When the drift detection of "c" falls due
    Then the drift detection of "c" eventually fired 1 time
    And the drift detection of "c"'s latest PROPOSED run names "found"
    And token "h" eventually reads the run "found" in the state "FINISHED" through A
    And the answer's driftDetection is 'true'
    When token "h" sends "GET /api/v1/stacks/c" through B
    Then the answer shows the stack "c" drifted by the run "found"
    When token "h" sends "POST /api/v1/stacks/search" with '{}' through A
    Then the answer shows the stack "c" drifted by the run "found"
    When token "h" sends "GET /api/v1/runs/{found}/changes-v2?input=%7B%22changePhase%22%3A%22DRIFT%22%7D" through B
    Then the answer's edges are the DRIFT changes "terraform_data.world CHANGE"
    And the answer's change of "terraform_data.world" drifted at a time kept as "since"
    And the stack "c"'s drift_detected event names the run "found" and the resources "terraform_data.world"
    And the drift detection of "c" created 0 TRACKED runs
    Given the host file "world" now holds "calm"
    When the drift detection of "c" falls due
    Then the drift detection of "c" eventually fired 2 times
    And the drift detection of "c"'s latest PROPOSED run names "clean"
    And token "h" eventually reads the run "clean" in the state "FINISHED" through B
    When token "h" sends "GET /api/v1/stacks/c" through A
    Then the answer shows the stack "c" not drifted
    When token "h" sends "GET /api/v1/runs/{found}/changes-v2?input=%7B%22changePhase%22%3A%22DRIFT%22%7D" through A
    Then the answer's change of "terraform_data.world" is not drifted
    And the outbox holds 1 drift_detected event of the stack "c"
    Given the host file "world" now holds "stormy"
    When token "h" sends "PATCH /api/v1/stacks/c/drift-detection" with '{"reconcile":true}' through A
    Then it answers 200
    When the drift detection of "c" falls due
    Then the drift detection of "c" eventually fired 3 times
    And the drift detection of "c"'s latest PROPOSED run names "again"
    And token "h" eventually reads the run "again" in the state "FINISHED" through B
    And the drift detection of "c" created 1 TRACKED run
    And the drift detection of "c"'s latest TRACKED run names "fix"
    And token "h" eventually reads the run "fix" in the state "FINISHED" through A
    And the answer's triggeredBy is '"drift-detection/c"'
    And token "h" reads the run "fix"'s APPLYING log through B, which holds "Apply complete! Resources: 0 added, 1 changed, 0 destroyed" and not "Error"
    When token "h" sends "GET /api/v1/stacks/c" through B
    Then the answer shows the stack "c" not drifted
    When the drift detection of "c" falls due
    Then the drift detection of "c" eventually fired 4 times
    And the drift detection of "c"'s latest PROPOSED run names "settled"
    And token "h" eventually reads the run "settled" in the state "FINISHED" through A
    And the drift detection of "c" created 1 TRACKED run
    And the outbox holds 2 drift_detected events of the stack "c"
    When token "h" sends "POST /api/v1/stacks/search" with '{}' through B
    Then the answer shows the stack "c" not drifted
    When token "h" sends "GET /api/v1/stacks/c" through A
    Then the answer's drift detection, its nextSchedule set, is '{"schedule":["0 0 1 1 *"],"timezone":"UTC","reconcile":true,"ignoreState":false,"deleted":false}'
    When token "h" sends "POST /api/v1/stacks/a/destroy-runs" through B
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "Stacks depend on a: b"
    When token "h" sends "DELETE /api/v1/stacks/a?destroyResources=true" through A
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "Stacks depend on a: b"
    When token "h" sends "GET /api/v1/stacks/a/runs" through B
    Then the answer's items are the runs "asched, afirst"

  @op:stackScheduledRunCreate @op:stackScheduledRun @op:stackIntegrationDriftDetectionCreate @op:stack @case:success
  Scenario: A public-pool stack's schedule and drift detection fire and create nothing, each moving to its next cron time
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Pub","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","projectRoot":"a","space":"legacy"},"manageState":false}' through B
    And token "h" eventually reads the stack "pub" tracking the commit kept as "seed" through A
    When token "h" sends "POST /api/v1/stacks/pub/scheduled-runs" with '{"name":"Nightly","cronSchedule":["0 0 1 1 *"]}' through A
    Then it answers 201
    And the answer's id names "nightly"
    When token "h" sends "POST /api/v1/stacks/pub/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":true,"ignoreState":true}' through B
    Then it answers 200
    When the schedule "nightly" falls due
    And the drift detection of "pub" falls due
    Then the schedule "nightly" eventually fired 1 time
    And the drift detection of "pub" eventually fired 1 time
    And the schedule "nightly" created 0 runs
    And the drift detection of "pub" created 0 PROPOSED runs
    And the drift detection of "pub" created 0 TRACKED runs
    When token "h" sends "GET /api/v1/stacks/pub/runs" through A
    Then the answer's items are the runs ""
    When token "h" sends "GET /api/v1/stacks/pub/scheduled-run?id={nightly}" through B
    Then it answers 200
    And the answer's nextSchedule is the first time after now of '0 0 1 1 *' in "UTC"
    When token "h" sends "GET /api/v1/stacks/pub" through A
    Then the answer's drift detection's nextSchedule is the first time after now of '0 0 1 1 *' in "UTC"
    And the answer's drift detection, its nextSchedule set, is '{"schedule":["0 0 1 1 *"],"timezone":"UTC","reconcile":true,"ignoreState":true,"deleted":false}'

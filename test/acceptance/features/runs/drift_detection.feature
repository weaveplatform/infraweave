@postgres @vcs
Feature: Drift detection fires proposed drift runs on a schedule and reconciles what they find
  Every server ticks the scheduler: each tick locks the drift detection
  configurations that are due, enqueues one schedules.drift job per stack
  and fire time, keyed by both, and moves each configuration to its next
  time, so two servers on one database fire each time once. A fire creates
  a PROPOSED drift detection run on the stack's tracked commit, triggered
  by drift-detection/<stack>, claimed at tier 6 behind every other run of
  normal priority. It fires on a FINISHED stack, and in any state when the
  configuration ignores the state; it creates nothing while the run it
  created last, a detection or its reconciliation, has not ended, during
  which the stack's view shows the configuration without a next time. A
  stack on the public worker pool keeps its configuration, which creates
  nothing there. A pool whose drift detection run limit is 0 disables
  drift detection: its drift run is created QUEUED and failed at once
  with a note, while a pool at its limit holds further drift runs READY
  until one ends. A drift run plans as any proposed run; when its plan
  would change a resource, one changed outside the tool or one whose code
  alone changed, the outbox takes one drift_detected event of the stack
  naming the run and each such resource, and a configuration that
  reconciles creates a TRACKED run, triggered alike, which autodeploy
  applies. A plan that changes nothing does neither. A drift run that
  finishes also marks its stack and each of those resources, and not one
  the plan leaves alone: the stack's view and the
  stack search answer isDrifted with the run in driftDetectedBy, and
  every change of a marked resource carries the time drift was first
  detected on it, which a later detection that still finds it keeps. A
  drift run's changes are listed in the DRIFT phase alone, with the
  plan's own types, so a resource deleted outside the tool is an ADD,
  and a read that names no phase lists them. A drift run that fails
  keeps the marks. A tracked run that finishes clears every mark of its
  stack, as a reconciliation does. The marks are rows of the database,
  so a server that restarts answers them as before. An
  organization whose tier lacks drift detection fires nothing. A
  configuration "falls due" when its next fire time is set to now, so a
  scenario reaches a cron time without waiting for it. The accountAdmin key is
  space-admin on the account's top space.
  ref: decision 0008
  ref: decision 0011
  ref: decision 0015
  ref: decision 0021

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database, with an operator key and the settings '{"worker":{"public_pool":{"enabled":true}}}'
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"

  @op:stackIntegrationDriftDetectionCreate @op:stackIntegrationDriftDetectionPatch @op:stack @op:run @case:success
  Scenario: A drift detection fires once per time across two servers, on a FINISHED stack or one whose state it ignores, and waits for its run
    Given a Gitea repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
    When token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":false}' through A
    Then it answers 200
    When the drift detection of "infra" falls due
    Then the drift detection of "infra" eventually fired 1 time
    And the drift detection of "infra" created 0 PROPOSED runs
    And a server logged "drift detection created nothing"
    When token "h" sends "PATCH /api/v1/stacks/infra/drift-detection" with '{"ignoreState":true}' through B
    Then it answers 200
    When the drift detection of "infra" falls due
    Then the drift detection of "infra" eventually fired 2 times
    And the drift detection of "infra" created 1 PROPOSED run
    And the drift detection of "infra"'s latest PROPOSED run names "drift"
    And the run "drift" is at the priority tier 6
    When token "h" sends "GET /api/v1/runs/{drift}" through A
    Then it answers 200
    And the answer's type is '"PROPOSED"'
    And the answer's driftDetection is 'true'
    And the answer's triggeredBy is '"drift-detection/infra"'
    And the answer's commits is '["{seed}"]'
    When token "h" sends "GET /api/v1/stacks/infra" through B
    Then the answer's drift detection, its nextSchedule left out, is '{"schedule":["0 0 1 1 *"],"timezone":"UTC","reconcile":false,"ignoreState":true,"deleted":false}'
    When the drift detection of "infra" falls due
    Then the drift detection of "infra" eventually fired 3 times
    And the drift detection of "infra" created 1 PROPOSED run
    When token "h" sends "POST /api/v1/stacks/infra/runs/{drift}/cancel" with '{}' through A
    Then it answers 200
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then the answer's drift detection, its nextSchedule set, is '{"schedule":["0 0 1 1 *"],"timezone":"UTC","reconcile":false,"ignoreState":true,"deleted":false}'
    When the drift detection of "infra" falls due
    Then the drift detection of "infra" eventually fired 4 times
    And the drift detection of "infra" created 2 PROPOSED runs

  @op:stackIntegrationDriftDetectionCreate @op:workerPoolUpdate @op:run @case:success
  Scenario: A pool whose drift detection run limit is 0 fails each drift run as it is created
    Given a Gitea repository "infra" with the files:
      | main.tf | terraform {} |
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And the head of "main" of "infra" is kept as "seed"
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
    When token "h" sends "PUT /api/v1/worker-pools/{pool}" with '{"name":"Builders","space":"legacy","driftDetectionRunLimit":0}' through A
    Then it answers 200
    When token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":true,"ignoreState":true}' through B
    Then it answers 200
    When the drift detection of "infra" falls due
    Then the drift detection of "infra" eventually fired 1 time
    And the drift detection of "infra" created 1 PROPOSED run
    And the drift detection of "infra"'s latest PROPOSED run names "drift"
    When token "h" sends "GET /api/v1/runs/{drift}" through A
    Then it answers 200
    And the answer's state is '"FAILED"'
    And the answer's history is the states "QUEUED, FAILED"
    And the answer's last state transition's note is "The worker pool disables drift detection: its drift detection run limit is 0, so it runs no drift detection run."
    And the drift detection of "infra" created 0 TRACKED runs

  @op:stackIntegrationDriftDetectionCreate @op:stack @case:success
  Scenario: A public-pool stack keeps its drift detection, which creates nothing there
    Given a Gitea repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Pub","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy"},"manageState":false}' through A
    And token "h" eventually reads the stack "pub" tracking the commit kept as "seed" through B
    When token "h" sends "POST /api/v1/stacks/pub/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":false,"ignoreState":true}' through A
    Then it answers 200
    When the drift detection of "pub" falls due
    Then the drift detection of "pub" eventually fired 1 time
    And the drift detection of "pub" created 0 PROPOSED runs
    And a server logged "drift detection created nothing"
    When token "h" sends "GET /api/v1/stacks/pub" through B
    Then the answer's drift detection, its nextSchedule aside, is '{"schedule":["0 0 1 1 *"],"timezone":"UTC","reconcile":false,"ignoreState":true,"deleted":false}'

  @op:stackIntegrationDriftDetectionCreate @case:success
  Scenario: A downgraded organization's drift detection fires nothing
    Given a Gitea repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
    When token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":false,"ignoreState":true}' through A
    Then it answers 200
    When token "op" gives the accountAdmin organization the tier "Starter" through B
    And token "op" turns billing on through A
    Then "POST /api/v1/stacks/infra/drift-detection" through A with token "h" eventually answers a 403 problem "feature-not-in-tier"
    And "POST /api/v1/stacks/infra/drift-detection" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"
    When the drift detection of "infra" falls due
    Then the drift detection of "infra" eventually fired 1 time
    And the drift detection of "infra" created 0 PROPOSED runs
    And a server logged "job skipped: feature outside the account's entitlement"

  @objectstore @docker @tofu @op:stackIntegrationDriftDetectionCreate @op:runTrigger @op:run @case:success
  Scenario: A drift run that finds a resource changed outside the tool raises drift_detected and reconciles it, and one that finds none does neither
    Given token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a Gitea repository "infra" with the files:
      | drifting/main.tf | terraform {\n  required_providers {\n    local = {\n      source  = "hashicorp/local"\n      version = "2.9.1"\n    }\n  }\n}\n\nresource "local_file" "marker" {\n  filename = "${path.module}/marker.txt"\n  content  = "infraweave"\n}\n |
      | steady/main.tf   | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Drifting","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","projectRoot":"drifting","space":"legacy","workerPool":"{pool}","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Steady","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","projectRoot":"steady","space":"legacy","workerPool":"{pool}","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through A
    And token "h" sends "POST /api/v1/stacks/drifting/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "first"
    And token "h" eventually reads the run "first" in the state "FINISHED" through A
    And token "h" sends "POST /api/v1/stacks/steady/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "steadyfirst"
    And token "h" eventually reads the run "steadyfirst" in the state "FINISHED" through B
    When token "h" sends "POST /api/v1/stacks/drifting/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":true}' through A
    Then it answers 200
    When token "h" sends "POST /api/v1/stacks/steady/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":true}' through B
    Then it answers 200
    When the drift detection of "drifting" falls due
    And the drift detection of "steady" falls due
    Then the drift detection of "drifting" eventually fired 1 time
    And the drift detection of "steady" eventually fired 1 time
    And the drift detection of "drifting"'s latest PROPOSED run names "drift"
    And the drift detection of "steady"'s latest PROPOSED run names "calm"
    And token "h" eventually reads the run "drift" in the state "FINISHED" through A
    And the answer's driftDetection is 'true'
    And token "h" eventually reads the run "calm" in the state "FINISHED" through B
    And the outbox holds 1 drift_detected event of the stack "drifting"
    And the stack "drifting"'s drift_detected event names the run "drift" and the resources "local_file.marker"
    And the outbox holds 0 drift_detected events of the stack "steady"
    And the drift detection of "steady" created 0 TRACKED runs
    And the drift detection of "drifting" created 1 TRACKED run
    And the drift detection of "drifting"'s latest TRACKED run names "fix"
    And token "h" eventually reads the run "fix" in the state "FINISHED" through A
    And the answer's triggeredBy is '"drift-detection/drifting"'
    And the answer's commits is '["{seed}"]'
    And token "h" reads the run "fix"'s APPLYING log through B, which holds "Apply complete! Resources: 1 added" and not "Error"
    When token "h" sends "GET /api/v1/stacks/drifting" through A
    Then the answer shows the stack "drifting" not drifted
    When token "h" sends "GET /api/v1/runs/{drift}/changes-v2?input=%7B%22changePhase%22%3A%22DRIFT%22%7D" through B
    Then the answer's edges are the DRIFT changes "local_file.marker ADD"
    And the answer's change of "local_file.marker" is not drifted
    When token "h" sends "GET /api/v1/stacks/steady" through B
    Then the answer shows the stack "steady" not drifted

  @objectstore @docker @tofu @op:stack @op:searchStacks @op:runChangesV2 @op:runChangesV3 @op:stackIntegrationDriftDetectionCreate @case:success
  Scenario: A drift run marks its stack and every resource its plan would change until a tracked run finishes
    Given token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a Gitea repository "infra" with the files:
      | marked/main.tf | terraform {\n  required_providers {\n    local = {\n      source  = "hashicorp/local"\n      version = "2.9.1"\n    }\n  }\n}\n\nresource "local_file" "marker" {\n  filename = "${path.module}/marker.txt"\n  content  = "infraweave"\n}\n\nresource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Marked","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","projectRoot":"marked","space":"legacy","workerPool":"{pool}","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "POST /api/v1/stacks/marked/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "first"
    And token "h" eventually reads the run "first" in the state "FINISHED" through A
    When token "h" sends "GET /api/v1/stacks/marked" through A
    Then the answer shows the stack "marked" not drifted
    When token "h" sends "POST /api/v1/stacks/marked/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":false}' through A
    Then it answers 200
    When the drift detection of "marked" falls due
    Then the drift detection of "marked" eventually fired 1 time
    And the drift detection of "marked"'s latest PROPOSED run names "drift"
    And token "h" eventually reads the run "drift" in the state "FINISHED" through A
    When token "h" sends "GET /api/v1/stacks/marked" through B
    Then the answer shows the stack "marked" drifted by the run "drift"
    When token "h" sends "POST /api/v1/stacks/search" with '{}' through A
    Then the answer shows the stack "marked" drifted by the run "drift"
    When token "h" sends "GET /api/v1/runs/{drift}/changes-v2?input=%7B%22changePhase%22%3A%22DRIFT%22%7D" through B
    Then the answer's edges are the DRIFT changes "local_file.marker ADD, terraform_data.this NOOP"
    And the answer's change of "local_file.marker" drifted at a time kept as "since"
    And the answer's change of "terraform_data.this" is not drifted
    When token "h" sends "GET /api/v1/runs/{drift}/changes-v3?input=%7B%22changePhase%22%3A%22DRIFT%22%7D" through A
    Then the answer's resources are the changes "local_file.marker ADD, terraform_data.this NOOP"
    When token "h" sends "GET /api/v1/runs/{drift}/changes-v2?input=%7B%7D" through A
    Then the answer's edges are the DRIFT changes "local_file.marker ADD, terraform_data.this NOOP"
    And the answer's change of "local_file.marker" drifted at the time kept as "since"
    When token "h" sends "GET /api/v1/runs/{drift}/changes-v2?input=%7B%22changePhase%22%3A%22PLAN%22%7D" through B
    Then the answer's edges is '[]'
    When token "h" sends "GET /api/v1/runs/{first}/changes-v2?input=%7B%22changePhase%22%3A%22DRIFT%22%7D" through B
    Then the answer's edges is '[]'
    When a commit to "main" of "infra" writing "marked/main.tf":
      """
      terraform {
        required_providers {
          local = {
            source  = "hashicorp/local"
            version = "2.9.1"
          }
        }
      }

      resource "local_file" "marker" {
        filename = "${path.module}/marker.txt"
        content  = "infraweave"
      }

      resource "terraform_data" "this" {
        input = "two"
      }
      """
    And the head of "main" of "infra" is kept as "edited"
    And token "h" sends "POST /api/v1/stacks/marked/sync-commit" through B
    And token "h" eventually reads the stack "marked" tracking the commit kept as "edited" through A
    And the drift detection of "marked" falls due
    Then the drift detection of "marked" eventually fired 2 times
    And the drift detection of "marked"'s latest PROPOSED run names "again"
    And token "h" eventually reads the run "again" in the state "FINISHED" through B
    When token "h" sends "GET /api/v1/stacks/marked" through A
    Then the answer shows the stack "marked" drifted by the run "again"
    When token "h" sends "GET /api/v1/runs/{again}/changes-v2?input=%7B%7D" through B
    Then the answer's edges are the DRIFT changes "local_file.marker ADD, terraform_data.this CHANGE"
    And the answer's change of "local_file.marker" drifted at the time kept as "since"
    And the answer's change of "terraform_data.this" drifted at a time kept as "later"
    And the stack "marked"'s drift_detected event names the run "again" and the resources "local_file.marker, terraform_data.this"
    When a commit to "main" of "infra" writing "marked/broken.tf":
      """
      resource "terraform_data" "broken" {
        input = file("${path.module}/missing.txt")
      }
      """
    And the head of "main" of "infra" is kept as "broken"
    And token "h" sends "POST /api/v1/stacks/marked/sync-commit" through A
    And token "h" eventually reads the stack "marked" tracking the commit kept as "broken" through B
    And the drift detection of "marked" falls due
    Then the drift detection of "marked" eventually fired 3 times
    And the drift detection of "marked"'s latest PROPOSED run names "failing"
    And token "h" eventually reads the run "failing" in the state "FAILED" through A
    When token "h" sends "GET /api/v1/stacks/marked" through B
    Then the answer shows the stack "marked" drifted by the run "again"
    When token "h" sends "GET /api/v1/runs/{again}/changes-v2?input=%7B%22changePhase%22%3A%22DRIFT%22%7D" through A
    Then the answer's edges are the DRIFT changes "local_file.marker ADD, terraform_data.this CHANGE"
    And the answer's change of "local_file.marker" drifted at the time kept as "since"
    And the answer's change of "terraform_data.this" drifted at the time kept as "later"
    When a commit to "main" of "infra" writing "marked/broken.tf":
      """
      # No resources.
      """
    And a commit to "main" of "infra" writing "marked/marker.txt":
      """
      infraweave
      """
    And the head of "main" of "infra" is kept as "kept"
    And token "h" sends "POST /api/v1/stacks/marked/runs" with '{"commitSha":"{kept}"}' through A
    And the answer's id names "steady"
    Then token "h" eventually reads the run "steady" in the state "FINISHED" through B
    And token "h" reads the run "steady"'s APPLYING log through A, which holds "Apply complete! Resources: 0 added, 1 changed" and not "Error"
    When token "h" sends "GET /api/v1/stacks/marked" through B
    Then the answer shows the stack "marked" not drifted
    When token "h" sends "POST /api/v1/stacks/search" with '{}' through A
    Then the answer shows the stack "marked" not drifted
    When token "h" sends "GET /api/v1/runs/{again}/changes-v2?input=%7B%22changePhase%22%3A%22DRIFT%22%7D" through A
    Then the answer's edges are the DRIFT changes "local_file.marker ADD, terraform_data.this CHANGE"
    And the answer's change of "local_file.marker" is not drifted
    And the answer's change of "terraform_data.this" is not drifted
    And the outbox holds 2 drift_detected events of the stack "marked"

  @objectstore @docker @tofu @op:stackIntegrationDriftDetectionCreate @op:runTrigger @op:run @case:success
  Scenario: A drift run that finds only a code change raises drift_detected and reconciles it
    Given token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a Gitea repository "infra" with the files:
      | edited/main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Edited","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","projectRoot":"edited","space":"legacy","workerPool":"{pool}","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "POST /api/v1/stacks/edited/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "first"
    And token "h" eventually reads the run "first" in the state "FINISHED" through A
    When token "h" sends "POST /api/v1/stacks/edited/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":true}' through A
    Then it answers 200
    When a commit to "main" of "infra" writing "edited/main.tf":
      """
      resource "terraform_data" "this" {
        input = "two"
      }
      """
    And the head of "main" of "infra" is kept as "edited"
    And token "h" sends "POST /api/v1/stacks/edited/sync-commit" through B
    And token "h" eventually reads the stack "edited" tracking the commit kept as "edited" through A
    And the drift detection of "edited" falls due
    Then the drift detection of "edited" eventually fired 1 time
    And the drift detection of "edited"'s latest PROPOSED run names "drift"
    And token "h" eventually reads the run "drift" in the state "FINISHED" through A
    And the outbox holds 1 drift_detected event of the stack "edited"
    And the stack "edited"'s drift_detected event names the run "drift" and the resources "terraform_data.this"
    And the drift detection of "edited" created 1 TRACKED run
    And the drift detection of "edited"'s latest TRACKED run names "fix"
    And token "h" eventually reads the run "fix" in the state "FINISHED" through B
    And the answer's triggeredBy is '"drift-detection/edited"'
    And the answer's commits is '["{edited}"]'
    And token "h" reads the run "fix"'s APPLYING log through A, which holds "Apply complete! Resources: 0 added, 1 changed" and not "Error"
    When token "h" sends "GET /api/v1/stacks/edited" through A
    Then the answer shows the stack "edited" not drifted

  @objectstore @docker @tofu @op:stack @op:runChangesV2 @op:stackIntegrationDriftDetectionCreate @case:success
  Scenario: A restarted server answers the drift marks a drift run recorded
    Given token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a Gitea repository "infra" with the files:
      | marked/main.tf | terraform {\n  required_providers {\n    local = {\n      source  = "hashicorp/local"\n      version = "2.9.1"\n    }\n  }\n}\n\nresource "local_file" "marker" {\n  filename = "${path.module}/marker.txt"\n  content  = "infraweave"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through B
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Marked","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","projectRoot":"marked","space":"legacy","workerPool":"{pool}","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "POST /api/v1/stacks/marked/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "first"
    And token "h" eventually reads the run "first" in the state "FINISHED" through A
    And token "h" sends "POST /api/v1/stacks/marked/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":false}' through A
    When the drift detection of "marked" falls due
    Then the drift detection of "marked" eventually fired 1 time
    And the drift detection of "marked"'s latest PROPOSED run names "drift"
    And token "h" eventually reads the run "drift" in the state "FINISHED" through A
    When token "h" sends "GET /api/v1/stacks/marked" through A
    Then the answer shows the stack "marked" drifted by the run "drift"
    When token "h" sends "GET /api/v1/runs/{drift}/changes-v2?input=%7B%22changePhase%22%3A%22DRIFT%22%7D" through A
    Then the answer's edges are the DRIFT changes "local_file.marker ADD"
    And the answer's change of "local_file.marker" drifted at a time kept as "since"
    When server A restarts
    And token "h" sends "GET /api/v1/stacks/marked" through A
    Then it answers 200
    And the answer shows the stack "marked" drifted by the run "drift"
    When token "h" sends "GET /api/v1/runs/{drift}/changes-v2?input=%7B%22changePhase%22%3A%22DRIFT%22%7D" through A
    Then the answer's edges are the DRIFT changes "local_file.marker ADD"
    And the answer's change of "local_file.marker" drifted at the time kept as "since"

  @docker @op:stackIntegrationDriftDetectionCreate @op:workerPoolUpdate @case:success
  Scenario: A pool at its drift detection run limit holds a further drift run until the first ends
    Given token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And a Gitea repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "PUT /api/v1/worker-pools/{pool}" with '{"name":"Builders","space":"legacy","driftDetectionRunLimit":1}' through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"One","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","runnerImage":"{runner.test-support}","skipVendorBinaryDownload":true},"manageState":false}' through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Two","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","runnerImage":"{runner.test-support}","skipVendorBinaryDownload":true},"manageState":false}' through A
    And token "h" eventually reads the stack "one" tracking the commit kept as "seed" through A
    And token "h" eventually reads the stack "two" tracking the commit kept as "seed" through B
    And token "h" sends "POST /api/v1/stacks/one/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":false,"ignoreState":true}' through A
    And token "h" sends "POST /api/v1/stacks/two/drift-detection" with '{"schedule":["0 0 1 1 *"],"reconcile":false,"ignoreState":true}' through B
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" starts the launcher "l2" of the pool "pool" with the key of "csr" through B
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" eventually reads the worker "l2" of the pool "pool" as "IDLE" through A
    And the relay holds the runners' reports
    When the drift detection of "one" falls due
    Then the drift detection of "one" eventually fired 1 time
    And the drift detection of "one"'s latest PROPOSED run names "first"
    And the relay holds a report of the run "first"
    When the drift detection of "two" falls due
    Then the drift detection of "two" eventually fired 1 time
    And the drift detection of "two"'s latest PROPOSED run names "second"
    And token "h" eventually reads the run "second" in the state "READY" through A
    And the run "second" stays in the state "READY" for 10 seconds
    When the relay releases the runners' reports
    Then token "h" eventually reads the run "first" in the state "FAILED" through A
    And token "h" eventually reads the run "second" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, FAILED"

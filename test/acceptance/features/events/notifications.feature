@postgres @objectstore @vcs @notification-policies
Feature: Events reach the notification policies of their space
  A run's change of state is sent to each NOTIFICATION policy of the run's
  space and of the spaces it inherits from. No policy is attached for this.
  ref: decision 0015 § "One event model"

  Background:
    Given the release indexes serve the recorded fixtures

  Rule: While the installation has notification policies

    Background:
      Given two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
      And a certificate signing request for a P-256 key is kept as "csr"
      And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
      And the answer's id names "pool"
      And a Git repository "infra" with the files:
        | main.tf | terraform {} |
      And the head of "main" of "infra" is kept as "seed"
      And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through A
      And it answers 201
      And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A

    @op:policyCreatev2 @op:policySearchEvaluationRecords @op:policyEvaluationSample @case:failure
    Scenario: A notification policy that fails says so in its own evaluation
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Broken","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"message\": \"no channel\"} if true\n"}' through A
      And it answers 201
      And the answer's id names "broken"
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then it answers 200
      And the answer's id names "run"
      Then token "h" eventually reads that an evaluation of the policy "broken" failed with "Policy returned an invalid NOTIFICATION decision." through B

    @op:policyCreatev2 @case:denial
    Scenario: Without the option no notification policy is created or evaluated
      Given token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      And it answers 200
      And the answer's id names "run"
      And token "h" eventually reads the run "run" in the state "READY" through B
      And every event of the account has been routed
      And token "h" sends "POST /api/v1/policies" with '{"name":"Watcher","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nsample := true\ninbox contains {\"title\": \"canceled\"} if input.run_updated.state == \"CANCELED\"\n"}' through A
      And it answers 201
      And the answer's id names "watcher"
      When both servers restart with the features "notification-policies" switched off
      And token "h" sends "POST /api/v1/policies" with '{"name":"Refused","type":"NOTIFICATION","space":"legacy","body":"package infraweave\n"}' through A
      Then it answers a 403 problem "feature-disabled"
      When token "h" sends "POST /api/v1/policies" with '{"name":"Plans","type":"PLAN","space":"legacy","body":"package infraweave\n"}' through A
      Then it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs/{run}/cancel" with '{}' through B
      Then it answers 200
      When every event of the account has been routed
      Then the policy "watcher" was never evaluated

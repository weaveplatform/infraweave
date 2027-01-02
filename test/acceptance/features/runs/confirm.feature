@postgres @vcs
Feature: A tracked run waiting for confirmation is confirmed or discarded
  A tracked run whose plan changes something, on a stack that does not
  deploy automatically, waits in UNCONFIRMED holding its stack's run lock.
  A caller confirms it, after which the next poll of its pool's worker is
  assigned it to apply, or discards it, which ends it and releases the
  lock. Each names the run, or by default acts on the run that holds the
  stack's lock. Discarding all of a stack's runs discards each that waits,
  the unconfirmed run and those queued behind it, oldest first, with the
  note. A tracked run names the tracked runs of its branch created right
  before and after it. A run says whether it last changed its stack's
  state, and why it cannot be confirmed: a state other than UNCONFIRMED,
  a saved plan that has expired, an approval it waits for, or the
  caller's lack of RUN_CONFIRM. Here the scenario is the worker: it registers with the
  pool's key, claims the run, opens its specification for the in-run API
  token, and reports its phases through the worker API. The in-run API
  token authenticates only while its run plans, applies or performs, and
  takes no RUN_ action. The release indexes serve the recorded fixtures,
  so the run's specification names a Terraform release. The accountAdmin key is
  space-admin on the account's top space; the noRole key holds only the
  bindings a scenario gives it. Stack infra lives in legacy and runs on
  the pool.
  ref: decision 0008
  ref: decision 0016

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And the noRole key is exchanged through A for token "m"
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "READY" through A
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    And the answer assigns the run "run", its run token kept as "rt"
    And token "rt" sends "GET /worker/v1/runs/{run}/spec" through A
    And the specification's sealed part opens with the key of "csr" to an in-run API token, kept as "it"
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
    And it answers 200
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through A
    And it answers 200
    And the answer's action is '"execute"'
    And the answer's state is '"PLANNING"'

  @op:runConfirm @op:run @case:success
  Scenario: Confirming the run that holds the lock assigns it to a worker to apply
    When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":1,"change":0,"delete":0,"import":0,"outputs":false}}' through B
    Then it answers 200
    And the answer's action is '"pause"'
    And the answer's state is '"UNCONFIRMED"'
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's canConfirm is 'true'
    And the answer leaves out "confirmBlocker"
    And the answer's expired is 'false'
    And the answer's allowedActions is '["RUN_CONFIRM","RUN_DISCARD","RUN_TARGETED_REPLAN","RUN_PRIORITIZE_SET","RUN_COMMENT"]'
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"note":"Looks good"}' through B
    Then it answers 200
    And the answer's id is '"{run}"'
    And the answer's state is '"CONFIRMED"'
    And the answer's allowedActions is '["RUN_PRIORITIZE_SET","RUN_COMMENT"]'
    And the answer's last state transition's note is "Looks good"
    When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through A
    Then the answer assigns the run "run", its run token kept as "apply"
    And token "h" eventually reads the run "run" in the state "PREPARING_APPLY" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, PLANNING, UNCONFIRMED, CONFIRMED, PREPARING_APPLY"
    And the accountAdmin account's audit trail holds by the accountAdmin key:
      | action      | of        | times |
      | run.confirm | RUN {run} | 1     |

  @op:runDiscard @op:runTrigger @case:success
  Scenario: Discarding the run named ends it and releases the stack's lock
    When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":0,"change":1,"delete":0,"import":0,"outputs":false}}' through A
    Then the answer's state is '"UNCONFIRMED"'
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{run}","note":"Not this one"}' through B
    Then it answers 200
    And the answer's state is '"DISCARDED"'
    And the answer's allowedActions is '["RUN_RETRY_BLOCKING","RUN_COMMENT"]'
    And the answer's last state transition's note is "Not this one"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "next"
    Then token "h" eventually reads the run "next" in the state "READY" through B
    And the accountAdmin account's audit trail holds by the accountAdmin key:
      | action      | of        | times |
      | run.discard | RUN {run} | 1     |

  @op:runDiscardAll @case:success
  Scenario: Discarding all discards the unconfirmed run and the run queued behind it, oldest first, with the note
    When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":0,"change":1,"delete":0,"import":0,"outputs":false}}' through A
    Then the answer's state is '"UNCONFIRMED"'
    Given a commit to "main" of "infra" changing "main.tf"
    And the head of "main" of "infra" is kept as "pushed"
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{pushed}"}' through B
    And the answer's id names "queued"
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard-all" with '{"note":"A clean slate"}' through A
    Then it answers 200
    And the answer's discardedRuns is '[{"id":"{run}"},{"id":"{queued}"}]'
    And the answer's failedDiscarding is '[]'
    When token "h" sends "GET /api/v1/runs/{queued}" through B
    Then the answer's state is '"DISCARDED"'
    And the answer's last state transition's note is "A clean slate"
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard-all" through A
    Then it answers 200
    And the answer's discardedRuns is '[]'
    And the accountAdmin account's audit trail holds by the accountAdmin key:
      | action          | of           | times |
      | run.discard_all | RUN {run}    | 1     |
      | run.discard_all | RUN {queued} | 1     |

  @op:runConfirm @op:runDiscard @case:denial
  Scenario: A space reader neither confirms nor discards the run
    Given the noRole key is space-reader on the space "legacy"
    When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":0,"change":0,"delete":1,"import":0,"outputs":false}}' through A
    Then the answer's state is '"UNCONFIRMED"'
    When token "m" sends "POST /api/v1/stacks/infra/runs/confirm" with '{}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"RUN_CONFIRM"'
    When token "m" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{run}"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"RUN_DISCARD"'
    When token "h" sends "GET /api/v1/runs/{run}" through B
    Then the answer's state is '"UNCONFIRMED"'
    And the accountAdmin account's audit trail holds nothing by the noRole key

  @op:runConfirm @op:runDiscard @op:stack @case:denial
  Scenario: The run's own in-run API token reads its stack while the run plans, confirms and discards nothing, and ends when the run waits
    When token "it" sends "GET /api/v1/stacks/infra" through A
    Then it answers 200
    When token "it" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"RUN_CONFIRM"'
    When token "it" sends "POST /api/v1/stacks/infra/runs/discard" with '{}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"RUN_DISCARD"'
    When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":2,"change":0,"delete":0,"import":0,"outputs":false}}' through B
    Then the answer's state is '"UNCONFIRMED"'
    When token "it" sends "GET /api/v1/stacks/infra" through A
    Then it answers a 401 problem "unauthenticated"

  @op:runConfirm @op:runDiscard @case:failure
  Scenario: A run that does not wait for confirmation, a run of another stack, an unknown run and a stack with no blocking run are refused
    Given token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Other","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}"},"manageState":false}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{}' through A
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{run}"}' through B
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "POST /api/v1/stacks/other/runs/confirm" with '{"run":"{run}"}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"01JBQ6Q4V2ZK5Y3W8N7M6P5R4T"}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/stacks/other/runs/discard" with '{}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}","approve":true}' through B
    Then it answers a 400 problem "invalid-request"

  @op:run @op:stackRuns @case:success
  Scenario: A tracked run names the tracked runs beside it, a proposed run none, and the one that last changed the stack's state
    Given a commit to "main" of "infra" changing "main.tf"
    And the head of "main" of "infra" is kept as "second"
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{second}"}' through A
    And it answers 200
    And the answer's id names "proposed"
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{second}"}' through B
    And it answers 200
    And the answer's id names "queued"
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then it answers 200
    And the answer leaves out "previous"
    And the answer's next is '{"id":"{queued}"}'
    And the answer's isMostRecent is 'true'
    And the answer's canConfirm is 'false'
    And the answer's confirmBlocker is '"this run is not confirmable"'
    When token "h" sends "GET /api/v1/runs/{queued}" through B
    Then it answers 200
    And the answer's previous is '{"id":"{run}"}'
    And the answer leaves out "next"
    And the answer's isMostRecent is 'false'
    When token "h" sends "GET /api/v1/runs/{proposed}" through A
    Then it answers 200
    And the answer leaves out "previous"
    And the answer leaves out "next"
    And the answer's isMostRecent is 'false'

  @objectstore
  @op:run @op:runConfirm @case:failure
  Scenario: A run whose saved plan expired answers expired and cannot be confirmed, only discarded
    Given token "rt" uploads the workspace "workspace" of the run "run" in state version 5 holding "saved plan" through A
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":1,"change":0,"delete":0,"import":0,"outputs":false}}' through B
    And the answer's state is '"UNCONFIRMED"'
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's expired is 'false'
    And the answer's canConfirm is 'true'
    Given the saved workspace of the run "run" expires
    When token "h" sends "GET /api/v1/runs/{run}" through B
    Then the answer's expired is 'true'
    And the answer's canConfirm is 'false'
    And the answer's confirmBlocker is '"a confirm needs the plan the run saved, which has expired"'
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "the plan the run saved, which has expired"
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{run}"}' through B
    Then it answers 200
    And the answer's state is '"DISCARDED"'
    And the answer's expired is 'false'

  @op:run @case:failure
  Scenario: A run waiting for an approval, or read by a caller without RUN_CONFIRM, says so
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Confirm review","type":"APPROVAL","space":"legacy","body":"package infraweave\napprove if { count(input.reviews.current.approvals) > 0 }\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    And token "h" sends "PUT /api/v1/stacks/infra/policies/{policy}" through B
    And it answers 200
    When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":1,"change":0,"delete":0,"import":0,"outputs":false}}' through B
    Then the answer's state is '"UNCONFIRMED"'
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's canConfirm is 'false'
    And the answer's confirmBlocker is '"confirmation needs approval from every applicable policy"'
    When token "h" sends "POST /api/v1/stacks/infra/runs/review" with '{"run":"{run}","decision":"APPROVE"}' through B
    Then it answers 200
    When token "h" sends "GET /api/v1/runs/{run}" through A
    Then the answer's canConfirm is 'true'
    Given the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/runs/{run}" through B
    Then the answer's canConfirm is 'false'
    And the answer's confirmBlocker is '"You may not perform RUN_CONFIRM here."'

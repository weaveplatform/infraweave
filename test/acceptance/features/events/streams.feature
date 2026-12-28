@postgres @objectstore @vcs
Feature: A client follows a run's log, its state and a pool's queue on an open connection
  Five streams of server-sent events tell a client what changed without
  polling: a run's log, a run's state, a stack's runs, and the queues of a
  private pool and of the public pool. Any server serves any stream, whichever
  server the change went through. A client that reconnects with the ID of its
  last message goes on after it, on any server; when that message is no
  longer kept, or a stream of events held too much for the client, it reads
  the state again. A message is only sent while its reader may read its
  space. The accountAdmin key is space-admin on the account's top space; the
  noRole key holds only the bindings a scenario gives it.
  ref: decision 0006
  ref: decision 0015

  Rule: On a run that a private pool's worker carries out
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
      And the launcher "l" registers with the key of "csr" and the certificate "cert" as the worker "w" through A
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
      And the answer's id names "run"
      And token "h" eventually reads the run "run" in the state "READY" through A
      And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
      And the answer assigns the run "run", its run token kept as "rt"
      And token "rt" sends "GET /worker/v1/runs/{run}/spec" through A
      And the specification's sealed part opens with the key of "csr" to an in-run API token, kept as "it"
      And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
      And it answers 200
      And token "rt" writes log chunk 0 of the run "run" in state version 4 at 1800000000 holding "Initializing the backend...\n" through A
      And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through B
      And the answer's state is '"PLANNING"'
      And the events so far have reached every consumer

    @op:runLogsStream @case:success
    Scenario: A run's log arrives whole and in order through a server that did not take it, and equals what a poll reads
      Given token "rt" writes log chunk 0 of the run "run" in state version 5 at 1800000010 holding "\x1b[1mPlan:\x1b[0m 1 to add\nline two\n" through B
      When token "h" opens the stream "raw" of "GET /api/v1/runs/{run}/logs/stream" through A
      And token "h" opens the stream "plain" of "GET /api/v1/runs/{run}/logs/stream?sanitize=true" through A
      And token "rt" writes log chunk 2 of the run "run" in state version 5 at 1800000012 holding "line four\n" through B
      And token "rt" writes log chunk 1 of the run "run" in state version 5 at 1800000011 holding "line three\n" through B
      Then the stream "plain" eventually holds the whole log:
        """
        == QUEUED 1
        == READY 2
        == PREPARING 3
        == INITIALIZING 4
        Initializing the backend...
        == PLANNING 5
        Plan: 1 to add
        line two
        line three
        line four
        """
      When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":1,"change":0,"delete":0,"import":0,"outputs":false}}' through B
      And token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{run}"}' through B
      Then the stream "plain" eventually holds the whole log:
        """
        == QUEUED 1
        == READY 2
        == PREPARING 3
        == INITIALIZING 4
        Initializing the backend...
        == PLANNING 5
        Plan: 1 to add
        line two
        line three
        line four
        No plan policies to evaluate
        == UNCONFIRMED 6
        == DISCARDED 7
        """
      And the stream "plain" eventually ends with "finished"
      And the stream "raw" eventually ends with "finished"
      And the stream "raw" holds each state's log as token "h" reads it through B

    @op:runLogsStream @case:success
    Scenario: A client whose server stops goes on with the log on the other server, without a gap or a repeat
      Given token "rt" writes log chunk 0 of the run "run" in state version 5 at 1800000010 holding "one\n" through A
      And token "h" opens the stream "log" of "GET /api/v1/runs/{run}/logs/stream" through B
      And the stream "log" eventually holds the whole log:
        """
        == QUEUED 1
        == READY 2
        == PREPARING 3
        == INITIALIZING 4
        Initializing the backend...
        == PLANNING 5
        one
        """
      When server B stops
      Then the stream "log" eventually ends with "shutdown"
      When token "rt" writes log chunk 1 of the run "run" in state version 5 at 1800000011 holding "two\n" through A
      And the stream "log" goes on with token "h" through A
      And token "rt" writes log chunk 2 of the run "run" in state version 5 at 1800000012 holding "three\n" through A
      Then the stream "log" eventually holds the whole log:
        """
        == QUEUED 1
        == READY 2
        == PREPARING 3
        == INITIALIZING 4
        Initializing the backend...
        == PLANNING 5
        one
        two
        three
        """

    @op:runStream @op:stackRunsStream @op:workerPoolStream @case:success
    Scenario: A change through one server reaches the streams of the run, its stack and its pool on the other
      Given token "h" opens the stream "run" of "GET /api/v1/runs/{run}/stream" through A
      And token "h" opens the stream "stack" of "GET /api/v1/stacks/infra/runs/stream" through A
      And token "h" opens the stream "pool" of "GET /api/v1/worker-pools/{pool}/stream" through A
      When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":1,"change":0,"delete":0,"import":0,"outputs":false}}' through B
      Then the stream "run" eventually holds "run {run} UNCONFIRMED"
      And the stream "stack" eventually holds "run {run} UNCONFIRMED"
      And the stream "pool" eventually holds "run {run} UNCONFIRMED"
      When token "h" sends "PUT /api/v1/worker-pools/{pool}/workers/{l}/drain" with '{"drain":true}' through B
      And it answers 200
      Then the stream "pool" eventually holds "run {run} UNCONFIRMED; worker drained DRAINED"
      And the stream "run" holds "run {run} UNCONFIRMED" after its next comment

    @op:stackRunsStream @op:runStream @op:workerPoolStream @case:success
    Scenario: A stream that goes on after its last message sends every later event once, and starts again when that message is no longer kept
      Given token "h" opens the stream "stack" of "GET /api/v1/stacks/infra/runs/stream" through A
      And token "h" opens the stream "run" of "GET /api/v1/runs/{run}/stream" through A
      And the stream "stack" is disconnected
      And the stream "run" is disconnected
      When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":1,"change":0,"delete":0,"import":0,"outputs":false}}' through B
      And the stream "stack" goes on with token "h" through B
      And the stream "run" goes on with token "h" through B
      And token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{run}"}' through A
      Then the stream "stack" eventually holds "run {run} DISCARDED; run {run} UNCONFIRMED"
      And the stream "run" eventually holds "run {run} DISCARDED; run {run} UNCONFIRMED"
      When token "h" opens the stream "late" of "GET /api/v1/stacks/infra/runs/stream" after the message "01BX5ZZKBKACTAV9WEVGEMMVRZ" through A
      And token "h" opens the stream "garbled" of "GET /api/v1/worker-pools/{pool}/stream" after the message "nope" through B
      Then the stream "late" eventually holds "reset"
      And the stream "garbled" eventually holds "reset"

    @op:stackRunsStream @case:success
    Scenario: An event the servers were not told about reaches a stream once they listen again
      Given token "h" opens the stream "stack" of "GET /api/v1/stacks/infra/runs/stream" through A
      When the servers lose their listening connections while token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":1,"change":0,"delete":0,"import":0,"outputs":false}}' through B
      Then the stream "stack" eventually holds "run {run} UNCONFIRMED"

    @op:stackRunsStream @case:success
    Scenario: A quiet stream stays open past the time an ordinary answer has
      Given token "h" opens the stream "stack" of "GET /api/v1/stacks/infra/runs/stream" through A
      Then the stream "stack" stays open for 5 more comments
      When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":1,"change":0,"delete":0,"import":0,"outputs":false}}' through B
      Then the stream "stack" eventually holds "run {run} UNCONFIRMED"

    @op:stackRunsStream @op:runLogsStream @op:runStream @op:workerPoolStream @case:denial
    Scenario: A stream sends nothing more once its reader loses access, and ends when its token does
      Given token "m" sends "GET /api/v1/stacks/infra/runs/stream" through A
      And it answers a 404 problem "not-found"
      And token "m" sends "GET /api/v1/runs/{run}/logs/stream" through B
      And it answers a 404 problem "not-found"
      And token "m" sends "GET /api/v1/runs/{run}/stream" through A
      And it answers a 404 problem "not-found"
      And token "m" sends "GET /api/v1/worker-pools/{pool}/stream" through B
      And it answers a 404 problem "not-found"
      And token "it" sends "GET /api/v1/stacks/infra/runs/stream" through A
      And it answers a 403 problem "forbidden"
      And token "it" sends "GET /api/v1/runs/{run}/logs/stream" through A
      And it answers a 403 problem "forbidden"
      And token "it" sends "GET /api/v1/runs/{run}/stream" through A
      And it answers a 403 problem "forbidden"
      And token "it" sends "GET /api/v1/worker-pools/{pool}/stream" through A
      And it answers a 403 problem "forbidden"
      And token "h" sends "POST /api/v1/api-key-role-bindings" with '{"apiKeyID":"01KACME000000000000000000A","roleID":"space-reader","spaceID":"legacy"}' through A
      And the answer's id names "binding"
      And token "m" opens the stream "stack" of "GET /api/v1/stacks/infra/runs/stream" through A
      And token "m" opens the stream "log" of "GET /api/v1/runs/{run}/logs/stream" through B
      And another key of the accountAdmin tenant, which expires in 20 seconds, is exchanged through A for token "short"
      And token "short" opens the stream "brief" of "GET /api/v1/runs/{run}/stream" through B
      And token "rt" writes log chunk 0 of the run "run" in state version 5 at 1800000010 holding "one\n" through A
      And the stream "log" eventually holds the whole log:
        """
        == QUEUED 1
        == READY 2
        == PREPARING 3
        == INITIALIZING 4
        Initializing the backend...
        == PLANNING 5
        one
        """
      When token "h" sends "DELETE /api/v1/api-key-role-bindings/{binding}" through B
      And token "rt" writes log chunk 1 of the run "run" in state version 5 at 1800000011 holding "two\n" through A
      And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":1,"change":0,"delete":0,"import":0,"outputs":false}}' through B
      Then the stream "brief" eventually holds "run {run} UNCONFIRMED"
      And the stream "stack" holds "" after its next comment
      And the stream "log" eventually holds the whole log:
        """
        == QUEUED 1
        == READY 2
        == PREPARING 3
        == INITIALIZING 4
        Initializing the backend...
        == PLANNING 5
        one
        """
      And the stream "brief" eventually ends with "unauthenticated"

    @op:runLogsStream @op:runStream @op:stackRunsStream @op:workerPoolStream @case:failure
    Scenario: A twenty-first stream, a position that is not this log's, and an unknown run, stack or pool are refused
      Given token "h" has 20 streams of "GET /api/v1/runs/{run}/stream" open through A
      When token "h" sends "GET /api/v1/stacks/infra/runs/stream" through A
      Then it answers a 429 problem "rate-limited"
      When token "h" sends "GET /api/v1/runs/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T/logs/stream" through B
      Then it answers a 404 problem "not-found"
      When token "h" sends "GET /api/v1/runs/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T/stream" through B
      Then it answers a 404 problem "not-found"
      When token "h" sends "GET /api/v1/stacks/nope/runs/stream" through B
      Then it answers a 404 problem "not-found"
      When token "h" sends "GET /api/v1/worker-pools/01JBQ6Q4V2ZK5Y3W8N7M6P5R4T/stream" through B
      Then it answers a 404 problem "not-found"
      When token "h" asks for the stream of "GET /api/v1/runs/{run}/logs/stream" after the message "garbage" through B
      Then it answers a 400 problem "invalid-cursor"

  Rule: On the public pool
    Background:
      Given the release indexes serve the recorded fixtures
      And two infraweave servers, A and B, on one database, with an operator key and the settings '{"worker":{"public_pool":{"enabled":true}}}'
      And the operator key is exchanged through A for token "op"
      And the accountAdmin key is exchanged through B for token "h"
      And the noRole key is exchanged through A for token "m"
      And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
      And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":false,"parentSpace":"acme"}' through A
      And the answer's id is the space "team"
      And a certificate signing request for a P-256 key is kept as "csr"
      And token "op" sends "POST /operator/v1/public-worker-pool" with '{"certificateSigningRequest":"{csr}"}' through A
      And a Git repository "infra" with the files:
        | main.tf | terraform {} |
      And the head of "main" of "infra" is kept as "seed"
      And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","vendorConfig":{"terraform":{}}},"manageState":true}' through B
      And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Hidden","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","vendorConfig":{"terraform":{}}},"manageState":true}' through A

    @op:publicWorkerPoolStream @case:success @case:denial
    Scenario: The public pool's stream shows a reader the runs of the spaces they may read, and only those
      Given token "h" sends "POST /api/v1/api-key-role-bindings" with '{"apiKeyID":"01KACME000000000000000000A","roleID":"space-reader","spaceID":"legacy"}' through A
      And token "h" opens the stream "all" of "GET /api/v1/public-worker-pool/stream" through A
      And token "m" opens the stream "some" of "GET /api/v1/public-worker-pool/stream" through B
      When token "h" sends "POST /api/v1/stacks/hidden/runs" with '{"commitSha":"{seed}"}' through B
      And the answer's id names "hidden"
      And token "h" eventually reads the run "hidden" in the state "READY" through A
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
      And the answer's id names "seen"
      Then the stream "some" eventually holds "run {seen} QUEUED; run {seen} READY"
      And the stream "all" eventually holds "run {hidden} QUEUED; run {hidden} READY; run {seen} QUEUED; run {seen} READY"

    @op:publicWorkerPoolStream @case:failure
    Scenario: A tier without the public pool is refused its stream
      Given token "op" sends "POST /operator/v1/tiers" with '{"name":"Bare","features":["organization"],"limits":{}}' through A
      And it answers 201
      And token "op" gives the accountAdmin organization the tier "Bare" through A
      When token "op" turns billing on through A
      Then "GET /api/v1/public-worker-pool/stream" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"

@postgres @objectstore @vcs @chat-service-integration @chat-service:teams
Feature: A real Microsoft Teams team shows runs
  Each scenario runs against the team of the run's bot. The scenario adds the
  bot to the team, and makes and deletes its channels; Microsoft tells
  infraweave of it, signed as always. infraweave posts to a channel, and what
  the scenario checks is what Microsoft Graph returns for it afterwards. A
  command or a button is Microsoft's alone to sign, so none is here. The
  scenario is the worker.
  ref: decision 0015 § "Slack, Teams and pull requests"
  ref: decision 0016

  Background:
    Given the release indexes serve the recorded fixtures
    And the run's Teams team and two infraweave servers, A and B
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And token "h" enters the run's Teams bot through A, which is then added to the team

  @op:teamsAppConfigSet @op:teamsIntegration @case:success
  Scenario: A team connects when the bot is added to it, and is gone when the bot is removed
    Then token "h" eventually has the run's team with the run's channel through B
    When the run's bot is removed from the team
    Then token "h" eventually has no team through B

  @op:teamsIntegration @case:success
  Scenario: A channel that is made appears, and disappears when it is deleted
    Given token "h" eventually has the run's team with the run's channel through B
    When the channel "fresh" is made in the run's team
    Then token "h" eventually has the channel "fresh" of the run's team through B
    When the channel "fresh" is deleted from the run's team
    Then token "h" eventually has no channel "fresh" of the run's team through B

  Rule: What happens to a run shows in Teams

    Background:
      Given token "h" eventually has the run's team with the run's channel through B
      And a certificate signing request for a P-256 key is kept as "csr"
      And a Git repository "infra" with the files:
        | main.tf | terraform {} |
      And a commit to "main" of "infra" changing "one resource"
      And the head of "main" of "infra" is kept as "seed"
      And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
      And the answer's id names "pool"
      And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
      And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
      And it answers 201
      And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
      And the launcher "l" registers with the key of "csr" and the certificate "cert" through A

    @op:policyCreatev2 @op:runTrigger @case:success
    Scenario: A run's one message in Teams is edited in place until the run is finished
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nteams contains {\"channel_id\": \"{channel}\"} if input.run_updated.state == \"READY\"\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through B
      Then it answers 200
      And the answer's id names "run"
      And message 1 of the live Teams channel "runs" eventually says "READY"
      And message 1 of the live Teams channel "runs" is kept as "first"
      And message 1 of the live Teams channel "runs" says:
        | /stack/infra/run/{run} |
        | Infra                  |
      When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
      And the answer assigns the run "run", its run token kept as "rt"
      And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
      And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through A
      Then the answer's state is '"PLANNING"'
      And message 1 of the live Teams channel "runs" eventually says "PLANNING"
      When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":3,"change":0,"delete":0,"import":0,"outputs":false}}' through A
      Then the answer's state is '"FINISHED"'
      And message 1 of the live Teams channel "runs" eventually says "FINISHED"
      And message 1 of the live Teams channel "runs" is still the message "first"
      And message 1 of the live Teams channel "runs" says:
        | 3 to add, 0 to change, 0 to destroy |
      And every event of the account has been routed
      And the live Teams channel "runs" has 1 message

    @op:policyCreatev2 @op:runTrigger @case:success
    Scenario: Words of a policy's own are posted to Teams, and those with one thread key share a thread
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nteams contains {\"channel_id\": \"{channel}\", \"message\": sprintf(\"Now %s\", [input.run_updated.state]), \"thread_key\": input.run_updated.run.id} if input.run_updated.state in {\"READY\", \"CANCELED\"}\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through B
      Then it answers 200
      And the answer's id names "run"
      And message 1 of the live Teams channel "runs" eventually says "Now READY"
      When token "h" sends "POST /api/v1/stacks/infra/runs/{run}/cancel" with '{}' through A
      Then it answers 200
      And message 2 of the live Teams channel "runs" eventually says "Now CANCELED"
      And message 2 of the live Teams channel "runs" replies to message 1

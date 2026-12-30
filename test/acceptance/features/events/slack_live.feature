@postgres @objectstore @vcs @chat-service-integration @chat-service:slack
Feature: A real Slack workspace shows runs and takes commands
  Each scenario runs against the Slack workspace of the run's bot: infraweave
  posts to the channel, and what the scenario checks is what Slack returns
  for it afterwards. The account's own app, and what Slack would send of a
  command, a button and an accepted app, are the scenario's. Here the
  scenario is the worker.
  ref: decision 0015 § "Slack, Teams and pull requests"
  ref: decision 0016

  Background:
    Given the release indexes serve the recorded fixtures
    And the run's Slack workspace and two infraweave servers, A and B
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And token "h" connects the run's Slack workspace with an app of the account's own through A

  @op:slackAppConfigSet @op:slackOauthRedirect @op:slackIntegration @case:success
  Scenario: An account connects to the workspace the bot is in
    When token "h" sends "GET /api/v1/slack-integration" through B
    Then it answers 200
    And the answer's teamID is '"{workspace}"'
    And the answer's slackEnvironment is '"COMMERCIAL"'
    When token "h" sends "GET /api/v1/integrations-count" through B
    Then the answer's slack is '1'

  Rule: What happens to a run shows in Slack

    Background:
      Given a certificate signing request for a P-256 key is kept as "csr"
      And a Git repository "infra" with the files:
        | main.tf | terraform {} |
      And a commit to "main" of "infra" changing "<!here> & more"
      And the head of "main" of "infra" is kept as "seed"
      And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
      And the answer's id names "pool"
      And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
      And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
      And it answers 201
      And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
      And the launcher "l" registers with the key of "csr" and the certificate "cert" through A

    @op:policyCreatev2 @op:runTrigger @case:success
    Scenario: A run's one message is edited in place until the run is finished
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"channel_id\": \"{channel}\"} if input.run_updated.state == \"READY\"\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through B
      Then it answers 200
      And the answer's id names "run"
      And message 1 of the live channel "runs" eventually says "READY"
      And message 1 of the live channel "runs" is kept as "first"
      And message 1 of the live channel "runs" says:
        | /stack/infra/run/{run}\|write &lt;!here&gt; &amp; more> |
        | /stack/infra\|Infra>                                    |
      When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
      And the answer assigns the run "run", its run token kept as "rt"
      And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
      And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through A
      Then the answer's state is '"PLANNING"'
      And message 1 of the live channel "runs" eventually says "PLANNING"
      When token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":3,"change":0,"delete":0,"import":0,"outputs":false}}' through A
      Then the answer's state is '"FINISHED"'
      And message 1 of the live channel "runs" eventually says "FINISHED"
      And message 1 of the live channel "runs" is still the message "first"
      And message 1 of the live channel "runs" says:
        | 3 to add, 0 to change, 0 to destroy |
      And every event of the account has been routed
      And the live channel "runs" has 1 message

    @op:policyCreatev2 @op:runTrigger @case:success
    Scenario: Words of a policy's own are posted, and those with one thread key share a thread
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"channel_id\": \"{channel}\", \"message\": sprintf(\"*Now* <%s>\", [input.run_updated.state]), \"thread_key\": input.run_updated.run.id} if input.run_updated.state in {\"READY\", \"CANCELED\"}\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through B
      Then it answers 200
      And the answer's id names "run"
      And message 1 of the live channel "runs" eventually says "*Now* "
      And message 1 of the live channel "runs" says:
        | READY |
      When token "h" sends "POST /api/v1/stacks/infra/runs/{run}/cancel" with '{}' through A
      Then it answers 200
      And message 2 of the live channel "runs" eventually says "CANCELED"
      And message 2 of the live channel "runs" replies to message 1

    @op:policyCreatev2 @op:searchNotifications @case:failure
    Scenario: A channel that does not exist fails the delivery with Slack's own code
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"channel_id\": \"C00NOSUCH00\"} if input.run_updated.state == \"READY\"\n"}' through A
      And it answers 201
      And the answer's id names "policy"
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through B
      Then it answers 200
      And token "h" eventually finds 1 open notification of "policy/{policy}", kept as "entry", through A
      And the notification "entry" has the title "A notification to slack could not be sent." and occurred 1 time
      And the notification "entry" has the body:
        """
        Slack answered channel_not_found to chat.postMessage
        """
      And the live channel "runs" has 0 messages

    @op:managedUserGroupIntegrationCreate @case:denial @case:success
    Scenario: A channel with read access follows a stack until it unsubscribes
      When the run's member sends "/infraweave subscribe infra" in the live channel through A
      Then the person is told 'You are not allowed to read this Stack, please adjust Slack permissions in your login policy or user management' through Slack as answer 1
      When token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"runs","integrationType":"SLACK","slackChannelID":"{channel}","accessRules":[{"space":"legacy","spaceAccessLevel":"READ"}]}' through A
      Then it answers 201
      When the run's member sends "/infraweave subscribe infra" in the live channel through B
      Then the channel is told 'Subscribed to infra' through Slack as answer 2
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through B
      Then it answers 200
      And message 1 of the live channel "runs" eventually says "READY"
      When the run's member sends "/infraweave unsubscribe infra" in the live channel through A
      Then the channel is told 'Unsubscribed from infra' through Slack as answer 3
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through B
      Then it answers 200
      And the answer's id names "unseen"
      And token "h" eventually reads the run "unseen" in the state "READY" through A
      And every event of the account has been routed
      And the live channel "runs" has 1 message

    @op:managedUserGroupIntegrationCreate @op:managedUserGroupIntegrationPatch @op:runConfirm @case:success @case:denial
    Scenario: The buttons show the changes to a reader, and apply the run for a writer
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"channel_id\": \"{channel}\"} if input.run_updated.state == \"UNCONFIRMED\"\n"}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"runs","integrationType":"SLACK","slackChannelID":"{channel}","accessRules":[{"space":"legacy","spaceAccessLevel":"READ"}]}' through A
      And it answers 201
      And the answer's id names "grant"
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
      And it answers 200
      And the answer's id names "run"
      And token "h" eventually reads the run "run" in the state "READY" through A
      And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
      And the answer assigns the run "run", its run token kept as "rt"
      And token "rt" sends "GET /worker/v1/runs/{run}/spec" through A
      And the specification names the run "run" of the accountAdmin account, kept as "acct"
      And the specification's sealed part opens with the key of "csr" to the run's artifact key, kept as "ak"
      And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
      And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through A
      And the answer's state is '"PLANNING"'
      And token "rt" commits the changes of the recorded terraform plan "all", sealed with the artifact key "ak", for the run "run" of the account "acct" in state version 5 through B
      And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":3,"change":0,"delete":0,"import":0,"outputs":false}}' through A
      And the answer's state is '"UNCONFIRMED"'
      And message 1 of the live channel "runs" eventually says "run.confirm"
      And message 1 of the live channel "runs" is kept as "first"
      When the run's member presses "run.show_changes" on message 1 of the live channel "runs" through A
      Then message 1 of the live channel "runs" eventually says "run.hide_changes"
      When the run's member presses "run.confirm" on message 1 of the live channel "runs" through A
      Then the person is told 'You are not allowed to write to this Stack, please adjust Slack permissions in your login policy or user management' through Slack as answer 1
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
      When token "h" sends "PATCH /api/v1/managed-user-group-integrations/{grant}" with '{"accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      Then it answers 200
      When the run's member presses "run.confirm" on message 1 of the live channel "runs" through B
      Then token "h" eventually reads the run "run" in the state "CONFIRMED" through A
      When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through A
      Then the answer assigns the run "run", its run token kept as "apply"
      And token "apply" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"APPLYING","stateVersion":8}' through B
      And it answers 200
      And message 1 of the live channel "runs" eventually says "APPLYING"
      And message 1 of the live channel "runs" is still the message "first"
      And message 1 of the live channel "runs" does not say:
        | run.confirm |

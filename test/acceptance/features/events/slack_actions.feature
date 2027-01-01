@postgres @objectstore @vcs
Feature: Acting on runs from Slack
  A command and the buttons of a run's message do what the person and the
  channel may do, and nothing else. Whoever is refused is told alone. Slack
  is answered at once, and the rest follows in the queue of either server.
  Here the scenario is the worker.
  ref: decision 0015 § "Slack, Teams and pull requests"

  Background:
    Given the release indexes serve the recorded fixtures
    And Slack and two infraweave servers, A and B, with an app of the installation's
    And Slack has the channel "C0OPS" named "ops"
    And Slack knows "U0GRACE" of the workspace "T0ONE" as "grace"
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And token "h" connects the Slack workspace "T0ONE" with the app "installation" through A
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And it answers 201
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A

  Rule: A command does what its channel and person may

    @op:managedUserGroupIntegrationCreate @case:success
    Scenario: A channel that may write subscribes, triggers and unsubscribes
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And it answers 201
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave help" in the channel "C0OPS" through B
      Then the person is told at once:
        | /infraweave subscribe &lt;stack&gt;   |
        | /infraweave unsubscribe &lt;stack&gt; |
        | /infraweave trigger &lt;stack&gt;     |
        | /infraweave help                      |
        | docs/implementation/slack.md          |
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave subscribe infra" in the channel "C0OPS" through A
      Then the channel is told 'Subscribed to infra' as answer 1
      And the accountAdmin account's audit trail holds "stack.chat_subscribe"
      When token "h" sends "GET /api/v1/stacks/infra" through B
      Then the answer's integrations.slack is '{"activated":true,"channelNames":["ops"]}'
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave trigger infra" in the channel "C0OPS" through B
      Then message 1 of the channel "C0OPS" eventually says "READY"
      And message 1 of the channel "C0OPS" says:
        | Slack user U0GRACE (grace) |
      And every Slack request is done and 1 was answered
      And the accountAdmin account's audit trail holds "run.trigger"
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave unsubscribe infra" in the channel "C0OPS" through A
      Then the channel is told 'Unsubscribed from infra' as answer 2
      And the accountAdmin account's audit trail holds "stack.chat_unsubscribe"

    @op:managedUserGroupIntegrationCreate @op:managedUserGroupIntegrationDelete @case:denial
    Scenario: Without a grant nothing is allowed, a read grant subscribes only, and a removed grant allows nothing
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave subscribe infra" in the channel "C0OPS" through A
      Then the person is told 'You are not allowed to read this Stack, please adjust Slack permissions in your login policy or user management' as answer 1
      When token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[{"space":"legacy","spaceAccessLevel":"READ"}]}' through A
      Then it answers 201
      And the answer's id names "grant"
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave trigger infra" in the channel "C0OPS" through B
      Then the person is told 'You are not allowed to write to this Stack, please adjust Slack permissions in your login policy or user management' as answer 2
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave subscribe infra" in the channel "C0OPS" through B
      Then the channel is told 'Subscribed to infra' as answer 3
      When token "h" sends "DELETE /api/v1/managed-user-group-integrations/{grant}" through B
      Then it answers 200
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave unsubscribe infra" in the channel "C0OPS" through A
      Then the person is told 'You are not allowed to read this Stack, please adjust Slack permissions in your login policy or user management' as answer 4
      When token "h" sends "GET /api/v1/stacks/infra/runs" through A
      Then it answers 200
      And the answer's items is '[]'

    @op:managedUserGroupIntegrationCreate @op:managedUserUpdate @case:denial @case:success
    Scenario: A grant is not for the people of another company in a shared channel, unless they are managed users
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And it answers 201
      And Slack knows "U0EVE" of the workspace "T0OTHER" as "eve"
      When "U0EVE" of the workspace "T0ONE" sends "/infraweave trigger infra" in the channel "C0OPS" through A
      Then the person is told 'You are not allowed to write to this Stack, please adjust Slack permissions in your login policy or user management' as answer 1
      When token "h" sends "GET /api/v1/stacks/infra/runs" through B
      Then the answer's items is '[]'
      Given the accountAdmin account's member has a browser session, admitted to accountAdmin alone
      And token "h" sends "GET /api/v1/managed-users" through A
      And the answer lists the managed user "alice", kept as "member"
      And token "h" sends "PUT /api/v1/managed-users/{member}" with '{"accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}],"slackMemberID":"U0EVE"}' through B
      And it answers 200
      When "U0EVE" of the workspace "T0ONE" sends "/infraweave trigger infra" in the channel "C0OPS" through B
      Then every Slack request is done and 1 was answered
      And the accountAdmin account's audit trail holds "run.trigger" by "slack::U0EVE", shown as "eve"

    @op:managedUserGroupIntegrationCreate @case:failure
    Scenario: An unknown stack or workspace, and a private channel the app is not in, are explained to the person
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"private","integrationType":"SLACK","slackChannelID":"C0SECRET","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave trigger nothing" in the channel "C0OPS" through A
      Then the person is told 'Sorry, we could not find the stack or Slack integration' as answer 1
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave subscribe infra" in the channel "C0SECRET" through B
      Then the person is told 'Could not find channel ID "C0SECRET". Have you forgotten to add the infraweave app to a private channel?' as answer 2
      When "U0GRACE" of the workspace "T0OTHER" sends "/infraweave trigger infra" in the channel "C0OPS" through B
      Then the person is told at once:
        | Sorry, we could not find the stack or Slack integration |
      And every Slack request is done and 2 were answered

    @op:managedUserUpdate @case:success
    Scenario: A managed user acts with their own permissions in a channel without a grant
      Given the accountAdmin account's member has a browser session, admitted to accountAdmin alone
      And token "h" sends "GET /api/v1/managed-users" through A
      And the answer lists the managed user "alice", kept as "member"
      And token "h" sends "PUT /api/v1/managed-users/{member}" with '{"accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}],"slackMemberID":"U0GRACE"}' through B
      And it answers 200
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave trigger infra" in the channel "C0OPS" through A
      Then every Slack request is done and 0 were answered
      And the accountAdmin account's audit trail holds "run.trigger" by "slack::U0GRACE", shown as "grace"

    @op:policyCreatev2 @op:policyPatch @case:denial @case:success
    Scenario: Under a login policy the policy decides, and refuses when it fails
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"LOGIN","body":"package infraweave\nallow if input.slack.user.id == \"U0GRACE\"\nroles[\"legacy\"][\"space-writer\"] if input.slack.channel.id == \"C0OPS\"\n"}' through A
      And it answers 201
      And the answer's id names "login"
      And token "h" sends "POST /api/v1/account/update-authorization-scheme" with '{"schema":"LOGIN_POLICIES"}' through B
      And it answers 200
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave subscribe infra" in the channel "C0OPS" through A
      Then the channel is told 'Subscribed to infra' as answer 1
      Given Slack knows "U0ADA" of the workspace "T0ONE" as "ada"
      When "U0ADA" of the workspace "T0ONE" sends "/infraweave trigger infra" in the channel "C0OPS" through B
      Then the person is told 'You are not allowed to write to this Stack, please adjust Slack permissions in your login policy or user management' as answer 2
      When token "h" sends "PATCH /api/v1/policies/{login}" with '{"body":"package infraweave\nallow := true if input.slack.user.id\nallow := false if input.slack.channel.id\nroles[\"legacy\"][\"space-writer\"] if true\n"}' through B
      Then it answers 200
      When "U0GRACE" of the workspace "T0ONE" sends "/infraweave trigger infra" in the channel "C0OPS" through A
      Then the person is told 'You are not allowed to write to this Stack, please adjust Slack permissions in your login policy or user management' as answer 3
      And every Slack request is done and 3 were answered

  Rule: A button changes the run it was shown for

    Background:
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"channel_id\": \"C0OPS\"} if input.run_updated.state == \"UNCONFIRMED\"\n"}' through A
      And it answers 201
      And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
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
      And message 1 of the channel "C0OPS" eventually says "run.confirm"

    @op:managedUserGroupIntegrationCreate @op:managedUserGroupIntegrationPatch @op:runConfirm @case:success @case:denial
    Scenario: A reader shows and hides the changes but cannot confirm, and a writer's confirmation counts once
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[{"space":"legacy","spaceAccessLevel":"READ"}]}' through A
      And it answers 201
      And the answer's id names "grant"
      When "U0GRACE" of the workspace "T0ONE" presses "run.show_changes" on message 1 of the channel "C0OPS" through A
      Then message 1 of the channel "C0OPS" eventually says "run.hide_changes"
      When "U0GRACE" of the workspace "T0ONE" presses "run.hide_changes" on message 1 of the channel "C0OPS" through B
      Then message 1 of the channel "C0OPS" eventually says "run.show_changes"
      When "U0GRACE" of the workspace "T0ONE" presses "run.confirm" on message 1 of the channel "C0OPS" through A
      Then the person is told 'You are not allowed to write to this Stack, please adjust Slack permissions in your login policy or user management' as answer 1
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
      When token "h" sends "PATCH /api/v1/managed-user-group-integrations/{grant}" with '{"accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      Then it answers 200
      When "U0GRACE" of the workspace "T0ONE" presses "run.confirm" on message 1 of the channel "C0OPS" through B
      And Slack sends the same request again through A
      Then token "h" reads through A that "Slack user U0GRACE (grace)" changed the run "run" to "CONFIRMED"
      And message 1 of the channel "C0OPS" eventually does not say "run.confirm"
      And message 1 of the channel "C0OPS" does not say:
        | run.discard |
        | UNCONFIRMED |
      And every Slack request is done and 1 was answered
      And the accountAdmin account's audit trail holds "run.confirm" by "slack::U0GRACE", shown as "grace"

    @op:managedUserGroupIntegrationCreate @op:runDiscard @case:success @case:failure
    Scenario: A discarded run stays discarded, and who comes late is told
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      When "U0GRACE" of the workspace "T0ONE" presses "run.discard" on message 1 of the channel "C0OPS" through B
      Then token "h" reads through A that "Slack user U0GRACE (grace)" changed the run "run" to "DISCARDED"
      And message 1 of the channel "C0OPS" eventually says "DISCARDED"
      When "U0GRACE" of the workspace "T0ONE" presses "run.confirm" for the run "{run}" on message 1 of the channel "C0OPS" through A
      Then the person is told 'The run is DISCARDED; a confirm or discard needs a run that waits for confirmation.' as answer 1
      And token "h" eventually reads the run "run" in the state "DISCARDED" through B
      And every Slack request is done and 1 was answered

    @op:managedUserGroupIntegrationCreate @op:runConfirm @case:denial
    Scenario: A run that lacks an approval, and a run of another account, are not confirmed
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And token "h" sends "POST /api/v1/policies" with '{"name":"Review","type":"APPROVAL","space":"legacy","body":"package infraweave\napprove if count(input.reviews.current.approvals) > 0\n"}' through A
      And the answer's id names "review"
      And token "h" sends "PUT /api/v1/stacks/infra/policies/{review}" through B
      And it answers 200
      When "U0GRACE" of the workspace "T0ONE" presses "run.confirm" on message 1 of the channel "C0OPS" through A
      Then the person is told 'The run is UNCONFIRMED; confirmation needs approval from every applicable policy.' as answer 1
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
      Given the otherAccount key is exchanged through A for token "o"
      And token "o" sends "POST /api/v1/stacks" with '{"input":{"name":"Theirs","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy"},"manageState":false}' through B
      And it answers 201
      And token "o" eventually reads the stack "theirs" tracking the commit kept as "seed" through A
      And token "o" sends "POST /api/v1/stacks/theirs/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through A
      And it answers 200
      And the answer's id names "theirs"
      When "U0GRACE" of the workspace "T0ONE" presses "run.discard" for the run "{theirs}" on message 1 of the channel "C0OPS" through B
      Then the person is told 'Sorry, we could not find the stack or Slack integration' as answer 2
      And every Slack request is done and 2 were answered

    @op:runConfirm @case:denial
    Scenario: A login policy that asks for the workspace refuses a person of another company
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Login","type":"LOGIN","body":"package infraweave\nallow if input.slack.team.id == \"T0ONE\"\nroles[\"legacy\"][\"space-writer\"] if input.slack.team.id == \"T0ONE\"\n"}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/account/update-authorization-scheme" with '{"schema":"LOGIN_POLICIES"}' through B
      And it answers 200
      And Slack knows "U0EVE" of the workspace "T0OTHER" as "eve"
      When "U0EVE" of the workspace "T0ONE" presses "run.confirm" on message 1 of the channel "C0OPS" through B
      Then the person is told 'You are not allowed to write to this Stack, please adjust Slack permissions in your login policy or user management' as answer 1
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through A
      When "U0GRACE" of the workspace "T0ONE" presses "run.confirm" on message 1 of the channel "C0OPS" through A
      Then every Slack request is done and 1 was answered

    @op:managedUserGroupIntegrationCreate @op:runConfirm @case:denial
    Scenario: A person of another company in a shared channel does not confirm a run
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C0OPS","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And it answers 201
      And Slack knows "U0EVE" of the workspace "T0OTHER" as "eve"
      When "U0EVE" of the workspace "T0ONE" presses "run.confirm" on message 1 of the channel "C0OPS" through B
      Then the person is told 'You are not allowed to write to this Stack, please adjust Slack permissions in your login policy or user management' as answer 1
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through A
      And every Slack request is done and 1 was answered

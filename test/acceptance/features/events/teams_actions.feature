@postgres @objectstore @vcs
Feature: Acting on runs from Microsoft Teams
  A command to the bot and the buttons of a run's card do what the person and
  the channel may do, and nothing else, as in Slack. Whoever is refused is told
  alone. What a card holds never says who acts or what they may do. Here the
  scenario is the worker.
  ref: decision 0015 § "Slack, Teams and pull requests"

  Background:
    Given the release indexes serve the recorded fixtures
    And Microsoft Teams and two infraweave servers, A and B, with a bot of the installation's
    And Teams knows "Grace" as a member
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And token "h" connects the team "Platform" with the channels "ops, random" to the installation's bot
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
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And it answers 201
      When "Grace" says "@infraweave help" in the Teams channel "ops" through B
      Then in Teams the person is told as answer 1 in "ops":
        | @infraweave subscribe <stack>   |
        | @infraweave unsubscribe <stack> |
        | @infraweave trigger <stack>     |
        | @infraweave help                |
        | docs/implementation/teams.md    |
      When "Grace" says "@infraweave  <b>subscribe</b>&nbsp; infra " in the Teams channel "ops" through A
      Then in Teams the channel is told 'Subscribed to infra' as answer 2 in "ops"
      And the accountAdmin account's audit trail holds "stack.chat_subscribe"
      When token "h" sends "GET /api/v1/stacks/infra" through B
      Then the answer's integrations.teams is '{"activated":true,"channelNames":["ops"]}'
      When "Grace" says "@infraweave trigger infra" in the Teams channel "ops" through B
      Then message 1 of the Teams channel "ops" eventually says "READY"
      And message 1 of the Teams channel "ops" says:
        | Teams user 66666666-6666-4666-8666-666666666666 (Grace) |
      And every Teams request is done and 2 were answered in "ops"
      And the accountAdmin account's audit trail holds "run.trigger"
      When "Grace" says "@infraweave unsubscribe infra" in the Teams channel "ops" through A
      Then in Teams the channel is told 'Unsubscribed from infra' as answer 3 in "ops"
      And the accountAdmin account's audit trail holds "stack.chat_unsubscribe"

    @op:managedUserGroupIntegrationCreate @op:managedUserGroupIntegrationDelete @case:denial
    Scenario: Without a grant nothing is allowed, a read grant subscribes only, and a removed grant allows nothing
      When "Grace" says "@infraweave subscribe infra" in the Teams channel "ops" through A
      Then in Teams the person is told 'You are not allowed to read this Stack, please adjust Teams permissions in your login policy or user management' as answer 1 in "ops"
      When token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"READ"}]}' through A
      Then it answers 201
      And the answer's id names "grant"
      When "Grace" says "@infraweave trigger infra" in the Teams channel "ops" through B
      Then in Teams the person is told 'You are not allowed to write to this Stack, please adjust Teams permissions in your login policy or user management' as answer 2 in "ops"
      When "Grace" says "@infraweave subscribe infra" in the Teams channel "ops" through B
      Then in Teams the channel is told 'Subscribed to infra' as answer 3 in "ops"
      When token "h" sends "DELETE /api/v1/managed-user-group-integrations/{grant}" through B
      Then it answers 200
      When "Grace" says "@infraweave unsubscribe infra" in the Teams channel "ops" through A
      Then in Teams the person is told 'You are not allowed to read this Stack, please adjust Teams permissions in your login policy or user management' as answer 4 in "ops"
      When token "h" sends "GET /api/v1/stacks/infra/runs" through A
      Then it answers 200
      And the answer's items is '[]'

    @op:managedUserGroupIntegrationCreate @op:managedUserUpdate @case:denial @case:success
    Scenario: A grant is not for the people of another company in a shared channel, unless they are managed users
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And it answers 201
      And Teams knows "Eve" as somebody of another tenant
      When "Eve" says "@infraweave trigger infra" in the Teams channel "ops" through A
      Then in Teams the person is told 'You are not allowed to write to this Stack, please adjust Teams permissions in your login policy or user management' as answer 1 in "ops"
      When token "h" sends "GET /api/v1/stacks/infra/runs" through B
      Then the answer's items is '[]'
      Given the accountAdmin account's member has a browser session, admitted to accountAdmin alone
      And token "h" sends "GET /api/v1/managed-users" through A
      And the answer lists the managed user "alice", kept as "member"
      And token "h" sends "PUT /api/v1/managed-users/{member}" with '{"accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}],"teamsUserID":"88888888-8888-4888-8888-888888888888"}' through B
      And it answers 200
      When "Eve" says "@infraweave trigger infra" in the Teams channel "ops" through B
      Then every Teams request is done and 1 was answered in "ops"
      And the accountAdmin account's audit trail holds "run.trigger" by "teams::88888888-8888-4888-8888-888888888888", shown as "Eve"

    @op:managedUserGroupIntegrationCreate @case:failure
    Scenario: An unknown stack is explained to the person, and a channel nobody told of is looked up
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"new","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:new@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      When "Grace" says "@infraweave trigger nothing" in the Teams channel "ops" through A
      Then in Teams the person is told 'Sorry, we could not find the stack or Teams integration' as answer 1 in "ops"
      Given Teams does not support private messages for "Grace"
      When "Grace" says "@infraweave trigger nothing" in the Teams channel "ops" through B
      Then in Teams the channel is told 'Sorry, we could not find the stack or Teams integration' as answer 2 in "ops"
      Given the team "Platform" has a channel "new" that Teams told nobody about
      When "Grace" says "@infraweave subscribe infra" in the Teams channel "new" through B
      Then in Teams the channel is told 'Subscribed to infra' as answer 1 in "new"
      And every Teams request is done and 2 were answered in "ops"

    @op:managedUserUpdate @case:success
    Scenario: A managed user acts with their own permissions in a channel without a grant
      Given the accountAdmin account's member has a browser session, admitted to accountAdmin alone
      And token "h" sends "GET /api/v1/managed-users" through A
      And the answer lists the managed user "alice", kept as "member"
      And token "h" sends "PUT /api/v1/managed-users/{member}" with '{"accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}],"teamsUserID":"66666666-6666-4666-8666-666666666666"}' through B
      And it answers 200
      When "Grace" says "@infraweave trigger infra" in the Teams channel "ops" through A
      Then every Teams request is done and 0 were answered in "ops"
      And the accountAdmin account's audit trail holds "run.trigger" by "teams::66666666-6666-4666-8666-666666666666", shown as "Grace"

    @op:policyCreatev2 @op:policyPatch @case:denial @case:success
    Scenario: Under a login policy the policy decides, and refuses when it fails
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"LOGIN","body":"package infraweave\nallow if input.teams.user.id == \"66666666-6666-4666-8666-666666666666\"\nroles[\"legacy\"][\"space-writer\"] if input.teams.channel.id == \"19:ops@thread.tacv2\"\n"}' through A
      And it answers 201
      And the answer's id names "login"
      And token "h" sends "POST /api/v1/account/update-authorization-scheme" with '{"schema":"LOGIN_POLICIES"}' through B
      And it answers 200
      When "Grace" says "@infraweave subscribe infra" in the Teams channel "ops" through A
      Then in Teams the channel is told 'Subscribed to infra' as answer 1 in "ops"
      Given Teams knows "Ada" as a member
      When "Ada" says "@infraweave trigger infra" in the Teams channel "ops" through B
      Then in Teams the person is told 'You are not allowed to write to this Stack, please adjust Teams permissions in your login policy or user management' as answer 2 in "ops"
      When token "h" sends "PATCH /api/v1/policies/{login}" with '{"body":"package infraweave\nallow := true if input.teams.user.id\nallow := false if input.teams.channel.id\nroles[\"legacy\"][\"space-writer\"] if true\n"}' through B
      Then it answers 200
      When "Grace" says "@infraweave trigger infra" in the Teams channel "ops" through A
      Then in Teams the person is told 'You are not allowed to write to this Stack, please adjust Teams permissions in your login policy or user management' as answer 3 in "ops"
      And every Teams request is done and 3 were answered in "ops"

  Rule: A button changes the run it was shown for

    Background:
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nteams contains {\"channel_id\": \"19:ops@thread.tacv2\"} if input.run_updated.state == \"UNCONFIRMED\"\n"}' through A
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
      And message 1 of the Teams channel "ops" eventually says "run.confirm"

    @op:managedUserGroupIntegrationCreate @op:managedUserGroupIntegrationPatch @op:runConfirm @case:success @case:denial
    Scenario: A reader shows and hides the changes but cannot confirm, and a writer's confirmation counts once
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"READ"}]}' through A
      And it answers 201
      And the answer's id names "grant"
      When "Grace" presses "run.show_changes" on message 1 of the Teams channel "ops" through A
      Then the press is answered with a card that says:
        | run.hide_changes |
        | run.confirm      |
      And message 1 of the Teams channel "ops" eventually says "run.hide_changes"
      When "Grace" presses "run.hide_changes" on message 1 of the Teams channel "ops" through B
      Then message 1 of the Teams channel "ops" eventually says "run.show_changes"
      When "Grace" presses "run.confirm" on message 1 of the Teams channel "ops" through A
      Then the press is answered 'You are not allowed to write to this Stack, please adjust Teams permissions in your login policy or user management'
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
      When token "h" sends "PATCH /api/v1/managed-user-group-integrations/{grant}" with '{"accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      Then it answers 200
      When "Grace" presses "run.confirm" on message 1 of the Teams channel "ops" through B
      And Teams sends the same request again through A
      Then the press is answered with a card that says:
        | /stack/infra/run/{run} |
      And token "h" reads through A that "Teams user 66666666-6666-4666-8666-666666666666 (Grace)" changed the run "run" to "CONFIRMED"
      And message 1 of the Teams channel "ops" eventually does not say "run.confirm"
      And message 1 of the Teams channel "ops" does not say:
        | run.discard |
        | UNCONFIRMED |
      And every Teams request is done and 0 were answered in "ops"
      And the accountAdmin account's audit trail holds "run.confirm" by "teams::66666666-6666-4666-8666-666666666666", shown as "Grace"

    @op:managedUserGroupIntegrationCreate @op:runDiscard @case:success @case:failure
    Scenario: A discarded run stays discarded, and who comes late is told
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      When "Grace" presses "run.discard" on message 1 of the Teams channel "ops" through B
      Then token "h" reads through A that "Teams user 66666666-6666-4666-8666-666666666666 (Grace)" changed the run "run" to "DISCARDED"
      And message 1 of the Teams channel "ops" eventually says "DISCARDED"
      When "Grace" presses "run.confirm" on the first card of message 1 of the Teams channel "ops" through A
      Then the press is answered 'The run is DISCARDED; a confirm or discard needs a run that waits for confirmation.'
      And token "h" eventually reads the run "run" in the state "DISCARDED" through B
      And every Teams request is done and 0 were answered in "ops"

    @op:managedUserGroupIntegrationCreate @op:runConfirm @case:denial
    Scenario: A run that lacks an approval, and a run of another account, are not confirmed
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And token "h" sends "POST /api/v1/policies" with '{"name":"Review","type":"APPROVAL","space":"legacy","body":"package infraweave\napprove if count(input.reviews.current.approvals) > 0\n"}' through A
      And the answer's id names "review"
      And token "h" sends "PUT /api/v1/stacks/infra/policies/{review}" through B
      And it answers 200
      When "Grace" presses "run.confirm" on message 1 of the Teams channel "ops" through A
      Then the press is answered 'The run is UNCONFIRMED; confirmation needs approval from every applicable policy.'
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
      Given the otherAccount key is exchanged through A for token "o"
      And token "o" sends "POST /api/v1/stacks" with '{"input":{"name":"Theirs","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy"},"manageState":false}' through B
      And it answers 201
      And token "o" eventually reads the stack "theirs" tracking the commit kept as "seed" through A
      And token "o" sends "POST /api/v1/stacks/theirs/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through A
      And it answers 200
      And the answer's id names "theirs"
      When "Grace" presses "run.discard" on message 1 of the Teams channel "ops" with the run "{theirs}" through B
      Then the press is answered 'Sorry, we could not find the stack or Teams integration'
      And every Teams request is done and 0 were answered in "ops"

    @op:runConfirm @case:denial
    Scenario: A login policy that asks for the organization refuses a person of another
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Login","type":"LOGIN","body":"package infraweave\nallow if input.teams.team.id == \"11111111-1111-4111-8111-111111111111\"\nroles[\"legacy\"][\"space-writer\"] if input.teams.team.id == \"11111111-1111-4111-8111-111111111111\"\n"}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/account/update-authorization-scheme" with '{"schema":"LOGIN_POLICIES"}' through B
      And it answers 200
      And Teams knows "Eve" as somebody of another tenant
      When "Eve" presses "run.confirm" on message 1 of the Teams channel "ops" through B
      Then the press is answered 'You are not allowed to write to this Stack, please adjust Teams permissions in your login policy or user management'
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through A
      When "Grace" presses "run.confirm" on message 1 of the Teams channel "ops" through A
      Then every Teams request is done and 0 were answered in "ops"

    @op:managedUserGroupIntegrationCreate @op:runConfirm @case:denial
    Scenario: A person of another company in a shared channel does not confirm a run
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And it answers 201
      And Teams knows "Eve" as somebody of another tenant
      When "Eve" presses "run.confirm" on message 1 of the Teams channel "ops" through B
      Then the press is answered 'You are not allowed to write to this Stack, please adjust Teams permissions in your login policy or user management'
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through A
      And every Teams request is done and 0 were answered in "ops"

    @op:managedUserGroupIntegrationCreate @op:runConfirm @case:denial @case:success
    Scenario: A card copied to another channel does what that channel's grant allows
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And it answers 201
      When "Grace" presses "run.confirm" on a copy in "random" of message 1 of the Teams channel "ops" through B
      Then the press is answered 'You are not allowed to write to this Stack, please adjust Teams permissions in your login policy or user management'
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through A
      When token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"random","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:random@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      Then it answers 201
      When "Grace" presses "run.confirm" on a copy in "random" of message 1 of the Teams channel "ops" through A
      Then the press is answered with a card that says:
        | /stack/infra/run/{run} |
      And token "h" reads through A that "Teams user 66666666-6666-4666-8666-666666666666 (Grace)" changed the run "run" to "CONFIRMED"
      And every event of the account has been routed
      And the Teams channel "random" has 0 messages

    @op:managedUserGroupIntegrationCreate @op:runConfirm @case:denial
    Scenario: What a card says of the run, the account or the person is not believed
      Given token "h" sends "POST /api/v1/managed-user-group-integrations" with '{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"19:ops@thread.tacv2","accessRules":[{"space":"legacy","spaceAccessLevel":"WRITE"}]}' through A
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through B
      And it answers 200
      And the answer's id names "other"
      When "Grace" presses "run.discard" on message 1 of the Teams channel "ops" with the run "{other}" through A
      Then the press is answered 'Sorry, we could not find the stack or Teams integration'
      When "Grace" presses "run.discard" on message 1 of the Teams channel "ops" with the proof "none" through B
      Then the press is answered 'Sorry, we could not find the stack or Teams integration'
      Given Teams knows "Eve" as a guest
      When "Eve" presses "run.confirm" on message 1 of the Teams channel "ops" with the user "66666666-6666-4666-8666-666666666666" through A
      Then the press is answered 'You are not allowed to write to this Stack, please adjust Teams permissions in your login policy or user management'
      And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B

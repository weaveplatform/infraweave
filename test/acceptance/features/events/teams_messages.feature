@postgres @objectstore @vcs
Feature: Microsoft Teams shows runs
  A notification policy's teams rule puts one message about a run in a
  channel, which is edited as the run goes on, whichever server sends it. It
  says and offers what the message in Slack does. A rule with words of its own
  posts them each time. What Microsoft refuses fails the delivery with
  Microsoft's own code, and the inbox says so. Here the scenario is the worker,
  and the changes are those of internal/iac's recorded Terraform plan of one
  change of every type.
  ref: decision 0015 § "Slack, Teams and pull requests"

  Background:
    Given the release indexes serve the recorded fixtures
    And Microsoft Teams and two infraweave servers, A and B, with a bot of the installation's
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And token "h" connects the team "Platform" with the channels "deploys" to the installation's bot
    And Teams knows the person "Ada Lovelace"
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And a commit to "main" of "infra" changing "<at>Everyone</at> & [more](https:evil.example)"
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And it answers 201
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A

  @op:policyCreatev2 @op:runConfirm @case:success
  Scenario: A run's one message in Teams follows it to its end, also through states the policy does not name
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nteams contains {\"channel_id\": \"19:deploys@thread.tacv2\", \"mention_users\": [\"66666666-6666-4666-8666-666666666666\"]} if input.run_updated.state in {\"QUEUED\", \"UNCONFIRMED\"}\n"}' through A
    And it answers 201
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
    Then it answers 200
    And the answer's id names "run"
    And message 1 of the Teams channel "deploys" eventually says "READY"
    And message 1 of the Teams channel "deploys" says:
      | <at>Ada Lovelace</at>                |
      | 66666666-6666-4666-8666-666666666666 |
      | Tracked change triggered by          |
      | /stack/infra/run/{run}               |
      | Everyone</at> & [more]               |
      | /stack/infra                         |
      | Infra                                |
    And message 1 of the Teams channel "deploys" does not say:
      | <at>Everyone |
      | [more](      |
      | Delta        |
      | run.         |
      | warning      |
      | attention    |
    When token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    And the answer assigns the run "run", its run token kept as "rt"
    And token "rt" sends "GET /worker/v1/runs/{run}/spec" through A
    And the specification names the run "run" of the accountAdmin account, kept as "acct"
    And the specification's sealed part opens with the key of "csr" to the run's artifact key, kept as "ak"
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
    And it answers 200
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through A
    And the answer's state is '"PLANNING"'
    And token "rt" commits the changes of the recorded terraform plan "all", sealed with the artifact key "ak", for the run "run" of the account "acct" in state version 5 through B
    And token "rt" sends "POST /worker/v1/runs/{run}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":3,"change":0,"delete":0,"import":0,"outputs":false}}' through A
    Then the answer's state is '"UNCONFIRMED"'
    And message 1 of the Teams channel "deploys" eventually says "UNCONFIRMED"
    And message 1 of the Teams channel "deploys" says:
      | 3 to add, 0 to change, 0 to destroy |
      | run.confirm                         |
      | run.discard                         |
      | run.show_changes                    |
      | warning                             |
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{run}"}' through B
    Then it answers 200
    And message 1 of the Teams channel "deploys" eventually says "DISCARDED"
    And message 1 of the Teams channel "deploys" says:
      | attention        |
      | run.show_changes |
    And message 1 of the Teams channel "deploys" does not say:
      | run.confirm |
      | run.discard |
    And every event of the account has been routed
    And the Teams channel "deploys" has 1 message

  @op:policyCreatev2 @case:success
  Scenario: Words of a policy's own are posted to Teams each time, and a thread's replies follow its first
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nteams contains {\"channel_id\": \"19:deploys@thread.tacv2\", \"message\": sprintf(\"Now **%s**\", [input.run_updated.state]), \"mention_users\": [\"66666666-6666-4666-8666-666666666666\"], \"thread_key\": input.run_updated.run.id} if input.run_updated.state in {\"READY\", \"CANCELED\"}\n"}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
    Then it answers 200
    And the answer's id names "run"
    And message 1 of the Teams channel "deploys" eventually says "Now **READY**"
    When token "h" sends "POST /api/v1/stacks/infra/runs/{run}/cancel" with '{}' through A
    Then it answers 200
    And message 2 of the Teams channel "deploys" eventually says "Now **CANCELED**"
    And message 2 of the Teams channel "deploys" replies to message 1
    And message 2 of the Teams channel "deploys" does not say:
      | 66666666 |
      | mention  |

  @op:policyCreatev2 @case:success
  Scenario: Event text in a placeholder makes no mention or link in Teams, beside the markup of the policy
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nteams contains {\"channel_id\": \"19:deploys@thread.tacv2\", \"message\": \"**Ready** [docs](https://docs.example.com): ${{ event.run_updated.run.commit.message }}\"} if input.run_updated.state == \"READY\"\n"}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
    Then it answers 200
    And message 1 of the Teams channel "deploys" eventually says "**Ready** [docs](https://docs.example.com): write &lt;at&gt;Everyone&lt;/at&gt; &amp; &#91;more&#93;&#40;https:evil.example&#41;"

  @op:policyCreatev2 @op:searchNotifications @case:failure
  Scenario: What passes is tried again, and a bot that was removed fails the delivery with Microsoft's code
    Given Teams answers the next post with 429 and the wait "1"
    And Teams answers the next post with 502 and the wait ""
    And token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nteams contains {\"channel_id\": \"19:deploys@thread.tacv2\"} if input.run_updated.state == \"READY\"\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
    Then it answers 200
    And the answer's id names "first"
    And message 1 of the Teams channel "deploys" eventually says "READY"
    When token "h" sends "POST /api/v1/stacks/infra/runs/{first}/cancel" with '{}' through A
    Then message 1 of the Teams channel "deploys" eventually says "CANCELED"
    Given the bot "installation" is removed from the team "Platform" and Teams tells nobody
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
    Then it answers 200
    And token "h" eventually finds 1 open notification of "policy/{policy}", kept as "entry", through A
    And the notification "entry" has the title "A notification to teams could not be sent." and occurred 1 time
    And the notification "entry" has the body:
      """
      Microsoft answered BotNotInConversationRoster to a message: The bot is not part of the conversation roster.
      """
    And the Teams channel "deploys" has 1 message

  @op:policyCreatev2 @case:denial
  Scenario: Without the capability Teams is told nothing
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nteams contains {\"channel_id\": \"19:deploys@thread.tacv2\"} if input.run_updated.state == \"READY\"\ninbox contains {\"title\": \"Ready\"} if input.run_updated.state == \"READY\"\n"}' through A
    And it answers 201
    And no event of the account is being routed
    When both servers restart with the features "teams" switched off
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
    Then it answers 200
    And token "h" eventually finds 1 open notification of "stack/infra", kept as "entry", through A
    And every event of the account has been routed
    And every Teams delivery was skipped because "The account does not have Microsoft Teams."
    And the Teams channel "deploys" has 0 messages

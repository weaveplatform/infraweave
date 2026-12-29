@postgres @objectstore @vcs
Feature: Slack shows runs
  A notification policy's slack rule puts one message about a run in a
  channel, which is edited as the run goes on, whichever server sends it. A
  rule with words of its own posts them each time. What Slack refuses fails
  the delivery with Slack's own code, and the inbox says so. Here the
  scenario is the worker, and the changes are those of internal/iac's
  recorded Terraform plan of one change of every type.
  ref: decision 0015 § "Slack, Teams and pull requests"

  Background:
    Given the release indexes serve the recorded fixtures
    And Slack and two infraweave servers, A and B, with an app of the installation's
    And Slack has the channel "C0OPS" named "ops"
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And token "h" connects the Slack workspace "T0ONE" with the app "installation" through A
    And a certificate signing request for a P-256 key is kept as "csr"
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

  @op:policyCreatev2 @op:runConfirm @case:success
  Scenario: A run's one message follows it to its end, also through states the policy does not name
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"channel_id\": \"C0OPS\", \"mention_users\": [\"U0ADA\"]} if input.run_updated.state in {\"QUEUED\", \"UNCONFIRMED\"}\n"}' through A
    And it answers 201
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
    Then it answers 200
    And the answer's id names "run"
    And message 1 of the channel "C0OPS" eventually says "READY"
    And message 1 of the channel "C0OPS" says:
      | <@U0ADA>                              |
      | *Tracked change triggered by          |
      | /stack/infra/run/{run}\|write &lt;!here&gt; &amp; more> |
      | /stack/infra\|Infra>                  |
    And message 1 of the channel "C0OPS" does not say:
      | *Delta* |
      | run.    |
      | #       |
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
    And message 1 of the channel "C0OPS" eventually says "UNCONFIRMED"
    And message 1 of the channel "C0OPS" says:
      | 3 to add, 0 to change, 0 to destroy |
      | run.confirm                         |
      | run.discard                         |
      | run.show_changes                    |
      | #ECB22E                             |
    When token "h" sends "POST /api/v1/stacks/infra/runs/discard" with '{"run":"{run}"}' through B
    Then it answers 200
    And message 1 of the channel "C0OPS" eventually says "DISCARDED"
    And message 1 of the channel "C0OPS" says:
      | #E01E5A          |
      | run.show_changes |
    And message 1 of the channel "C0OPS" does not say:
      | run.confirm |
      | run.discard |
    And every event of the account has been routed
    And the channel "C0OPS" has 1 message

  @op:policyCreatev2 @case:success
  Scenario: Words of a policy's own are posted each time, and a thread's replies follow its first
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"channel_id\": \"C0OPS\", \"message\": sprintf(\"Now <%s>\", [input.run_updated.state]), \"mention_users\": [\"U0ADA\"], \"thread_key\": input.run_updated.run.id} if input.run_updated.state in {\"READY\", \"CANCELED\"}\n"}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
    Then it answers 200
    And the answer's id names "run"
    And message 1 of the channel "C0OPS" eventually says "Now <READY>"
    When token "h" sends "POST /api/v1/stacks/infra/runs/{run}/cancel" with '{}' through A
    Then it answers 200
    And message 2 of the channel "C0OPS" eventually says "Now <CANCELED>"
    And message 2 of the channel "C0OPS" replies to message 1
    And message 2 of the channel "C0OPS" does not say:
      | U0ADA |

  @op:policyCreatev2 @op:searchNotifications @case:success
  Scenario: Event text in a placeholder makes no mention or link in Slack, beside the markup of the policy
    Given a commit to "main" of "infra" changing "<!channel> <https:evil.example|link>"
    And the head of "main" of "infra" is kept as "hostile"
    And token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nmessage := \"*Ready* <https://docs.example.com|docs>: ${{ event.run_updated.run.commit.message }}\"\nslack contains {\"channel_id\": \"C0OPS\", \"message\": message} if input.run_updated.state == \"READY\"\ninbox contains {\"title\": \"Ready\", \"body\": message} if input.run_updated.state == \"READY\"\n"}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{hostile}","runType":"TRACKED"}' through B
    Then it answers 200
    And message 1 of the channel "C0OPS" eventually says "*Ready* <https://docs.example.com|docs>: write &lt;!channel&gt; &lt;https:evil.example|link&gt;"
    And token "h" eventually finds 1 open notification of "stack/infra", kept as "entry", through A
    And the notification "entry" has the body:
      """
      *Ready* <https://docs.example.com|docs>: write <!channel> <https:evil.example|link>
      """

  @op:policyCreatev2 @op:searchNotifications @case:failure
  Scenario: A limit is waited for, and a deleted channel fails the delivery with Slack's code
    Given Slack answers the next "chat.postMessage" with 429 and asks to wait 1 second
    And token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"channel_id\": \"C0OPS\"} if input.run_updated.state == \"READY\"\nslack contains {\"channel_id\": \"C0GONE\"} if input.run_updated.state == \"READY\"\n"}' through A
    And it answers 201
    And the answer's id names "policy"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
    Then it answers 200
    And message 1 of the channel "C0OPS" eventually says "READY"
    And token "h" eventually finds 1 open notification of "policy/{policy}", kept as "entry", through A
    And the notification "entry" has the title "A notification to slack could not be sent." and occurred 1 time
    And the notification "entry" has the body:
      """
      Slack answered channel_not_found to chat.postMessage
      """

  @op:policyCreatev2 @case:denial
  Scenario: Without the capability Slack is told nothing
    Given token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"channel_id\": \"C0OPS\"} if input.run_updated.state == \"READY\"\ninbox contains {\"title\": \"Ready\"} if input.run_updated.state == \"READY\"\n"}' through A
    And it answers 201
    And no event of the account is being routed
    When both servers restart with the features "slack" switched off
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through B
    Then it answers 200
    And token "h" eventually finds 1 open notification of "stack/infra", kept as "entry", through A
    And every event of the account has been routed
    And every Slack delivery was skipped because "The account does not have Slack."
    And the channel "C0OPS" has 0 messages

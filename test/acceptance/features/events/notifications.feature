@postgres @objectstore @vcs @notification-policies
Feature: Events reach the notification policies of their space
  A run's change of state is sent to each NOTIFICATION policy of the run's
  space and of the spaces it inherits from. No policy is attached for this.
  What goes wrong while infraweave talks to another system reaches the
  account's inbox without any policy, and only the account's admins see it.
  ref: decision 0015 § "One event model"
  ref: decision 0015 § "Inbox"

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
    Scenario: A notification policy that fails says so in its own evaluation and silences no other
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Broken","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"message\": \"no channel\"} if true\n"}' through A
      And it answers 201
      And the answer's id names "broken"
      And token "h" sends "POST /api/v1/policies" with '{"name":"Sound","type":"NOTIFICATION","space":"legacy","body":"package infraweave\ninbox contains {\"title\": \"Ready\"} if input.run_updated.state == \"READY\"\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then it answers 200
      And the answer's id names "run"
      Then token "h" eventually reads that an evaluation of the policy "broken" failed with "Policy returned an invalid NOTIFICATION decision." through B
      And token "h" eventually finds 1 open notification of "policy/{broken}", kept as "entry", through A
      And token "h" eventually finds 1 open notification of "stack/infra", kept as "ready", through A
      And the notification "ready" has the title "Ready" and occurred 1 time
      When token "h" sends "GET /api/v1/policies/{broken}" through B
      Then the answer's id is '"{broken}"'
      And the answer's notificationCount is '1'
      When token "h" sends "GET /api/v1/runs/{run}" through A
      Then the answer's id is '"{run}"'
      And the answer's policyReceipts is '[]'

    @op:searchNotifications @op:searchNotificationsSuggestions @op:notificationCount @op:dismissNotifications @op:dismissNotificationGroup @op:dismissAllNotifications @case:denial
    Scenario: Only the account's own admins read and dismiss what a policy put in the inbox
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Watcher","type":"NOTIFICATION","space":"legacy","body":"package infraweave\ninbox contains {\"title\": \"Canceled\", \"severity\": \"WARNING\"} if input.run_updated.state == \"CANCELED\"\n"}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      And the answer's id names "run"
      And token "h" eventually reads the run "run" in the state "READY" through B
      When token "h" sends "POST /api/v1/stacks/infra/runs/{run}/cancel" with '{}' through B
      Then token "h" eventually finds 1 open notification of "stack/infra", kept as "entry", through A
      And the notification "entry" has the title "Canceled" and occurred 1 time
      Given the noRole key is exchanged through A for token "m"
      And token "h" sends "POST /api/v1/api-key-role-bindings" with '{"apiKeyID":"01KACME000000000000000000A","roleID":"space-writer","spaceID":"acme"}' through A
      And the otherAccount key is exchanged through A for token "sib"
      Then token "m" is refused every operation of the inbox over the notification "entry" through B
      And token "sib" finds and dismisses nothing in its inbox over the notification "entry" through A
      And "GET /api/v1/notification-count" through B with token "h" answers '1'

    @op:searchNotifications @op:searchNotificationsSuggestions @op:notificationCount @op:dismissNotifications @op:dismissNotificationGroup @op:dismissAllNotifications @case:denial
    Scenario: Without the capability the inbox is not served and still fills
      When both servers restart with the features "notifications" switched off
      Then "GET /api/v1/notification-count" through A with token "h" answers a 403 problem "feature-disabled"
      And "POST /api/v1/notifications/search" through B with token "h" and '{}' answers a 403 problem "feature-disabled"
      And "POST /api/v1/notifications/search/suggestions" through A with token "h" and '{}' answers a 403 problem "feature-disabled"
      And "POST /api/v1/notifications/dismiss" through B with token "h" and '{"ids":[]}' answers a 403 problem "feature-disabled"
      And "POST /api/v1/notification-groups/any/dismiss" through A with token "h" answers a 403 problem "feature-disabled"
      And "POST /api/v1/notifications/dismiss-all" through B with token "h" answers a 403 problem "feature-disabled"
      When token "h" sends "POST /api/v1/policies" with '{"name":"Broken","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"message\": \"no channel\"} if true\n"}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then the account's inbox eventually holds an entry

    @op:policyCreatev2 @op:searchNotifications @op:policyEvaluationSample @case:success
    Scenario: A template in a commit's message arrives as the author wrote it
      Given a commit to "main" of "infra" changing "${{ logs(planning) }}"
      And the head of "main" of "infra" is kept as "bait"
      And token "h" sends "POST /api/v1/policies" with '{"name":"Quoter","type":"NOTIFICATION","space":"legacy","body":"package infraweave\ninbox contains {\"title\": sprintf(\"%s: ${{ event.run_updated.stack.name }}\", [input.run_updated.run.commit.message])} if input.run_updated.state == \"READY\"\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{bait}","runType":"TRACKED"}' through A
      Then it answers 200
      And token "h" eventually finds 1 open notification of "stack/infra", kept as "entry", through B
      And the notification "entry" has the title "write ${{ logs(planning) }}: Infra" and occurred 1 time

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

  @gitlab
  Rule: What goes wrong with another system reaches the inbox

    Background:
      Given two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
      And a GitLab user "dev" with a token kept as "tok"
      And a GitLab project "acme/platform/infra" that "dev" maintains, its head of "main" kept as "seed"
      And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Checks","spaceID":"acme","isDefault":true}}' through A
      And it answers 201
      And the answer's id names "checks"
      And a certificate signing request for a P-256 key is kept as "csr"
      And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"acme","certificateSigningRequest":"{csr}"}' through A
      And the answer's id names "pool"
      And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","namespace":"acme/platform","repository":"infra","branch":"main","provider":"GITLAB","space":"acme","workerPool":"{pool}"},"manageState":false}' through B
      And it answers 201
      And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      And the answer's id names "first"
      And token "h" eventually reads the run "first" in the state "READY" through B
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through A
      And it answers 200
      And the answer's id names "second"
      And token "h" eventually reads the run "second" in the state "READY" through B
      And every commit check of the account has been reported or given up
      And GitLab source requests fail before event run creation

    @op:searchNotifications @op:searchNotificationsSuggestions @op:notificationCount @op:dismissNotifications @op:dismissNotificationGroup @op:dismissAllNotifications @op:stack @case:success
    Scenario: A check GitLab refuses is one entry that counts its repeats until an admin dismisses it
      When token "h" sends "POST /api/v1/stacks/infra/runs/{first}/cancel" with '{}' through A
      Then it answers 200
      And token "h" eventually finds 1 open notification of "stack/infra", kept as "entry", through B
      And the notification "entry" has the title "A commit check could not be reported to the VCS provider." and occurred 1 time
      When token "h" sends "POST /api/v1/stacks/infra/runs/{second}/cancel" with '{}' through B
      Then it answers 200
      And token "h" eventually reads that the notification "entry" occurred 2 times through A
      And token "h" eventually finds 1 open notification of "vcs_integration/{checks}", kept as "failing", through B
      And the notification "failing" has the title "A VCS integration is failing." and occurred 1 time
      And "GET /api/v1/notification-count" through B with token "h" answers '2'
      When token "h" sends "GET /api/v1/stacks/infra" through A
      Then the answer's notificationCount is '1'
      And token "h" eventually reads that 2 notifications are suggested for the target "stack/infra" through B
      When token "h" sends "POST /api/v1/notifications/dismiss" with '{"ids":["{pool}"]}' through A
      Then it answers 200
      And the answer is no notification
      When token "h" sends "POST /api/v1/notification-groups/unknown/dismiss" through B
      Then it answers 200
      And the answer is no notification
      When token "h" sends "POST /api/v1/notifications/dismiss" with '{"ids":["{entry}"]}' through A
      Then it answers 200
      And the answer is the dismissed notification "entry"
      And "GET /api/v1/notification-count" through B with token "h" answers '1'
      And the accountAdmin account's audit trail holds "notification.dismiss"
      Given GitLab source requests recover
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through A
      And it answers 200
      And the answer's id names "third"
      And token "h" eventually reads the run "third" in the state "READY" through B
      And every commit check of the account has been reported or given up
      And GitLab source requests fail before event run creation
      When token "h" sends "POST /api/v1/stacks/infra/runs/{third}/cancel" with '{}' through A
      Then token "h" eventually finds 1 open notification of "stack/infra", kept as "again", through B
      And token "h" eventually reads that the notification "failing" occurred 2 times through B
      And the notifications "entry" and "again" are of one group
      When token "h" sends "POST /api/v1/notification-groups/{again-group}/dismiss" through A
      Then it answers 200
      And the answer is the dismissed notification "again"
      Given GitLab source requests recover
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through A
      And it answers 200
      And the answer's id names "fourth"
      And token "h" eventually reads the run "fourth" in the state "READY" through B
      And every commit check of the account has been reported or given up
      And GitLab source requests fail before event run creation
      When token "h" sends "POST /api/v1/stacks/infra/runs/{fourth}/cancel" with '{}' through B
      Then token "h" eventually finds 1 open notification of "stack/infra", kept as "last", through A
      And token "h" eventually reads that the notification "failing" occurred 3 times through B
      And "POST /api/v1/notifications/dismiss-all" through B with token "h" answers '2'
      And "GET /api/v1/notification-count" through A with token "h" answers '0'

    @op:policyCreatev2 @op:searchNotifications @op:notificationCount
    Scenario Outline: A policy changes an internal error's own entry <case>
      Given token "h" sends "POST /api/v1/policies" with '{"name":"Wording","type":"NOTIFICATION","space":"acme","body":"package infraweave\ninbox contains {\"title\": \"<title>\"} if input.internal_error\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs/{first}/cancel" with '{}' through A
      Then it answers 200
      And token "h" eventually finds 1 open notification of "stack/infra", kept as "entry", through B
      And the notification "entry" has the title "<shown>" and occurred 1 time
      And token "h" eventually finds 1 open notification of "vcs_integration/{checks}", kept as "failing", through B
      And "GET /api/v1/notification-count" through A with token "h" answers '2'

      @case:success
      Examples:
        | case | title | shown |
        | with its rule | ${{ event.account.name }}: GitLab refused a check | acme: GitLab refused a check |

      @case:failure
      Examples:
        | case | title | shown |
        | unless its template fails | ${{ event.nothing }} | A commit check could not be reported to the VCS provider. |

  Rule: A policy comments on the pull requests of a run's own repository

    Background:
      Given two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
      And a certificate signing request for a P-256 key is kept as "csr"
      And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"acme","certificateSigningRequest":"{csr}"}' through A
      And the answer's id names "pool"

    @op:policyCreatev2 @case:success @github @gitlab @bitbucket-cloud @bitbucket-data-center @azure-devops
    Scenario Outline: A pull request found by number, head or base on <provider> gets one comment for each run or one that follows them
      Given a "<provider>" plan-comment stack "infra" using "terraform" with labels '[]'
      And the comment fixture sends shared, moved and closed requests through A
      And token "h" sends "POST /api/v1/policies" with '{"name":"Reviewer","type":"NOTIFICATION","space":"acme","body":"package infraweave\nready := input.run_updated.run.id if input.run_updated.state == \"READY\"\npull_request contains {\"id\": 12, \"deduplication_key\": \"status of the plan\", \"body\": sprintf(\"${{ event.run_updated.stack.name }} waits for %s\", [ready])}\npull_request contains {\"branch\": \"target-13\", \"body\": sprintf(\"by base %s\", [ready])}\npull_request contains {\"commit\": \"{commentMoved}\", \"body\": sprintf(\"by head %s\", [ready])}\npull_request contains {\"id\": 15, \"body\": sprintf(\"closed %s\", [ready])}\n"}' through B
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through A
      Then it answers 200
      And the answer's id names "first"
      And comment request 12 eventually has the comments "infra waits for {first}"
      And comment request 13 eventually has the comments "by base {first}"
      And comment request 14 eventually has the comments "by head {first}"
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{commentBase}","runType":"PROPOSED"}' through B
      Then it answers 200
      And the answer's id names "second"
      And comment request 12 eventually has the comments "infra waits for {second}"
      And comment request 13 eventually has the comments "by base {first}; by base {second}"
      And comment request 14 eventually has the comments "by head {first}; by head {second}"
      And the 2 deliveries to pull_requests are eventually skipped because "The run's repository has no open pull request that the rule names."
      And comment requests "15" have no native comments

      Examples:
        | provider |
        | GitHub |
        | GitLab |
        | Bitbucket Cloud |
        | Bitbucket DC |
        | Azure DevOps |

    @op:policyCreatev2 @op:searchNotifications @op:namedWebhooksIntegrationCreate @op:stackRunsStream @case:success @github
    Scenario: One run reaches the inbox, a webhook, its pull request and an open stream
      Given a "GitHub" plan-comment stack "infra" using "terraform" with labels '[]'
      And the comment fixture opens request 12 at the current head through A
      And a webhook receiver "hook"
      And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Hook","space":"acme","endpoint":"{hook}/run","enabled":true,"labels":[]}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/policies" with '{"name":"Everywhere","type":"NOTIFICATION","space":"acme","body":"package infraweave\nready := input.run_updated.run.id if input.run_updated.state == \"READY\"\ninbox contains {\"title\": \"A run is ready\"} if ready\nwebhook contains {\"endpoint_id\": \"hook\"} if ready\npull_request contains {\"id\": 12, \"body\": sprintf(\"comment %s\", [ready])}\n"}' through B
      And it answers 201
      And token "h" opens the stream "stack" of "GET /api/v1/stacks/infra/runs/stream" through B
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through A
      Then it answers 200
      And the answer's id names "run"
      And the stream "stack" eventually holds "run {run} QUEUED; run {run} READY"
      And the receiver "hook" eventually got 1 request
      And the body of request 1 of the receiver "hook" has run.id '"{run}"'
      And comment request 12 eventually has the comments "comment {run}"
      And token "h" eventually finds 1 open notification of "stack/infra", kept as "entry", through A
      And the notification "entry" has the title "A run is ready" and occurred 1 time

    @op:policyCreatev2 @op:searchNotifications @case:failure @github
    Scenario: A comment that is too long is cut when its rule allows that and otherwise says why it is missing
      Given a "GitHub" plan-comment stack "infra" using "terraform" with labels '[]'
      And the comment fixture sends shared, moved and closed requests through A
      And token "h" sends "POST /api/v1/policies" with '{"name":"Cut","type":"NOTIFICATION","space":"acme","body":"package infraweave\npull_request contains {\"id\": 12, \"truncate_body\": true, \"body\": concat(\"\", [\"0123456789\" | numbers.range(1, 7000)[_]])} if input.run_updated.state == \"READY\"\n"}' through B
      And it answers 201
      And token "h" sends "POST /api/v1/policies" with '{"name":"Whole","type":"NOTIFICATION","space":"acme","body":"package infraweave\npull_request contains {\"id\": 13, \"body\": concat(\"\", [\"0123456789\" | numbers.range(1, 7000)[_]])} if input.run_updated.state == \"READY\"\n"}' through B
      And it answers 201
      And the answer's id names "whole"
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through A
      Then it answers 200
      And comment request 12 eventually has a comment of 60000 characters that says its rest is left out
      And token "h" eventually finds 1 open notification of "policy/{whole}", kept as "entry", through B
      And the notification "entry" has the title "A notification to pull_request could not be sent." and occurred 1 time
      And the notification "entry" has the body:
        """
        comment on the pull request: the comment is longer than the repository host accepts
        """
      And comment requests "13" have no native comments

    @op:policyCreatev2 @op:searchNotifications @case:failure @gitlab
    Scenario: A comment the provider refuses is an entry of the policy's that starts no other comment
      Given a "GitLab" plan-comment stack "infra" using "terraform" with labels '[]'
      And the comment fixture opens request 12 at the current head through A
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"PROPOSED"}' through A
      And it answers 200
      And the answer's id names "run"
      And token "h" eventually reads the run "run" in the state "READY" through B
      And every commit check of the account has been reported or given up
      And token "h" sends "POST /api/v1/policies" with '{"name":"Reviewer","type":"NOTIFICATION","space":"acme","body":"package infraweave\npull_request contains {\"id\": 12, \"body\": \"canceled\"} if input.run_updated.state == \"CANCELED\"\npull_request contains {\"id\": 12, \"body\": \"an error\"} if input.internal_error\n"}' through B
      And it answers 201
      And the answer's id names "reviewer"
      And GitLab source requests fail before event run creation
      When token "h" sends "POST /api/v1/stacks/infra/runs/{run}/cancel" with '{}' through A
      Then it answers 200
      And token "h" eventually finds 1 open notification of "policy/{reviewer}", kept as "entry", through B
      And the notification "entry" has the title "A notification to pull_request could not be sent." and occurred 1 time

@postgres
Feature: The health of integrations
  Each integration says whether it works, from how the calls infraweave made
  with it ended. Three failures in a row, whichever server saw them, make it
  FAILING and put one notice in the account's inbox. One success makes it
  HEALTHY. What a provider says of a failure is kept without the credential
  it was sent.
  ref: decision 0017 § "Integration status"

  @gitlab
  Rule: A version control integration

    Background:
      Given two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And a GitLab host that answers every request with 401 and the token it was sent, kept as "gitlab"
      And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlab}","privateToken":"a-private-token","customInput":{"name":"Code","spaceID":"acme"}}' through A
      And it answers 201
      And the answer's id names "code"

    @op:vcsIntegration @op:vcsIntegrationTest @case:success
    Scenario: Three refusals make it failing and one answer makes it healthy
      Then token "h" eventually reads at "/api/v1/vcs-integrations/{code}?provider=GITLAB" the health '{"status":"UNKNOWN","lastError":null,"lastSuccessAt":null}' through A
      When token "h" tests the GitLab integration "code" 2 times through A
      Then token "h" eventually reads at "/api/v1/vcs-integrations/{code}?provider=GITLAB" the health '{"status":"UNKNOWN","lastError":{"code":"401","message":"{\"message\":\"answered [removed]\"}"}}' through B
      When token "h" tests the GitLab integration "code" 1 time through B
      Then token "h" eventually reads at "/api/v1/vcs-integrations/{code}?provider=GITLAB" the health '{"status":"FAILING","lastSuccessAt":null}' through A
      When the GitLab host answers every request with 200
      And token "h" tests the GitLab integration "code" 1 time through A
      Then token "h" eventually reads at "/api/v1/vcs-integrations/{code}?provider=GITLAB" the health '{"status":"HEALTHY","lastError":{"code":"401","message":"{\"message\":\"answered [removed]\"}"}}' through B

    @op:searchNotifications @case:success
    Scenario: The inbox hears once of each time it starts to fail
      When token "h" tests the GitLab integration "code" 10 times through A
      Then token "h" eventually finds 1 open notification of "vcs_integration/{code}", kept as "notice", through B
      And the notification "notice" has the title "A VCS integration is failing." and occurred 1 time
      When the GitLab host answers every request with 200
      And token "h" tests the GitLab integration "code" 1 time through A
      Then token "h" eventually reads at "/api/v1/vcs-integrations/{code}?provider=GITLAB" the health '{"status":"HEALTHY"}' through A
      When the GitLab host answers every request with 502
      And token "h" tests the GitLab integration "code" 3 times through A
      Then token "h" eventually finds 2 open notifications of "vcs_integration/{code}", kept as "notice", through B

    @op:vcsIntegration @case:failure
    Scenario: A limit and a missing page tell nothing of it, and a refused permission does
      When the GitLab host answers every request with 429
      And token "h" tests the GitLab integration "code" 3 times through A
      And the GitLab host answers every request with 404
      And token "h" tests the GitLab integration "code" 3 times through A
      And the GitLab host answers every request with 403
      And token "h" tests the GitLab integration "code" 2 times through A
      Then token "h" eventually reads at "/api/v1/vcs-integrations/{code}?provider=GITLAB" the health '{"status":"UNKNOWN","lastError":{"code":"403","message":"{\"message\":\"answered [removed]\"}"}}' through A
      When token "h" tests the GitLab integration "code" 1 time through A
      Then token "h" eventually reads at "/api/v1/vcs-integrations/{code}?provider=GITLAB" the health '{"status":"FAILING"}' through A

    @op:vcsIntegration @case:denial
    Scenario: Who can't read the integration can't read its health
      Given the noRole key is exchanged through A for token "m"
      When token "m" sends "GET /api/v1/vcs-integrations/{code}?provider=GITLAB" through A
      Then it answers a 404 problem "not-found"

  Rule: A cloud and a chat integration

    @op:awsIntegration @op:awsIntegrations @case:success
    Scenario: A role that AWS refuses makes its integration failing
      Given the servers hold AWS credentials of the account "111111111111"
      And two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
      And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Deploy","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":false,"labels":[]}' through A
      And the answer's id names "deploy"
      When token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{deploy}" with '{"read":true,"write":true}' through A
      And token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{deploy}" with '{"read":true,"write":true}' through B
      Then token "h" eventually reads at "/api/v1/aws-integrations/{deploy}" the health '{"status":"FAILING"}' through A
      And token "h" eventually finds 1 open notification of "aws_integration/{deploy}", kept as "notice", through B
      And the notification "notice" has the title "An AWS integration is failing." and occurred 1 time

    @objectstore @vcs @op:slackIntegration @case:success
    Scenario: A revoked token makes the Slack integration failing, though Slack answers with a success
      Given the release indexes serve the recorded fixtures
      And Slack and two infraweave servers, A and B, with an app of the installation's
      And Slack has the channel "C0OPS" named "ops"
      And the accountAdmin key is exchanged through A for token "h"
      And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
      And token "h" connects the Slack workspace "T0ONE" with the app "installation" through A
      And a certificate signing request for a P-256 key is kept as "csr"
      And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
      And the answer's id names "pool"
      And a Git repository "infra" with the files:
        | main.tf | terraform {} |
      And the head of "main" of "infra" is kept as "seed"
      And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through A
      And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
      And Slack answers the next "chat.postMessage" with the error "token_revoked"
      And Slack answers the next "chat.postMessage" with the error "token_revoked"
      And Slack answers the next "chat.postMessage" with the error "token_revoked"
      And token "h" sends "POST /api/v1/policies" with '{"name":"Chat","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nslack contains {\"channel_id\": \"C0OPS\", \"message\": word} if {\n  input.run_updated.state == \"READY\"\n  some word in [\"one\", \"two\", \"three\"]\n}\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then it answers 200
      And token "h" eventually reads at "/api/v1/slack-integration" the health '{"status":"FAILING","lastError":{"code":"token_revoked","message":"{\"error\":\"token_revoked\",\"ok\":false,\"response_metadata\":{\"messages\":null}}"}}' through B

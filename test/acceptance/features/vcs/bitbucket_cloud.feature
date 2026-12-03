@postgres @bitbucket-cloud
Feature: Bitbucket Cloud integrations
  An account reaches Bitbucket Cloud with an Atlassian account's email and
  an API token, which it never reads back, and always checks out with git.
  A stack on Bitbucket Cloud names its repository by its workspace and its
  slug, and reads it through the integration it names or its provider's
  default. The scenarios' Bitbucket Cloud is an in-process fake the
  servers reach through vcs.bitbucket_cloud.api_host. The accountAdmin key is
  space-admin on the account's top space; the noRole key holds only the
  bindings a scenario gives it. Space team inherits from the top space.

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And a Bitbucket Cloud account "dev@acme.example" with an API token kept as "tok"
    And a Bitbucket Cloud repository "acme/infra" that "dev@acme.example" administers, its head of "main" kept as "seed"

  @op:bitbucketCloudIntegrationCreateV2 @op:bitbucketCloudIntegration @op:bitbucketCloudIntegrationUpdateV2 @op:bitbucketCloudIntegrationTest @op:bitbucketCloudIntegrationDelete @op:vcsIntegration @case:success
  Scenario: An admin connects Bitbucket Cloud by an API token, tests, reads, updates and deletes it
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Cloud","spaceID":"{team}","labels":["infra"]}}' through A
    Then it answers 201
    And the answer's id names "c"
    And the answer's email is '"dev@acme.example"'
    And the answer's useGitCheckout is 'true'
    And the answer's webhookUrl is '"http://infraweave.test/webhooks/vcs/bitbucket_cloud/{c}"'
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations/{c}/test" through B
    Then it answers 200
    And the answer is 'true'
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{c}" through B
    Then it answers 200
    And the answer's name is '"Cloud"'
    And the answer's labels is '["infra"]'
    And the answer leaves out "apiToken"
    When token "h" sends "GET /api/v1/vcs-integrations/{c}?provider=BITBUCKET_CLOUD" through A
    Then it answers 200
    When token "h" sends "PUT /api/v1/bitbucket-cloud-integrations/{c}" with '{"email":"dev@acme.example","customInput":{"space":"{team}","description":"The team workspace","vcsChecks":"AGGREGATED"}}' through A
    Then it answers 200
    And the answer's ETag is kept as "updated"
    And the answer's description is '"The team workspace"'
    And the answer's vcsChecks is '"AGGREGATED"'
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations/{c}/test" through B
    Then the answer is 'true'
    When token "h" sends "DELETE /api/v1/bitbucket-cloud-integrations/{c}" through B
    Then it answers 200
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{c}" through A
    Then it answers a 404 problem "not-found"

  @op:bitbucketCloudIntegrationCreateV2 @op:stackCreate @op:stackSyncCommit @op:stackSetCurrentCommit @case:success
  Scenario: A stack on a workspace's repository tracks its branch through its provider's default, and pins an earlier commit
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Main","spaceID":"acme","isDefault":true}}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","namespace":"acme","repository":"infra","branch":"main","provider":"BITBUCKET_CLOUD","space":"{team}"},"manageState":false}' through B
    Then it answers 201
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
    When a commit to "main" of the Bitbucket Cloud repository "acme/infra" is kept as "pushed"
    And token "h" sends "POST /api/v1/stacks/infra/sync-commit" through B
    Then it answers 200
    And the answer tracks the commit kept as "pushed" at the branch head kept as "pushed"
    When token "h" sends "POST /api/v1/stacks/infra/set-current-commit" with '{"sha":"{seed}"}' through A
    Then it answers 200
    And the answer tracks the commit kept as "seed" at the branch head kept as "pushed"

  @op:bitbucketCloudIntegrationCreateV2 @op:bitbucketCloudIntegration @op:bitbucketCloudIntegrationUpdateV2 @op:bitbucketCloudIntegrationDelete @op:bitbucketCloudIntegrationTest @case:denial
  Scenario: A reader of a space sees its integrations without their secrets, and changes nothing
    Given the noRole key is space-reader on the space "{team}"
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Cloud","spaceID":"{team}"}}' through A
    Then the answer's id names "c"
    When token "m" sends "GET /api/v1/bitbucket-cloud-integrations/{c}" through B
    Then it answers 200
    And the answer's webhookSecret is '""'
    And the answer's webhookUrl is '""'
    When token "m" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Mine","spaceID":"{team}"}}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "PUT /api/v1/bitbucket-cloud-integrations/{c}" with '{"email":"dev@acme.example","customInput":{"space":"{team}"}}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/bitbucket-cloud-integrations/{c}" through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/bitbucket-cloud-integrations/{c}/test" through B
    Then it answers a 403 problem "forbidden"

  @op:bitbucketCloudIntegrationCreateV2 @op:bitbucketCloudIntegrationTest @op:bitbucketCloudIntegrationUpdateV2 @op:stackSyncCommit @case:failure
  Scenario: A bad email, a refused token, another space and a stack with no integration are refused
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev","apiToken":"t","customInput":{"name":"Bad","spaceID":"acme"}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/email"
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"revoked","customInput":{"name":"Revoked","spaceID":"acme"}}' through B
    Then it answers 201
    And the answer's id names "r"
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations/{r}/test" through A
    Then it answers 200
    And the answer is 'false'
    When token "h" sends "PUT /api/v1/bitbucket-cloud-integrations/{r}" with '{"email":"dev@acme.example","customInput":{"space":"{team}"}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/customInput/space"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Orphan","namespace":"acme","repository":"infra","branch":"main","provider":"BITBUCKET_CLOUD","space":"{team}"},"manageState":false}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/stacks/orphan/sync-commit" through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/vcsIntegrationId"

  @op:bitbucketCloudIntegrationCreate @op:repositories @op:branches @case:success
  Scenario: A user pages the repositories and branches of the provider's default
    Given a Bitbucket Cloud repository "acme/web" that "dev@acme.example" administers, its head of "main" kept as "web"
    And a commit to "dev" of the Bitbucket Cloud repository "acme/infra" is kept as "dev"
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Main","spaceID":"acme","isDefault":true}}' through A
    Then it answers 201
    When token "h" sends "GET /api/v1/repositories?provider=BITBUCKET_CLOUD&limit=1" through B
    Then it answers 200
    And the answer's items is '[{"namespace":"acme","id":"infra"}]'
    And the answer's nextCursor is kept as "next"
    When token "h" sends "GET /api/v1/repositories?provider=BITBUCKET_CLOUD&limit=1&cursor={next}" through A
    Then it answers 200
    And the answer's items is '[{"namespace":"acme","id":"web"}]'
    And the answer leaves out "nextCursor"
    When token "h" sends "GET /api/v1/branches?provider=BITBUCKET_CLOUD&namespace=acme&repository=infra&limit=1" through B
    Then it answers 200
    And the answer's items is '["dev"]'
    And the answer's nextCursor is kept as "next"
    When token "h" sends "GET /api/v1/branches?provider=BITBUCKET_CLOUD&namespace=acme&repository=infra&limit=1&cursor={next}" through A
    Then it answers 200
    And the answer's items is '["main"]'
    And the answer leaves out "nextCursor"

  @op:bitbucketCloudIntegration @op:bitbucketCloudIntegrationDelete @case:failure
  Scenario: A missing Bitbucket Cloud integration cannot be read or deleted, and deletion succeeds only once
    Given the noRole key is space-reader on the space "{team}"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Secret","description":"","inheritEntities":false,"parentSpace":"acme"}' through B
    And the answer's id is the space "secret"
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/missing-integration" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/bitbucket-cloud-integrations/missing-integration" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Evidence","spaceID":"{secret}","labels":["infra"]}}' through A
    Then it answers 201
    And the answer's id names "hidden"
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{hidden}" through A
    Then it answers 200
    And the answer's name is '"Evidence"'
    When token "h" sends "DELETE /api/v1/bitbucket-cloud-integrations/{hidden}" through B
    Then it answers 200
    When token "h" sends "DELETE /api/v1/bitbucket-cloud-integrations/{hidden}" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{hidden}" through B
    Then it answers a 404 problem "not-found"

  @op:bitbucketCloudIntegration @op:vcsIntegrationTest @case:denial
  Scenario: A Bitbucket Cloud integration in an unreadable space is hidden from reads and connection tests
    Given the noRole key is space-reader on the space "{team}"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Secret","description":"","inheritEntities":false,"parentSpace":"acme"}' through B
    And the answer's id is the space "secret"
    And token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Evidence","spaceID":"{secret}","labels":["infra"]}}' through A
    And it answers 201
    And the answer's id names "hidden"
    When token "m" sends "GET /api/v1/bitbucket-cloud-integrations/{hidden}" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/vcs-integrations/{hidden}/test?provider=BITBUCKET_CLOUD" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{hidden}" through B
    Then it answers 200
    And the answer's name is '"Evidence"'

  @op:bitbucketCloudIntegrationPatch @op:vcsIntegrationTest @case:success
  Scenario: A Bitbucket Cloud merge patch changes one member, preserves the rest and returns a new ETag
    Given token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Evidence","spaceID":"{team}","labels":["infra"],"useGitCheckout":true,"vcsChecks":"ALL","vcsCheckOptions":{"individualFailuresOnly":true,"individualSkipUnchanged":true}}}' through A
    And it answers 201
    And the answer's id names "probe"
    And token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{probe}" through B
    And it answers 200
    And the answer's ETag is kept as "before"
    When token "h" sends "PATCH /api/v1/bitbucket-cloud-integrations/{probe}" with '{"customInput":{"description":"Patched description"}}' if matching the ETag "before" through A
    Then it answers 200
    And the answer's ETag differs from "before"
    And the answer's ETag is kept as "after"
    And the answer's description is '"Patched description"'
    And the answer's name is '"Evidence"'
    And the answer's labels is '["infra"]'
    And the answer's vcsChecks is '"ALL"'
    And the answer's vcsCheckOptions is '{"individualFailuresOnly":true,"individualSkipUnchanged":true}'
    And the answer's useGitCheckout is 'true'
    And the answer's email is '"dev@acme.example"'
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{probe}" through B
    Then it answers 200
    And the answer's description is '"Patched description"'
    And the answer's labels is '["infra"]'
    When token "h" sends "GET /api/v1/vcs-integrations/{probe}/test?provider=BITBUCKET_CLOUD" through B
    Then it answers 200
    And the answer's status is '"SUCCESS"'
    When token "h" sends "PATCH /api/v1/bitbucket-cloud-integrations/{probe}" with '{"apiToken":null,"customInput":{"description":null,"labels":null,"vcsChecks":null,"useGitCheckout":null,"vcsCheckOptions":null}}' if matching the ETag "after" through A
    Then it answers 200
    And the answer's ETag differs from "after"
    And the answer's description is '""'
    And the answer's labels is '[]'
    And the answer's vcsChecks is '"INDIVIDUAL"'
    And the answer's vcsCheckOptions is '{"individualFailuresOnly":false,"individualSkipUnchanged":false}'
    And the answer's useGitCheckout is 'true'
    When token "h" sends "GET /api/v1/vcs-integrations/{probe}/test?provider=BITBUCKET_CLOUD" through B
    Then it answers 200
    And the answer's status is '"SUCCESS"'

  @op:bitbucketCloudIntegrationPatch @case:denial
  Scenario: A Bitbucket Cloud reader cannot merge patch an integration it can read
    Given the noRole key is space-reader on the space "{team}"
    And token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Evidence","spaceID":"{team}","labels":["infra"]}}' through A
    And it answers 201
    And the answer's id names "probe"
    When token "m" sends "GET /api/v1/bitbucket-cloud-integrations/{probe}" through B
    Then it answers 200
    When token "m" sends "PATCH /api/v1/bitbucket-cloud-integrations/{probe}" with '{"customInput":{"description":"Forbidden description"}}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{probe}" through B
    Then it answers 200
    And the answer's description is '""'
    And the answer's labels is '["infra"]'

  @op:bitbucketCloudIntegrationPatch @case:failure
  Scenario: A Bitbucket Cloud merge patch refuses a stale ETag and unknown members without changing the integration
    Given token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Evidence","spaceID":"{team}","labels":["infra"]}}' through A
    And it answers 201
    And the answer's id names "probe"
    And token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{probe}" through B
    And it answers 200
    And the answer's ETag is kept as "before"
    When token "h" sends "PATCH /api/v1/bitbucket-cloud-integrations/{probe}" with '{"customInput":{"description":"Current description"}}' if matching the ETag "before" through A
    Then it answers 200
    And the answer's ETag differs from "before"
    And the answer's ETag is kept as "current"
    When token "h" sends "PATCH /api/v1/bitbucket-cloud-integrations/{probe}" with '{"customInput":{"description":"Stale description"}}' if matching the ETag "before" through B
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "PATCH /api/v1/bitbucket-cloud-integrations/{probe}" with '{"unrecognizedSetting":true}' if matching the ETag "current" through A
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "PATCH /api/v1/bitbucket-cloud-integrations/{probe}" with '{"customInput":{"unrecognizedSetting":true}}' if matching the ETag "current" through B
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{probe}" through A
    Then it answers 200
    And the answer's description is '"Current description"'
    And the answer's labels is '["infra"]'
    When token "h" sends "PATCH /api/v1/bitbucket-cloud-integrations/{probe}" with '{"customInput":{"description":"Final description"}}' if matching the ETag "current" through B
    Then it answers 200
    And the answer's description is '"Final description"'

  @op:bitbucketCloudIntegrationRegenerateWebhookSecret @op:bitbucketCloudWebhooksEndpoint @case:success @webhook-controls
  Scenario: A Bitbucket Cloud admin rotates secrets once per key and reads the configured delivery URL
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Webhook control","spaceID":"acme","isDefault":true}}' through A
    Then it answers 201
    And the answer's id names "hookIntegration"
    And the answer's webhook secret is kept as "originalHook"
    When token "h" sends "GET /api/v1/bitbucket-cloud-webhooks-endpoint" through B
    Then it answers 200
    And the webhook endpoint in the answer is "http://infraweave.test/webhooks/vcs/bitbucket_cloud/{hookIntegration}"
    When token "h" regenerates the webhook secret at "/api/v1/bitbucket-cloud-integrations/{hookIntegration}/regenerate-webhook-secret" with idempotency key "webhook-control-first" through A
    Then it answers 200
    And the answer's webhook secret differs from "originalHook"
    And the answer's webhook secret is kept as "firstHook"
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{hookIntegration}" through B
    Then it answers 200
    And the answer's webhookSecret is '"{firstHook}"'
    When token "h" regenerates the webhook secret at "/api/v1/bitbucket-cloud-integrations/{hookIntegration}/regenerate-webhook-secret" with idempotency key "webhook-control-first" through B
    Then it answers 200
    And the answer's webhookSecret is '"{firstHook}"'
    And integration "hookIntegration" has 1 secret rotation audit entries and never logs or audits secrets "originalHook, firstHook"
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations/{hookIntegration}/regenerate-webhook-secret" through B
    Then it answers 200
    And the answer's webhook secret differs from "firstHook"
    And the answer's webhook secret is kept as "secondHook"
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{hookIntegration}" through A
    Then it answers 200
    And the answer's webhookSecret is '"{secondHook}"'
    And integration "hookIntegration" has 2 secret rotation audit entries and never logs or audits secrets "originalHook, firstHook, secondHook"

  @op:bitbucketCloudIntegrationRegenerateWebhookSecret @op:bitbucketCloudWebhooksEndpoint @case:denial @webhook-controls
  Scenario: A Bitbucket Cloud space reader cannot rotate a secret or read the delivery URL
    Given the noRole key is space-reader on the space "acme"
    And token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Protected webhook","spaceID":"acme","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "hookIntegration"
    And the answer's webhook secret is kept as "untouchedHook"
    When token "m" sends "GET /api/v1/bitbucket-cloud-webhooks-endpoint" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "m" sends "POST /api/v1/bitbucket-cloud-integrations/{hookIntegration}/regenerate-webhook-secret" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "h" sends "GET /api/v1/bitbucket-cloud-integrations/{hookIntegration}" through B
    Then it answers 200
    And the answer's webhookSecret is '"{untouchedHook}"'
    And integration "hookIntegration" has 0 secret rotation audit entries and never logs or audits secrets "untouchedHook"

  @op:bitbucketCloudIntegrationRegenerateWebhookSecret @op:bitbucketCloudWebhooksEndpoint @case:failure @webhook-controls
  Scenario: Bitbucket Cloud webhook controls refuse missing defaults and missing or hidden integrations
    Given the noRole key is space-reader on the space "{team}"
    When token "h" sends "GET /api/v1/bitbucket-cloud-webhooks-endpoint" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations/missing-integration/regenerate-webhook-secret" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/spaces" with '{"name":"Private hooks","description":"","inheritEntities":false,"parentSpace":"acme"}' through A
    Then it answers 201
    And the answer's id is the space "privateHooks"
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Hidden hook","spaceID":"{privateHooks}"}}' through B
    Then it answers 201
    And the answer's id names "hookIntegration"
    When token "m" sends "POST /api/v1/bitbucket-cloud-integrations/{hookIntegration}/regenerate-webhook-secret" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/bitbucket-cloud-integrations/{hookIntegration}" through B
    Then it answers 200
    When token "h" sends "POST /api/v1/bitbucket-cloud-integrations/{hookIntegration}/regenerate-webhook-secret" through A
    Then it answers a 404 problem "not-found"

  @op:vcsIntegrationTest @case:failure @webhook-controls
  Scenario: A Bitbucket Cloud connection test checks the delivery URL and every consumed hook event
    Given token "h" sends "POST /api/v1/bitbucket-cloud-integrations" with '{"email":"dev@acme.example","apiToken":"{tok}","customInput":{"name":"Hook check","spaceID":"acme","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "hookIntegration"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Hook source","namespace":"acme","repository":"infra","branch":"main","provider":"BITBUCKET_CLOUD","vcsIntegrationId":"{hookIntegration}","space":"{team}"},"manageState":false}' through B
    And it answers 201
    And the Bitbucket Cloud repository "acme/infra" has no webhook
    When token "h" sends "GET /api/v1/vcs-integrations/{hookIntegration}/test?provider=BITBUCKET_CLOUD" through A
    Then it answers 200
    And the answer's WEBHOOK check is FAIL
    And the failed webhook check explains "acme/infra" against "http://infraweave.test/webhooks/vcs/bitbucket_cloud/{hookIntegration}"
    When the Bitbucket Cloud repository "acme/infra" has a webhook to "https://elsewhere.invalid/hooks" for events "repo:push, pullrequest:created, pullrequest:updated, pullrequest:approved, pullrequest:unapproved, pullrequest:fulfilled, pullrequest:rejected, pullrequest:comment_created"
    And token "h" sends "GET /api/v1/vcs-integrations/{hookIntegration}/test?provider=BITBUCKET_CLOUD" through B
    Then it answers 200
    And the answer's WEBHOOK check is FAIL
    And the failed webhook check explains "acme/infra" against "http://infraweave.test/webhooks/vcs/bitbucket_cloud/{hookIntegration}"
    When the Bitbucket Cloud repository "acme/infra" has a webhook to "http://infraweave.test/webhooks/vcs/bitbucket_cloud/{hookIntegration}" for events "repo:push"
    And token "h" sends "GET /api/v1/vcs-integrations/{hookIntegration}/test?provider=BITBUCKET_CLOUD" through A
    Then it answers 200
    And the answer's WEBHOOK check is FAIL
    And the failed webhook check explains "acme/infra" against "http://infraweave.test/webhooks/vcs/bitbucket_cloud/{hookIntegration}"
    When the Bitbucket Cloud repository "acme/infra" has a webhook to "http://infraweave.test/webhooks/vcs/bitbucket_cloud/{hookIntegration}" for events "repo:push, pullrequest:created, pullrequest:updated, pullrequest:approved, pullrequest:unapproved, pullrequest:fulfilled, pullrequest:comment_created"
    And token "h" sends "GET /api/v1/vcs-integrations/{hookIntegration}/test?provider=BITBUCKET_CLOUD" through B
    Then it answers 200
    And the answer's WEBHOOK check is FAIL
    And the failed webhook check explains "acme/infra" against "http://infraweave.test/webhooks/vcs/bitbucket_cloud/{hookIntegration}"
    When the Bitbucket Cloud repository "acme/infra" has a webhook to "http://infraweave.test/webhooks/vcs/bitbucket_cloud/{hookIntegration}" for events "repo:push, pullrequest:created, pullrequest:updated, pullrequest:approved, pullrequest:unapproved, pullrequest:fulfilled, pullrequest:rejected, pullrequest:comment_created"
    And token "h" sends "GET /api/v1/vcs-integrations/{hookIntegration}/test?provider=BITBUCKET_CLOUD" through A
    Then it answers 200
    And the answer's WEBHOOK check is SUCCESS
    And the answer's status is '"SUCCESS"'

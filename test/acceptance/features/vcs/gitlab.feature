@postgres @gitlab
Feature: GitLab integrations
  An account reaches GitLab.com or a self-managed GitLab with an access
  token, which it never reads back. A stack on GitLab names its project by
  its namespace, a group path with any subgroups, and its name, and reads
  it through the integration it names or its provider's default. A user
  browses the projects and branches of an integration its spaces reach,
  and finds the stacks that use it. The scenarios' GitLab is an in-process
  fake at {gitlabHost}. The accountAdmin key is space-admin on the account's top
  space; the noRole key holds only the bindings a scenario gives it. Space
  team inherits from the top space.

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "team"
    And a GitLab user "dev" with a token kept as "tok"
    And a GitLab project "acme/platform/infra" that "dev" maintains, its head of "main" kept as "seed"

  @op:gitlabIntegrationCreate @op:gitlabIntegration @op:gitlabIntegrationUpdate @op:gitlabIntegrationTest @op:gitlabIntegrationDelete @op:vcsIntegration @case:success
  Scenario: An admin connects GitLab by a token, tests, reads, updates and deletes it
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Lab","spaceID":"{team}","labels":["infra"]}}' through A
    Then it answers 201
    And the answer's id names "g"
    And the answer's ulid is '"{g}"'
    And the answer's userFacingHost is '"{gitlabHost}"'
    And the answer's webhookUrl is '"http://infraweave.test/webhooks/vcs/gitlab/{g}"'
    When token "h" sends "POST /api/v1/gitlab-integrations/{g}/test" through B
    Then it answers 200
    And the answer is 'true'
    When token "h" sends "GET /api/v1/gitlab-integrations/{g}" through B
    Then it answers 200
    And the answer's name is '"Lab"'
    And the answer's ulid is '"{g}"'
    And the answer's labels is '["infra"]'
    And the answer leaves out "privateToken"
    When token "h" sends "GET /api/v1/vcs-integrations/{g}?provider=GITLAB" through A
    Then it answers 200
    When token "h" sends "PUT /api/v1/gitlab-integrations/{g}" with '{"userFacingHost":"https://gitlab.example","customInput":{"space":"{team}","description":"The team GitLab","vcsChecks":"AGGREGATED"}}' through A
    Then it answers 200
    And the answer's ETag is kept as "updated"
    And the answer's description is '"The team GitLab"'
    And the answer's userFacingHost is '"https://gitlab.example"'
    And the answer's apiHost is '"{gitlabHost}"'
    And the answer's vcsChecks is '"AGGREGATED"'
    When token "h" sends "POST /api/v1/gitlab-integrations/{g}/test" through B
    Then the answer is 'true'
    When token "h" sends "DELETE /api/v1/gitlab-integrations/{g}" through B
    Then it answers 200
    When token "h" sends "GET /api/v1/gitlab-integrations/{g}" through A
    Then it answers a 404 problem "not-found"
    And the accountAdmin account's audit trail holds by the accountAdmin key:
      | action                    | of                     | times |
      | gitlab_integration.create | GITLAB_INTEGRATION {g} | 1     |
      | gitlab_integration.update | GITLAB_INTEGRATION {g} | 1     |
      | gitlab_integration.delete | GITLAB_INTEGRATION {g} | 1     |

  @op:gitlabIntegrationCreate @op:stackCreate @op:stackSyncCommit @op:stackSetCurrentCommit @case:success
  Scenario: A stack on a subgroup's project tracks its branch through its provider's default, and pins an earlier commit
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Main","spaceID":"acme","isDefault":true}}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","namespace":"acme/platform","repository":"infra","branch":"main","provider":"GITLAB","space":"{team}"},"manageState":false}' through B
    Then it answers 201
    And the answer's apiHost is '"{gitlabHost}"'
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
    When a commit to "main" of the GitLab project "acme/platform/infra" is kept as "pushed"
    And token "h" sends "POST /api/v1/stacks/infra/sync-commit" through B
    Then it answers 200
    And the answer tracks the commit kept as "pushed" at the branch head kept as "pushed"
    When token "h" sends "POST /api/v1/stacks/infra/set-current-commit" with '{"sha":"{seed}"}' through A
    Then it answers 200
    And the answer tracks the commit kept as "seed" at the branch head kept as "pushed"

  @op:gitlabIntegrationCreate @op:gitlabIntegration @op:gitlabIntegrationUpdate @op:gitlabIntegrationDelete @op:gitlabIntegrationTest @case:denial
  Scenario: A reader of a space sees its integrations without their secrets, and changes nothing
    Given the noRole key is space-reader on the space "{team}"
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Lab","spaceID":"{team}"}}' through A
    Then the answer's id names "g"
    When token "m" sends "GET /api/v1/gitlab-integrations/{g}" through B
    Then it answers 200
    And the answer's webhookSecret is '""'
    And the answer's webhookUrl is '""'
    When token "m" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Mine","spaceID":"{team}"}}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "PUT /api/v1/gitlab-integrations/{g}" with '{"customInput":{"space":"{team}"}}' through B
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/gitlab-integrations/{g}" through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "POST /api/v1/gitlab-integrations/{g}/test" through B
    Then it answers a 403 problem "forbidden"

  @op:gitlabIntegrationCreate @op:gitlabIntegrationTest @op:gitlabIntegrationUpdate @op:stackSyncCommit @case:failure
  Scenario: A bad host, a refused token, another space and a stack with no integration are refused
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"http://gitlab.example","privateToken":"t","customInput":{"name":"Bad","spaceID":"acme"}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/apiHost"
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"revoked","customInput":{"name":"Revoked","spaceID":"acme"}}' through B
    Then it answers 201
    And the answer's id names "r"
    When token "h" sends "POST /api/v1/gitlab-integrations/{r}/test" through A
    Then it answers 200
    And the answer is 'false'
    When token "h" sends "PUT /api/v1/gitlab-integrations/{r}" with '{"customInput":{"space":"{team}"}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/customInput/space"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Orphan","namespace":"acme/platform","repository":"infra","branch":"main","provider":"GITLAB","space":"{team}"},"manageState":false}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/stacks/orphan/sync-commit" through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/vcsIntegrationId"

  @op:gitlabIntegrationCreate @op:repositories @op:branches @op:stackCreate @op:vcsIntegrationSearchUsers @op:vcsIntegrationSearchUsersSuggestions @case:success
  Scenario: A user pages the default's repositories and branches, and finds the stacks that use it
    Given a GitLab project "acme/platform/web" that "dev" maintains, its head of "main" kept as "web"
    And a commit to "dev" of the GitLab project "acme/platform/infra" is kept as "dev"
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Main","spaceID":"acme","isDefault":true}}' through A
    Then it answers 201
    And the answer's id names "g"
    When token "h" sends "GET /api/v1/repositories?provider=GITLAB&limit=1" through B
    Then it answers 200
    And the answer's items is '[{"namespace":"acme/platform","id":"infra"}]'
    And the answer's nextCursor is kept as "next"
    When token "h" sends "GET /api/v1/repositories?provider=GITLAB&limit=1&cursor={next}" through A
    Then it answers 200
    And the answer's items is '[{"namespace":"acme/platform","id":"web"}]'
    And the answer leaves out "nextCursor"
    When token "h" sends "GET /api/v1/branches?provider=GITLAB&namespace=acme%2Fplatform&repository=infra&vcsIntegrationID={g}&limit=1" through B
    Then it answers 200
    And the answer's items is '["dev"]'
    And the answer's nextCursor is kept as "next"
    When token "h" sends "GET /api/v1/branches?provider=GITLAB&namespace=acme%2Fplatform&repository=infra&vcsIntegrationID={g}&limit=1&cursor={next}" through A
    Then it answers 200
    And the answer's items is '["main"]'
    And the answer leaves out "nextCursor"
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Other","spaceID":"acme"}}' through B
    Then the answer's id names "o"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Bound","namespace":"acme/platform","repository":"infra","branch":"main","provider":"GITLAB","vcsIntegrationId":"{g}","space":"{team}"},"manageState":false}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Plain","namespace":"acme/platform","repository":"web","branch":"main","provider":"GITLAB","space":"{team}"},"manageState":false}' through B
    Then it answers 201
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Elsewhere","namespace":"acme/platform","repository":"infra","branch":"main","provider":"GITLAB","vcsIntegrationId":"{o}","space":"{team}"},"manageState":false}' through A
    Then it answers 201
    When token "h" sends "GET /api/v1/vcs-integrations/{g}/search-users?input=%7B%7D" through B
    Then it answers 200
    And the answer finds the stacks "bound, plain" using it
    When token "h" sends "GET /api/v1/vcs-integrations/{o}/search-users?input=%7B%7D" through A
    Then it answers 200
    And the answer finds the stacks "elsewhere" using it
    When token "h" sends "GET /api/v1/vcs-integrations/{g}/search-users-suggestions?input=%7B%22fields%22%3A%5B%22name%22%5D%7D" through B
    Then it answers 200
    And the answer suggests the name values "Bound:1, Plain:1" of 2 stacks

  @op:gitlabIntegrationCreate @op:repositories @op:branches @op:vcsIntegrationSearchUsers @op:vcsIntegrationSearchUsersSuggestions @case:denial
  Scenario: A reader browses an integration its space inherits, and finds none its spaces cannot reach
    Given the noRole key is space-reader on the space "{team}"
    When token "h" sends "POST /api/v1/spaces" with '{"name":"Ops","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "ops"
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Top","spaceID":"acme"}}' through B
    Then the answer's id names "top"
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Ops","spaceID":"{ops}"}}' through A
    Then the answer's id names "o"
    When token "m" sends "GET /api/v1/repositories?vcsIntegrationID={top}" through B
    Then it answers 200
    And the answer's items is '[{"namespace":"acme/platform","id":"infra"}]'
    When token "m" sends "GET /api/v1/repositories?vcsIntegrationID={o}" through A
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/branches?provider=GITLAB&namespace=acme%2Fplatform&repository=infra&vcsIntegrationID={o}" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/vcs-integrations/{o}/search-users?input=%7B%7D" through A
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/vcs-integrations/{o}/search-users-suggestions?input=%7B%7D" through B
    Then it answers a 404 problem "not-found"

  @op:gitlabIntegrationCreate @op:repositories @op:branches @case:failure
  Scenario: Browsing with no provider, through raw Git, with no default, a refused token, a bad cursor or of a missing project is refused
    When token "h" sends "GET /api/v1/repositories" through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/provider"
    When token "h" sends "GET /api/v1/repositories?provider=GIT" through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/provider"
    When token "h" sends "GET /api/v1/branches?provider=GIT&namespace=acme&repository=infra" through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/repositoryURL"
    When token "h" sends "GET /api/v1/repositories?provider=GITLAB" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"revoked","customInput":{"name":"Revoked","spaceID":"acme","isDefault":true}}' through A
    Then it answers 201
    When token "h" sends "GET /api/v1/repositories?provider=GITLAB" through B
    Then it answers a 502 problem "upstream-error"
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Main","spaceID":"acme"}}' through A
    Then the answer's id names "g"
    When token "h" sends "GET /api/v1/repositories?vcsIntegrationID={g}&cursor=nope" through B
    Then it answers a 400 problem "invalid-cursor"
    When token "h" sends "GET /api/v1/branches?provider=GITLAB&namespace=acme%2Fplatform&repository=gone&vcsIntegrationID={g}" through A
    Then it answers a 404 problem "not-found"

  @op:gitlabIntegration @op:gitlabIntegrationDelete @case:failure
  Scenario: A missing GitLab integration cannot be read or deleted, and deletion succeeds only once
    Given the noRole key is space-reader on the space "{team}"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Secret","description":"","inheritEntities":false,"parentSpace":"acme"}' through B
    And the answer's id is the space "secret"
    When token "h" sends "GET /api/v1/gitlab-integrations/missing-integration" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/gitlab-integrations/missing-integration" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Evidence","spaceID":"{secret}","labels":["infra"]}}' through A
    Then it answers 201
    And the answer's id names "hidden"
    When token "h" sends "GET /api/v1/gitlab-integrations/{hidden}" through A
    Then it answers 200
    And the answer's name is '"Evidence"'
    When token "h" sends "DELETE /api/v1/gitlab-integrations/{hidden}" through B
    Then it answers 200
    When token "h" sends "DELETE /api/v1/gitlab-integrations/{hidden}" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/gitlab-integrations/{hidden}" through B
    Then it answers a 404 problem "not-found"

  @op:gitlabIntegration @op:vcsIntegrationTest @case:denial
  Scenario: A GitLab integration in an unreadable space is hidden from reads and connection tests
    Given the noRole key is space-reader on the space "{team}"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Secret","description":"","inheritEntities":false,"parentSpace":"acme"}' through B
    And the answer's id is the space "secret"
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Evidence","spaceID":"{secret}","labels":["infra"]}}' through A
    And it answers 201
    And the answer's id names "hidden"
    When token "m" sends "GET /api/v1/gitlab-integrations/{hidden}" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/vcs-integrations/{hidden}/test?provider=GITLAB" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/gitlab-integrations/{hidden}" through B
    Then it answers 200
    And the answer's name is '"Evidence"'

  @op:gitlabIntegrationPatch @op:vcsIntegrationTest @case:success
  Scenario: A GitLab merge patch changes one member, preserves the rest and returns a new ETag
    Given token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Evidence","spaceID":"{team}","labels":["infra"],"useGitCheckout":true,"vcsChecks":"ALL","vcsCheckOptions":{"individualFailuresOnly":true,"individualSkipUnchanged":true}}}' through A
    And it answers 201
    And the answer's id names "probe"
    And token "h" sends "GET /api/v1/gitlab-integrations/{probe}" through B
    And it answers 200
    And the answer's ETag is kept as "before"
    When token "h" sends "PATCH /api/v1/gitlab-integrations/{probe}" with '{"customInput":{"description":"Patched description"}}' if matching the ETag "before" through A
    Then it answers 200
    And the answer's ETag differs from "before"
    And the answer's ETag is kept as "after"
    And the answer's description is '"Patched description"'
    And the answer's name is '"Evidence"'
    And the answer's labels is '["infra"]'
    And the answer's vcsChecks is '"ALL"'
    And the answer's vcsCheckOptions is '{"individualFailuresOnly":true,"individualSkipUnchanged":true}'
    And the answer's useGitCheckout is 'true'
    And the answer's apiHost is '"{gitlabHost}"'
    When token "h" sends "GET /api/v1/gitlab-integrations/{probe}" through B
    Then it answers 200
    And the answer's description is '"Patched description"'
    And the answer's labels is '["infra"]'
    When token "h" sends "GET /api/v1/vcs-integrations/{probe}/test?provider=GITLAB" through B
    Then it answers 200
    And the answer's status is '"SUCCESS"'
    When token "h" sends "PATCH /api/v1/gitlab-integrations/{probe}" with '{"privateToken":null,"customInput":{"description":null,"labels":null,"vcsChecks":null,"useGitCheckout":null,"vcsCheckOptions":null}}' if matching the ETag "after" through A
    Then it answers 200
    And the answer's ETag differs from "after"
    And the answer's description is '""'
    And the answer's labels is '[]'
    And the answer's vcsChecks is '"INDIVIDUAL"'
    And the answer's vcsCheckOptions is '{"individualFailuresOnly":false,"individualSkipUnchanged":false}'
    And the answer's useGitCheckout is 'false'
    When token "h" sends "GET /api/v1/vcs-integrations/{probe}/test?provider=GITLAB" through B
    Then it answers 200
    And the answer's status is '"SUCCESS"'

  @op:gitlabIntegrationPatch @case:denial
  Scenario: A GitLab reader cannot merge patch an integration it can read
    Given the noRole key is space-reader on the space "{team}"
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Evidence","spaceID":"{team}","labels":["infra"]}}' through A
    And it answers 201
    And the answer's id names "probe"
    When token "m" sends "GET /api/v1/gitlab-integrations/{probe}" through B
    Then it answers 200
    When token "m" sends "PATCH /api/v1/gitlab-integrations/{probe}" with '{"customInput":{"description":"Forbidden description"}}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "h" sends "GET /api/v1/gitlab-integrations/{probe}" through B
    Then it answers 200
    And the answer's description is '""'
    And the answer's labels is '["infra"]'

  @op:gitlabIntegrationPatch @case:failure
  Scenario: A GitLab merge patch refuses a stale ETag and unknown members without changing the integration
    Given token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Evidence","spaceID":"{team}","labels":["infra"]}}' through A
    And it answers 201
    And the answer's id names "probe"
    And token "h" sends "GET /api/v1/gitlab-integrations/{probe}" through B
    And it answers 200
    And the answer's ETag is kept as "before"
    When token "h" sends "PATCH /api/v1/gitlab-integrations/{probe}" with '{"customInput":{"description":"Current description"}}' if matching the ETag "before" through A
    Then it answers 200
    And the answer's ETag differs from "before"
    And the answer's ETag is kept as "current"
    When token "h" sends "PATCH /api/v1/gitlab-integrations/{probe}" with '{"customInput":{"description":"Stale description"}}' if matching the ETag "before" through B
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "PATCH /api/v1/gitlab-integrations/{probe}" with '{"unrecognizedSetting":true}' if matching the ETag "current" through A
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "PATCH /api/v1/gitlab-integrations/{probe}" with '{"customInput":{"unrecognizedSetting":true}}' if matching the ETag "current" through B
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "GET /api/v1/gitlab-integrations/{probe}" through A
    Then it answers 200
    And the answer's description is '"Current description"'
    And the answer's labels is '["infra"]'
    When token "h" sends "PATCH /api/v1/gitlab-integrations/{probe}" with '{"customInput":{"description":"Final description"}}' if matching the ETag "current" through B
    Then it answers 200
    And the answer's description is '"Final description"'

  @op:vcsIntegrationSearchUsers @op:vcsIntegrationSearchUsersSuggestions @case:failure
  Scenario: User search refuses a bad cursor, suggestions refuse unknown input, and missing or hidden integrations stay missing
    Given the noRole key is space-reader on the space "{team}"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Secret","description":"","inheritEntities":false,"parentSpace":"acme"}' through B
    And the answer's id is the space "secret"
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Hidden","spaceID":"{secret}"}}' through A
    And it answers 201
    And the answer's id names "hidden"
    When token "h" sends "GET /api/v1/vcs-integrations/{hidden}/search-users?input=%7B%22after%22%3A%22nope%22%7D" through B
    Then it answers a 400 problem "invalid-cursor"
    When token "h" sends "GET /api/v1/vcs-integrations/{hidden}/search-users-suggestions?input=%7B%22after%22%3A%22nope%22%7D" through A
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "GET /api/v1/vcs-integrations/{hidden}/search-users-suggestions?input=not-json" through B
    Then it answers a 400 problem "invalid-request"
    When token "h" sends "GET /api/v1/vcs-integrations/missing-integration/search-users?input=%7B%7D" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/vcs-integrations/missing-integration/search-users-suggestions?input=%7B%7D" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/vcs-integrations/{hidden}/search-users?input=%7B%7D" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "GET /api/v1/vcs-integrations/{hidden}/search-users-suggestions?input=%7B%7D" through A
    Then it answers a 404 problem "not-found"

  @op:gitlabIntegrationRegenerateWebhookSecret @op:gitlabWebhooksEndpoint @case:success @webhook-controls
  Scenario: A GitLab admin rotates secrets once per key and reads the configured delivery URL
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Webhook control","spaceID":"acme","isDefault":true}}' through A
    Then it answers 201
    And the answer's id names "hookIntegration"
    And the answer's webhook secret is kept as "originalHook"
    When token "h" sends "GET /api/v1/gitlab-webhooks-endpoint" through B
    Then it answers 200
    And the webhook endpoint in the answer is "http://infraweave.test/webhooks/vcs/gitlab/{hookIntegration}"
    When token "h" regenerates the webhook secret at "/api/v1/gitlab-integrations/{hookIntegration}/regenerate-webhook-secret" with idempotency key "webhook-control-first" through A
    Then it answers 200
    And the answer's webhook secret differs from "originalHook"
    And the answer's webhook secret is kept as "firstHook"
    When token "h" sends "GET /api/v1/gitlab-integrations/{hookIntegration}" through B
    Then it answers 200
    And the answer's webhookSecret is '"{firstHook}"'
    When token "h" regenerates the webhook secret at "/api/v1/gitlab-integrations/{hookIntegration}/regenerate-webhook-secret" with idempotency key "webhook-control-first" through B
    Then it answers 200
    And the answer's webhookSecret is '"{firstHook}"'
    And integration "hookIntegration" has 1 secret rotation audit entries and never logs or audits secrets "originalHook, firstHook"
    When token "h" sends "POST /api/v1/gitlab-integrations/{hookIntegration}/regenerate-webhook-secret" through B
    Then it answers 200
    And the answer's webhook secret differs from "firstHook"
    And the answer's webhook secret is kept as "secondHook"
    When token "h" sends "GET /api/v1/gitlab-integrations/{hookIntegration}" through A
    Then it answers 200
    And the answer's webhookSecret is '"{secondHook}"'
    And integration "hookIntegration" has 2 secret rotation audit entries and never logs or audits secrets "originalHook, firstHook, secondHook"

  @op:gitlabIntegrationRegenerateWebhookSecret @op:gitlabWebhooksEndpoint @case:denial @webhook-controls
  Scenario: A GitLab space reader cannot rotate a secret or read the delivery URL
    Given the noRole key is space-reader on the space "acme"
    And token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Protected webhook","spaceID":"acme","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "hookIntegration"
    And the answer's webhook secret is kept as "untouchedHook"
    When token "m" sends "GET /api/v1/gitlab-webhooks-endpoint" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "m" sends "POST /api/v1/gitlab-integrations/{hookIntegration}/regenerate-webhook-secret" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"SPACE_ADMIN"'
    When token "h" sends "GET /api/v1/gitlab-integrations/{hookIntegration}" through B
    Then it answers 200
    And the answer's webhookSecret is '"{untouchedHook}"'
    And integration "hookIntegration" has 0 secret rotation audit entries and never logs or audits secrets "untouchedHook"

  @op:gitlabIntegrationRegenerateWebhookSecret @op:gitlabWebhooksEndpoint @case:failure @webhook-controls
  Scenario: GitLab webhook controls refuse missing defaults and missing or hidden integrations
    Given the noRole key is space-reader on the space "{team}"
    When token "h" sends "GET /api/v1/gitlab-webhooks-endpoint" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/gitlab-integrations/missing-integration/regenerate-webhook-secret" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/spaces" with '{"name":"Private hooks","description":"","inheritEntities":false,"parentSpace":"acme"}' through A
    Then it answers 201
    And the answer's id is the space "privateHooks"
    When token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Hidden hook","spaceID":"{privateHooks}"}}' through B
    Then it answers 201
    And the answer's id names "hookIntegration"
    When token "m" sends "POST /api/v1/gitlab-integrations/{hookIntegration}/regenerate-webhook-secret" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "DELETE /api/v1/gitlab-integrations/{hookIntegration}" through B
    Then it answers 200
    When token "h" sends "POST /api/v1/gitlab-integrations/{hookIntegration}/regenerate-webhook-secret" through A
    Then it answers a 404 problem "not-found"

  @op:vcsIntegrationTest @case:failure @webhook-controls
  Scenario: A GitLab connection test checks the delivery URL and every consumed hook event
    Given token "h" sends "POST /api/v1/gitlab-integrations" with '{"apiHost":"{gitlabHost}","privateToken":"{tok}","customInput":{"name":"Hook check","spaceID":"acme","isDefault":true}}' through A
    And it answers 201
    And the answer's id names "hookIntegration"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Hook source","namespace":"acme/platform","repository":"infra","branch":"main","provider":"GITLAB","vcsIntegrationId":"{hookIntegration}","space":"{team}"},"manageState":false}' through B
    And it answers 201
    And the GitLab repository "acme/platform/infra" has no webhook
    When token "h" sends "GET /api/v1/vcs-integrations/{hookIntegration}/test?provider=GITLAB" through A
    Then it answers 200
    And the answer's WEBHOOK check is FAIL
    And the failed webhook check explains "acme/platform/infra" against "http://infraweave.test/webhooks/vcs/gitlab/{hookIntegration}"
    When the GitLab repository "acme/platform/infra" has a webhook to "https://elsewhere.invalid/hooks" for events "push_events, tag_push_events, merge_requests_events, note_events"
    And token "h" sends "GET /api/v1/vcs-integrations/{hookIntegration}/test?provider=GITLAB" through B
    Then it answers 200
    And the answer's WEBHOOK check is FAIL
    And the failed webhook check explains "acme/platform/infra" against "http://infraweave.test/webhooks/vcs/gitlab/{hookIntegration}"
    When the GitLab repository "acme/platform/infra" has a webhook to "http://infraweave.test/webhooks/vcs/gitlab/{hookIntegration}" for events "push_events"
    And token "h" sends "GET /api/v1/vcs-integrations/{hookIntegration}/test?provider=GITLAB" through A
    Then it answers 200
    And the answer's WEBHOOK check is FAIL
    And the failed webhook check explains "acme/platform/infra" against "http://infraweave.test/webhooks/vcs/gitlab/{hookIntegration}"
    When the GitLab repository "acme/platform/infra" has a webhook to "http://infraweave.test/webhooks/vcs/gitlab/{hookIntegration}" for events "push_events, tag_push_events, merge_requests_events, note_events"
    And token "h" sends "GET /api/v1/vcs-integrations/{hookIntegration}/test?provider=GITLAB" through B
    Then it answers 200
    And the answer's WEBHOOK check is SUCCESS
    And the answer's status is '"SUCCESS"'

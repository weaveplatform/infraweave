@postgres
Feature: Named webhooks
  An admin of a space creates webhooks in it, each with a signing secret and
  secret headers that no answer, audit entry or log line holds again. A
  webhook's ID is made from its first name and stays when it is renamed. A
  webhook in a space the caller cannot read answers as one that does not
  exist.
  ref: decision 0015 § "HTTP delivery"

  Rule: An admin manages webhooks

    Background:
      Given two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And the noRole key is exchanged through A for token "m"

    @op:namedWebhooksIntegrationCreate @op:namedWebhooksIntegration @op:searchNamedWebhooksIntegrations @op:searchNamedWebhooksIntegrationsSuggestions @op:namedWebhooksIntegrationUpdate @op:namedWebhooksIntegrationPatch @op:namedWebhooksIntegrationDelete @op:integrationsCount @case:success
    Scenario: An admin creates a webhook, finds, renames, changes and deletes it
      When token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"iw Ünï Name!","space":"legacy","endpoint":"http://hooks.example.com/run","enabled":true,"labels":["ops","chat"],"secret":"first-signing-secret"}' through A
      Then it answers 201
      And the answer's id is '"iw-uni-name"'
      And the answer's name is '"iw Ünï Name!"'
      And the answer's space.id is '"legacy"'
      And the answer's labels is '["chat","ops"]'
      And the answer's retryOnFailure is 'false'
      And the answer's secretHeaders is '[]'
      And the answer's secret is '""'
      And the answer's deleted is 'false'
      When token "h" sends "POST /api/v1/named-webhooks-integrations/search" with '{"predicates":[{"field":"label","constraint":{"stringEquals":["ops"]}}]}' through B
      Then it answers 200
      And the answer's edges.0.node.id is '"iw-uni-name"'
      When token "h" sends "POST /api/v1/named-webhooks-integrations/search/suggestions" with '{"fields":["name"]}' through A
      Then it answers 200
      And the answer's filteredCount is '1'
      When token "h" sends "GET /api/v1/integrations-count" through B
      Then the answer's webhooks is '1'
      When token "h" sends "PUT /api/v1/named-webhooks-integrations/iw-uni-name" with '{"name":"Pager","space":"legacy","endpoint":"https://hooks.example.com/run","enabled":true,"labels":[],"retryOnFailure":true}' through B
      Then it answers 200
      And the answer's id is '"iw-uni-name"'
      And the answer's name is '"Pager"'
      And the answer's retryOnFailure is 'true'
      When token "h" sends "PATCH /api/v1/named-webhooks-integrations/iw-uni-name" with '{"enabled":false}' through A
      Then it answers 200
      And the answer's enabled is 'false'
      And the answer's name is '"Pager"'
      When token "h" sends "DELETE /api/v1/named-webhooks-integrations/iw-uni-name" through B
      Then it answers 200
      And the answer's deleted is 'true'
      When token "h" sends "GET /api/v1/named-webhooks-integrations/iw-uni-name" through A
      Then it answers a 404 problem "not-found"

    @op:namedWebhooksIntegrationCreate @op:namedWebhooksIntegrationUpdate @op:namedWebhooksIntegrationPatch @op:namedWebhooksIntegrationSetHeaders @case:failure
    Scenario: What no webhook can hold is refused with the reason
      Given token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Pager","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Other","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Pager","space":"acme","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' through B
      Then it answers a 409 problem "already-exists"
      And the problem's detail names "webhook integration with this name already exists for this account"
      When token "h" sends "PATCH /api/v1/named-webhooks-integrations/other" with '{"name":"Pager"}' through A
      Then it answers a 409 problem "already-exists"
      When token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"New","space":"legacy","endpoint":"hooks.example.com","enabled":true,"labels":[]}' through A
      Then it answers a 422 problem "validation-failed"
      And the problem refuses the field "/endpoint" saying 'endpoint must be a valid URL (parse "hooks.example.com": invalid URI for request)'
      When token "h" sends "PUT /api/v1/named-webhooks-integrations/other" with '{"name":"Other","space":"legacy","endpoint":"","enabled":true,"labels":[]}' through B
      Then it answers a 422 problem "validation-failed"
      And the problem refuses the field "/endpoint" saying 'endpoint must not be empty'
      When token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"New","space":"legacy","endpoint":"ftp://hooks.example.com","enabled":true,"labels":[]}' through A
      Then it answers a 422 problem "validation-failed"
      And the problem refuses the field "/endpoint" saying 'endpoint must be a valid URL (the scheme "ftp" is not http or https)'
      When token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"New","space":"legacy","endpoint":"https://user:hidden@hooks.example.com","enabled":true,"labels":[]}' through A
      Then it answers a 422 problem "validation-failed"
      And the problem refuses the field "/endpoint" saying 'endpoint must not hold a user name or a password; set a secret header named Authorization instead'
      When token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":" ","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' through A
      Then it answers a 422 problem "validation-failed"
      And the problem refuses the field "/name" saying 'name must not be empty'
      When token "h" sends "POST /api/v1/named-webhooks-integrations/pager/set-headers" with '{"entries":[{"key":"X Both","value":"a-header-value"}]}' through A
      Then it answers a 422 problem "validation-failed"
      And the problem refuses the field "/entries/0/key" saying 'invalid key "X Both": whitespace is not allowed'

    @op:namedWebhooksIntegrationSetHeaders @op:namedWebhooksIntegrationDeleteHeaders @op:namedWebhooksIntegrationUpdate @case:success
    Scenario: Secret headers keep their case and nothing answers, audits or logs a secret
      Given token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Pager","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[],"secret":"first-signing-secret"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/named-webhooks-integrations/pager/set-headers" with '{"entries":[{"key":"X-Both","value":"upper-header-value"},{"key":"x-both","value":"lower-header-value"}]}' through B
      Then it answers 200
      And the answer's secretHeaders is '["X-Both","x-both"]'
      When token "h" sends "POST /api/v1/named-webhooks-integrations/pager/delete-headers" with '{"headerKeys":["X-Both","X-Absent"]}' through A
      Then it answers 200
      And the answer's secretHeaders is '["x-both"]'
      When token "h" sends "PATCH /api/v1/named-webhooks-integrations/pager" with '{"secret":"second-signing-secret"}' through B
      Then it answers 200
      And the accountAdmin account's audit trail holds "named_webhook.create"
      And the accountAdmin account's audit trail holds "named_webhook.set_headers"
      And the accountAdmin account's audit trail holds "named_webhook.delete_headers"
      And the accountAdmin account's audit trail holds "named_webhook.update"
      And no answer of the scenario, log line of A or B, audit entry or event holds "first-signing-secret"
      And no answer of the scenario, log line of A or B, audit entry or event holds "second-signing-secret"
      And no answer of the scenario, log line of A or B, audit entry or event holds "upper-header-value"
      And no answer of the scenario, log line of A or B, audit entry or event holds "lower-header-value"

    @op:namedWebhooksIntegrationCreate @op:namedWebhooksIntegration @op:namedWebhooksIntegrationUpdate @op:namedWebhooksIntegrationPatch @op:namedWebhooksIntegrationDelete @op:namedWebhooksIntegrationSetHeaders @op:namedWebhooksIntegrationDeleteHeaders @op:namedWebhooksIntegrationDeliveries @op:namedWebhooksIntegrationDeliveryDetails @op:searchNamedWebhooksIntegrations @op:searchNamedWebhooksIntegrationsSuggestions @case:denial
    Scenario: Only a space's readers see its webhooks and only its admins change them
      Given token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Pager","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' through A
      And it answers 201
      Then "GET /api/v1/named-webhooks-integrations/pager" through B with token "m" answers a 404 problem "not-found"
      And "DELETE /api/v1/named-webhooks-integrations/pager" through A with token "m" answers a 404 problem "not-found"
      And "GET /api/v1/named-webhooks-integrations/pager" through A with token "m" answers a 404 problem "not-found"
      And "GET /api/v1/named-webhooks-integrations/absent" through A with token "m" answers a 404 problem "not-found"
      And the answers for "pager" and "absent" are one problem but for the ID
      And "GET /api/v1/named-webhooks-integrations/pager/deliveries" through A with token "m" answers a 404 problem "not-found"
      And "GET /api/v1/named-webhooks-integrations/pager/delivery-details?key=01KACME0000000000000000009" through B with token "m" answers a 404 problem "not-found"
      When token "m" sends "POST /api/v1/named-webhooks-integrations/search" with '{}' through A
      Then it answers 200
      And the answer's edges is '[]'
      When token "m" sends "POST /api/v1/named-webhooks-integrations/search/suggestions" with '{}' through B
      Then it answers 200
      And the answer's filteredCount is '0'
      Given token "h" sends "POST /api/v1/api-key-role-bindings" with '{"apiKeyID":"01KACME000000000000000000A","roleID":"space-reader","spaceID":"legacy"}' through A
      And it answers 201
      Then "GET /api/v1/named-webhooks-integrations/pager" through B with token "m" eventually answers 200
      And "POST /api/v1/named-webhooks-integrations" through A with token "m" and '{"name":"Mine","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' answers a 403 problem "forbidden"
      And "PUT /api/v1/named-webhooks-integrations/pager" through B with token "m" and '{"name":"Mine","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' answers a 403 problem "forbidden"
      And "PATCH /api/v1/named-webhooks-integrations/pager" through B with token "m" and '{"enabled":false}' answers a 403 problem "forbidden"
      And "DELETE /api/v1/named-webhooks-integrations/pager" through A with token "m" answers a 403 problem "forbidden"
      And "GET /api/v1/named-webhooks-integrations/pager/deliveries" through B with token "m" answers a 403 problem "forbidden"
      And "GET /api/v1/named-webhooks-integrations/pager/delivery-details?key=01KACME0000000000000000009" through A with token "m" answers a 403 problem "forbidden"
      And "POST /api/v1/named-webhooks-integrations/pager/set-headers" through B with token "m" and '{"entries":[]}' answers a 403 problem "forbidden"
      And "POST /api/v1/named-webhooks-integrations/pager/delete-headers" through A with token "m" and '{"headerKeys":[]}' answers a 403 problem "forbidden"

    @op:namedWebhooksIntegration @case:denial
    Scenario: Without the capability no webhook operation is served
      Given token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Pager","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' through A
      And it answers 201
      When both servers restart with the features "webhooks" switched off
      Then "GET /api/v1/named-webhooks-integrations/pager" through A with token "h" answers a 403 problem "feature-disabled"
      And "POST /api/v1/named-webhooks-integrations/search" through B with token "h" and '{}' answers a 403 problem "feature-disabled"

  @objectstore @vcs @notification-policies
  Rule: A notification policy calls the webhooks its space reaches

    Background:
      Given the release indexes serve the recorded fixtures
      And two infraweave servers, A and B, on one database, whose jobs are leased for 5 seconds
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
      And a webhook receiver "hook"

    @op:namedWebhooksIntegrationCreate @op:namedWebhooksIntegrationDeliveries @op:namedWebhooksIntegrationDeliveryDetails @case:success
    Scenario: A signed request reaches the webhook and its log holds no secret the receiver repeats
      Given the receiver "hook" repeats what it is sent with the status 200
      And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Hook","space":"legacy","endpoint":"{hook}/run","enabled":true,"labels":["ops"],"secret":"first-signing-secret"}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/named-webhooks-integrations/hook/set-headers" with '{"entries":[{"key":"X-Token","value":"upper-header-value"}]}' through B
      And it answers 200
      And token "h" sends "POST /api/v1/policies" with '{"name":"Caller","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nwebhook contains {\"endpoint_id\": hook.id, \"headers\": {\"X-Token\": \"a-rule\", \"X-Signature-256\": \"a-rule\", \"X-Rule\": \"kept\"}} if {\n  input.run_updated.state == \"READY\"\n  some hook in input.webhook_endpoints\n  \"ops\" in hook.labels\n}\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then it answers 200
      And the answer's id names "run"
      And the receiver "hook" eventually got 1 request
      And request 1 of the receiver "hook" is a "POST" to "/run" signed with "first-signing-secret"
      And request 1 of the receiver "hook" has the header "X-Token" '["upper-header-value"]'
      And request 1 of the receiver "hook" has the header "X-Rule" '["kept"]'
      And request 1 of the receiver "hook" has the header "X-Infraweave-Event" '["run_updated"]'
      And the body of request 1 of the receiver "hook" has run.id '"{run}"'
      And the body of request 1 of the receiver "hook" has state '"READY"'
      And token "h" eventually reads 1 delivery of the webhook "hook", newest first with the statuses "200", through B
      When token "h" sends "GET /api/v1/named-webhooks-integrations/hook/delivery-details?key={delivery}" through A
      Then it answers 200
      And the answer leaves out "responseError"
      And the delivery answered has the request header "X-Token" "[redacted]"
      And the delivery answered has the response header "X-Token" "[redacted]"
      And the delivery answered has the request header "X-Rule" "kept"
      And the delivery answered has bodies that hold "{run}"
      And no answer of the scenario, log line of A or B, audit entry or event holds "first-signing-secret"
      And no answer of the scenario, log line of A or B, audit entry or event holds "upper-header-value"

    @op:namedWebhooksIntegrationDeliveries @op:namedWebhooksIntegrationDeliveryDetails @case:failure
    Scenario: A blocked address gets no request and the log says why
      Given a webhook receiver "inside" on the loopback address
      And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Inside","space":"legacy","endpoint":"{inside}","enabled":true,"labels":[],"retryOnFailure":true}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/policies" with '{"name":"Caller","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nwebhook contains {\"endpoint_id\": \"inside\"} if input.run_updated.state == \"READY\"\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then it answers 200
      And token "h" eventually reads 1 delivery of the webhook "inside", newest first with the statuses "0", through B
      When token "h" sends "GET /api/v1/named-webhooks-integrations/inside/delivery-details?key={delivery}" through A
      Then it answers 200
      And the delivery answered has no answer because "the endpoint's address is blocked"
      And the receiver "inside" got 0 requests
      When token "h" sends "GET /api/v1/named-webhooks-integrations/inside/delivery-details?key=01KACME0000000000000000009" through B
      Then it answers a 404 problem "not-found"
      When token "h" sends "GET /api/v1/named-webhooks-integrations/inside/deliveries?token=nowhere" through A
      Then it answers a 400 problem "invalid-cursor"

    @op:namedWebhooksIntegrationDeliveries @case:success
    Scenario: A delivery that fails is sent again under the same ID, also after its server is killed
      Given the receiver "hook" answers 503 with the Retry-After "1", then holds its answer, then answers 204
      And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Hook","space":"legacy","endpoint":"{hook}","enabled":true,"labels":[],"retryOnFailure":true}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/policies" with '{"name":"Caller","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nwebhook contains {\"endpoint_id\": \"hook\"} if input.run_updated.state == \"READY\"\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then it answers 200
      And the receiver "hook" eventually got 2 requests
      When the server sending to a webhook is killed
      Then the receiver "hook" eventually got 3 requests
      And every request of the receiver "hook" has the same "X-Infraweave-Delivery"
      And the attempts recorded are "204,503"

    @op:namedWebhooksIntegrationDeliveries @op:namedWebhooksIntegrationPatch @case:failure
    Scenario: Ten deliveries that fail in a row switch the webhook off and tell an admin once
      Given the receiver "hook" answers 404
      And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Hook","space":"legacy","endpoint":"{hook}","enabled":true,"labels":[],"retryOnFailure":true}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/policies" with '{"name":"Caller","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nwebhook contains {\"endpoint_id\": \"hook\", \"payload\": {\"n\": n}} if {\n  input.run_updated.state == \"READY\"\n  some n in numbers.range(1, 10)\n}\nwebhook contains {\"endpoint_id\": \"hook\", \"payload\": {\"error\": input.internal_error.error}} if input.internal_error\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then it answers 200
      And token "h" eventually reads that the webhook "hook" is switched off through B
      And the account's inbox eventually holds 1 entry titled 'The webhook "hook" was switched off.'
      And every event of the account has been routed
      And the receiver "hook" got 10 requests

    @op:namedWebhooksIntegrationCreate @op:namedWebhooksIntegrationDeliveries @case:denial
    Scenario: A policy that names another space's webhook sends nothing
      Given token "h" sends "POST /api/v1/spaces" with '{"name":"Sibling","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
      And it answers 201
      And the answer's id names "sibling"
      And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Hook","space":"{sibling}","endpoint":"{hook}","enabled":true,"labels":[]}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/policies" with '{"name":"Caller","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nwebhook contains {\"endpoint_id\": \"hook\"} if input.run_updated.state == \"READY\"\ninbox contains {\"title\": sprintf(\"%d webhooks\", [count(input.webhook_endpoints)])} if input.run_updated.state == \"READY\"\n"}' through A
      And it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then it answers 200
      And the account's inbox eventually holds 1 entry titled '0 webhooks'
      And a webhook delivery eventually failed with 'there is no webhook "hook" in the policy'
      And the receiver "hook" got 0 requests
      And token "h" eventually reads 0 deliveries of the webhook "hook", newest first with the statuses "", through B

  @objectstore @vcs
  Rule: A stack or module calls its own webhooks

    Background:
      Given the release indexes serve the recorded fixtures
      And two infraweave servers, A and B, on one database
      And the accountAdmin key is exchanged through A for token "h"
      And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
      And a certificate signing request for a P-256 key is kept as "csr"
      And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"{top}","certificateSigningRequest":"{csr}"}' through A
      And the answer's id names "pool"
      And a Git repository "infra" with the files:
        | main.tf | terraform {} |
      And the head of "main" of "infra" is kept as "seed"
      And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{top}","workerPool":"{pool}"},"manageState":false}' through A
      And it answers 201
      And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
      And a webhook receiver "hook"
      And a webhook receiver "quiet"

    @op:webhooksIntegrationCreate @op:webhooksIntegration @op:webhooksIntegrationUpdate @op:webhooksIntegrationPatch @op:webhooksIntegrationDelete @op:webhooksIntegrationDeliveries @op:webhooksIntegrationDeliveryDetails @op:stack @case:success
    Scenario: Every change of a run's state reaches the stack's webhook once, without a policy
      When token "h" sends "POST /api/v1/stacks/infra/webhooks-integrations" with '{"endpoint":"{hook}/run","enabled":true,"secret":"first-signing-secret"}' through A
      Then it answers 201
      And the answer's id names "own"
      And the answer's endpoint is '"{hook}/run"'
      And the answer's enabled is 'true'
      And the answer's retryOnFailure is 'false'
      And the answer's secret is '""'
      And the answer's deleted is 'false'
      Given token "h" sends "POST /api/v1/stacks/infra/webhooks-integrations" with '{"endpoint":"{quiet}","enabled":true}' through B
      And it answers 201
      And the answer's id names "off"
      When token "h" sends "PATCH /api/v1/stacks/infra/webhooks-integrations/{off}" with '{"enabled":false}' through A
      Then it answers 200
      And the answer's enabled is 'false'
      And the answer's endpoint is '"{quiet}"'
      When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      Then it answers 200
      And the answer's id names "run"
      And token "h" eventually reads the run "run" in the state "READY" through B
      When token "h" sends "POST /api/v1/stacks/infra/runs/{run}/cancel" with '{}' through B
      Then it answers 200
      And the receiver "hook" is eventually told once each that the run "run" is "CANCELED,QUEUED,READY"
      And request 1 of the receiver "hook" is a "POST" to "/run" signed with "first-signing-secret"
      And the body of request 1 of the receiver "hook" has stack.id '"infra"'
      And every event of the account has been routed
      And the receiver "quiet" got 0 requests
      When token "h" sends "GET /api/v1/stacks/infra" through B
      Then the answer's integrations.webhooks.0.id is '"{own}"'
      And the answer's integrations.webhooks.0.secret is '""'
      And the answer's integrations.webhooks.1.enabled is 'false'
      And token "h" eventually reads 3 deliveries of the webhook "own" of "infra", newest first with the statuses "200,200,200", through A
      When token "h" sends "GET /api/v1/stacks/infra/webhooks-integrations/{own}/delivery-details?key={delivery}" through B
      Then it answers 200
      And the delivery answered has the request header "X-Infraweave-Event" "run_updated"
      When token "h" sends "PUT /api/v1/stacks/infra/webhooks-integrations/{own}" with '{"endpoint":"{hook}/other","enabled":true,"retryOnFailure":true}' through A
      Then it answers 200
      And the answer's retryOnFailure is 'true'
      When token "h" sends "DELETE /api/v1/stacks/infra/webhooks-integrations/{own}" through B
      Then it answers 200
      And the answer's deleted is 'true'
      When token "h" sends "GET /api/v1/stacks/infra/webhooks-integrations/{own}" through A
      Then it answers a 404 problem "not-found"
      And no answer of the scenario, log line of A or B, audit entry or event holds "first-signing-secret"

    @op:webhooksIntegrationCreate @op:webhooksIntegrationUpdate @op:webhooksIntegrationPatch @op:webhooksIntegrationDelete @op:webhooksIntegration @op:webhooksIntegrationDeliveries @op:webhooksIntegrationDeliveryDetails @case:failure
    Scenario: A stack has an endpoint once and refuses a text that is no URL
      Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Edge","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{top}","workerPool":"{pool}"},"manageState":false}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/stacks/infra/webhooks-integrations" with '{"endpoint":"https://hooks.example.com/a","enabled":true}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/stacks/infra/webhooks-integrations" with '{"endpoint":"https://hooks.example.com/b","enabled":true}' through B
      And it answers 201
      And the answer's id names "second"
      When token "h" sends "POST /api/v1/stacks/infra/webhooks-integrations" with '{"endpoint":"https://hooks.example.com/a","enabled":true}' through B
      Then it answers a 409 problem "already-exists"
      And the problem's detail names "webhook integration with this endpoint already exists for this stack/module"
      When token "h" sends "PATCH /api/v1/stacks/infra/webhooks-integrations/{second}" with '{"endpoint":"https://hooks.example.com/a"}' through A
      Then it answers a 409 problem "already-exists"
      When token "h" sends "POST /api/v1/stacks/edge/webhooks-integrations" with '{"endpoint":"https://hooks.example.com/a","enabled":true}' through A
      Then it answers 201
      When token "h" sends "POST /api/v1/stacks/infra/webhooks-integrations" with '{"endpoint":"not a url","enabled":true}' through A
      Then it answers a 422 problem "validation-failed"
      And the problem refuses the field "/endpoint" saying 'endpoint must be a valid URL (parse "not a url": invalid URI for request)'
      When token "h" sends "PUT /api/v1/stacks/infra/webhooks-integrations/{second}" with '{"endpoint":"","enabled":true}' through A
      Then it answers a 422 problem "validation-failed"
      When token "h" sends "GET /api/v1/stacks/edge/webhooks-integrations/{second}" through A
      Then it answers a 404 problem "not-found"
      When token "h" sends "DELETE /api/v1/stacks/edge/webhooks-integrations/{second}" through B
      Then it answers a 404 problem "not-found"
      When token "h" sends "GET /api/v1/stacks/edge/webhooks-integrations/{second}/deliveries" through A
      Then it answers a 404 problem "not-found"
      When token "h" sends "GET /api/v1/stacks/infra/webhooks-integrations/{second}/delivery-details?key=01KACME0000000000000000009" through A
      Then it answers a 404 problem "not-found"

    @op:stackDelete @op:webhooksIntegrationCreate @case:success
    Scenario: Deleting a stack deletes its webhooks and what waits for them is not sent
      Given the receiver "hook" always answers 503 with the Retry-After "20"
      And token "h" sends "POST /api/v1/stacks/infra/webhooks-integrations" with '{"endpoint":"{hook}","enabled":true,"retryOnFailure":true}' through A
      And it answers 201
      And the answer's id names "own"
      And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
      And it answers 200
      And the answer's id names "run"
      And token "h" eventually reads the run "run" in the state "READY" through B
      And token "h" sends "POST /api/v1/stacks/infra/runs/{run}/cancel" with '{}' through B
      And it answers 200
      And the receiver "hook" is eventually told once each that the run "run" is "CANCELED,QUEUED,READY"
      When token "h" sends "DELETE /api/v1/stacks/infra" through A
      Then it answers 200
      And the 3 deliveries to webhooks are eventually skipped because "The webhook was deleted."
      And no webhook with the ID "own" is kept

    @tofu @op:webhooksIntegrationCreate @op:webhooksIntegrationDeliveries @op:module @case:success
    Scenario: A test run of a module's version calls the module's webhook
      Given token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
      And a Git repository "terraform-aws-vpc" with the files:
        | main.tf                | resource "terraform_data" "this" {}\n                                           |
        | .infraweave/config.yml | test_defaults:\n  terraform_workflow_tool: OPEN_TOFU\ntests:\n  - name: plain\n |
      And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","workerPool":"{pool}"}}' through A
      And it answers 201
      And token "h" sends "POST /api/v1/stacks/terraform-aws-vpc/webhooks-integrations" with '{"endpoint":"{hook}","enabled":true}' through A
      And it answers 201
      And the answer's id names "own"
      When token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.1.0"}' through B
      Then it answers 201
      And the answer's id is kept as the version "tested"
      And token "h" eventually reads the version "tested" of "terraform-aws-vpc" naming 1 run through A
      And the answer's run 1 is kept as "run"
      And the receiver "hook" is eventually told once each that the run "run" is "QUEUED,READY"
      And the body of request 1 of the receiver "hook" has stack.id '"terraform-aws-vpc"'
      When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
      Then the answer's integrations.webhooks.0.id is '"{own}"'
      And token "h" eventually reads 2 deliveries of the webhook "own" of "terraform-aws-vpc", newest first with the statuses "200,200", through B

    @op:webhooksIntegrationCreate @op:webhooksIntegration @op:webhooksIntegrationUpdate @op:webhooksIntegrationPatch @op:webhooksIntegrationDelete @op:webhooksIntegrationDeliveries @op:webhooksIntegrationDeliveryDetails @case:denial
    Scenario: Only an admin changes a stack's webhooks and reads what was sent to them
      Given token "h" sends "POST /api/v1/stacks/infra/webhooks-integrations" with '{"endpoint":"https://hooks.example.com","enabled":true}' through A
      And it answers 201
      And the answer's id names "own"
      And the noRole key is exchanged through A for token "m"
      Then "GET /api/v1/stacks/infra/webhooks-integrations/{own}" through B with token "m" answers a 404 problem "not-found"
      And "GET /api/v1/stacks/infra/webhooks-integrations/{own}/deliveries" through A with token "m" answers a 404 problem "not-found"
      Given token "h" sends "POST /api/v1/api-key-role-bindings" with '{"apiKeyID":"01KACME000000000000000000A","roleID":"space-reader","spaceID":"{top}"}' through A
      And it answers 201
      Then "GET /api/v1/stacks/infra/webhooks-integrations/{own}" through B with token "m" eventually answers 200
      And "POST /api/v1/stacks/infra/webhooks-integrations" through A with token "m" and '{"endpoint":"https://hooks.example.com/b","enabled":true}' answers a 403 problem "forbidden"
      And "PUT /api/v1/stacks/infra/webhooks-integrations/{own}" through B with token "m" and '{"endpoint":"https://hooks.example.com/b","enabled":true}' answers a 403 problem "forbidden"
      And "PATCH /api/v1/stacks/infra/webhooks-integrations/{own}" through A with token "m" and '{"enabled":false}' answers a 403 problem "forbidden"
      And "DELETE /api/v1/stacks/infra/webhooks-integrations/{own}" through B with token "m" answers a 403 problem "forbidden"
      And "GET /api/v1/stacks/infra/webhooks-integrations/{own}/deliveries" through A with token "m" answers a 403 problem "forbidden"
      And "GET /api/v1/stacks/infra/webhooks-integrations/{own}/delivery-details?key=01KACME0000000000000000009" through B with token "m" answers a 403 problem "forbidden"
      When both servers restart with the features "webhooks" switched off
      Then "GET /api/v1/stacks/infra/webhooks-integrations/{own}" through A with token "h" answers a 403 problem "feature-disabled"

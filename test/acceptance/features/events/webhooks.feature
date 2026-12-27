@postgres
Feature: Named webhooks
  An admin of a space creates webhooks in it, each with a signing secret and
  secret headers that no answer, audit entry or log line holds again. A
  webhook's ID is made from its first name and stays when it is renamed. A
  webhook in a space the caller cannot read answers as one that does not
  exist.
  ref: decision 0015 § "HTTP delivery"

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

  @op:namedWebhooksIntegrationCreate @op:namedWebhooksIntegration @op:namedWebhooksIntegrationUpdate @op:namedWebhooksIntegrationPatch @op:namedWebhooksIntegrationDelete @op:namedWebhooksIntegrationSetHeaders @op:namedWebhooksIntegrationDeleteHeaders @op:searchNamedWebhooksIntegrations @op:searchNamedWebhooksIntegrationsSuggestions @case:denial
  Scenario: Only a space's readers see its webhooks and only its admins change them
    Given token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Pager","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' through A
    And it answers 201
    Then "GET /api/v1/named-webhooks-integrations/pager" through B with token "m" answers a 404 problem "not-found"
    And "DELETE /api/v1/named-webhooks-integrations/pager" through A with token "m" answers a 404 problem "not-found"
    And "GET /api/v1/named-webhooks-integrations/pager" through A with token "m" answers a 404 problem "not-found"
    And "GET /api/v1/named-webhooks-integrations/absent" through A with token "m" answers a 404 problem "not-found"
    And the answers for "pager" and "absent" are one problem but for the ID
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
    And "POST /api/v1/named-webhooks-integrations/pager/set-headers" through B with token "m" and '{"entries":[]}' answers a 403 problem "forbidden"
    And "POST /api/v1/named-webhooks-integrations/pager/delete-headers" through A with token "m" and '{"headerKeys":[]}' answers a 403 problem "forbidden"

  @op:namedWebhooksIntegration @case:denial
  Scenario: Without the capability no webhook operation is served
    Given token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"Pager","space":"legacy","endpoint":"https://hooks.example.com","enabled":true,"labels":[]}' through A
    And it answers 201
    When both servers restart with the features "webhooks" switched off
    Then "GET /api/v1/named-webhooks-integrations/pager" through A with token "h" answers a 403 problem "feature-disabled"
    And "POST /api/v1/named-webhooks-integrations/search" through B with token "h" and '{}' answers a 403 problem "feature-disabled"

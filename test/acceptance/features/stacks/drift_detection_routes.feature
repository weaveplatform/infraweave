@postgres
Feature: A stack's drift detection configuration
  A stack holds at most one drift detection configuration: one or more
  five-field cron expressions in an IANA timezone, UTC when none is given,
  and whether a run that finds drift is reconciled and whether detection
  fires whatever the stack's state, both off unless set. A second create
  answers 409, a PUT replaces the configuration and a PATCH merges into
  it, each answering its ETag, and a DELETE answers it marked deleted.
  Each answers the next time it fires, and the stack's view shows it under
  integrations.driftDetection. A stack on the public worker pool takes a
  configuration as any other. Each write is audited, and a stack's delete
  takes its configuration with it. The accountAdmin key is space-admin on the
  account's top space; the noRole key holds only the bindings a scenario
  gives it. Stack infra lives in legacy and selects the public pool.

  Background:
    Given two infraweave servers, A and B, on one database, with an operator key and the settings '{"worker":{"public_pool":{"enabled":true}}}'
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A

  @op:stackIntegrationDriftDetectionCreate @op:stackIntegrationDriftDetectionUpdate @op:stackIntegrationDriftDetectionPatch @op:stackIntegrationDriftDetectionDelete @op:stack @op:stackDelete @case:success
  Scenario: An admin creates, replaces, patches and deletes a stack's drift detection configuration
    When token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["*/5 * * * *"]}' through A
    Then it answers 200
    And the answer's schedule is '["*/5 * * * *"]'
    And the answer's timezone is '"UTC"'
    And the answer's reconcile is 'false'
    And the answer's ignoreState is 'false'
    And the answer's deleted is 'false'
    And the answer's nextSchedule is the first time after now of '*/5 * * * *' in "UTC"
    And the accountAdmin account's audit trail holds "drift_detection_integration.create"
    When token "h" sends "GET /api/v1/stacks/infra" through B
    Then it answers 200
    And the answer's drift detection, its nextSchedule aside, is '{"schedule":["*/5 * * * *"],"timezone":"UTC","reconcile":false,"ignoreState":false,"deleted":false}'
    When token "h" sends "PUT /api/v1/stacks/infra/drift-detection" with '{"schedule":["0 2 * * *","30 4 * * 1"],"timezone":"Europe/London","reconcile":true}' through B
    Then it answers 200
    And the answer's ETag is kept as "second"
    And the answer's schedule is '["0 2 * * *","30 4 * * 1"]'
    And the answer's timezone is '"Europe/London"'
    And the answer's reconcile is 'true'
    When token "h" sends "PATCH /api/v1/stacks/infra/drift-detection" with '{"ignoreState":true}' if matching the ETag "second" through A
    Then it answers 200
    And the answer's ignoreState is 'true'
    And the answer's reconcile is 'true'
    And the answer's timezone is '"Europe/London"'
    When token "h" sends "DELETE /api/v1/stacks/infra/drift-detection" through B
    Then it answers 200
    And the answer's deleted is 'true'
    And the answer leaves out "nextSchedule"
    And the accountAdmin account's audit trail holds "drift_detection_integration.delete"
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then it answers 200
    And the answer leaves out "driftDetection"
    When token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 0 * * *"]}' through A
    Then it answers 200
    When token "h" sends "DELETE /api/v1/stacks/infra" through B
    Then it answers 200
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    When token "h" sends "DELETE /api/v1/stacks/infra/drift-detection" through B
    Then it answers a 404 problem "not-found"

  @op:stackIntegrationDriftDetectionCreate @op:stackIntegrationDriftDetectionUpdate @op:stackIntegrationDriftDetectionPatch @op:stackIntegrationDriftDetectionDelete @case:denial
  Scenario: A space reader changes no drift detection configuration, and a caller who cannot read the stack finds none
    Given token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 2 * * *"]}' through A
    When token "m" sends "DELETE /api/v1/stacks/infra/drift-detection" through B
    Then it answers a 404 problem "not-found"
    Given the noRole key is space-reader on the space "legacy"
    When token "m" sends "POST /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 2 * * *"]}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"DRIFT_DETECTION_INTEGRATION_CREATE"'
    When token "m" sends "PUT /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 3 * * *"]}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"DRIFT_DETECTION_INTEGRATION_UPDATE"'
    When token "m" sends "PATCH /api/v1/stacks/infra/drift-detection" with '{"reconcile":true}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"DRIFT_DETECTION_INTEGRATION_UPDATE"'
    When token "m" sends "DELETE /api/v1/stacks/infra/drift-detection" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"DRIFT_DETECTION_INTEGRATION_DELETE"'
    Given the noRole key is drift-detection-manager on the space "legacy"
    When token "m" sends "PUT /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 3 * * *"]}' through B
    Then it answers 200

  @op:stackIntegrationDriftDetectionCreate @op:stackIntegrationDriftDetectionUpdate @op:stackIntegrationDriftDetectionPatch @op:stackIntegrationDriftDetectionDelete @case:failure
  Scenario: A second configuration, a refused input, a stale If-Match and an absent configuration are refused
    When token "h" sends "PUT /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 2 * * *"]}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "PATCH /api/v1/stacks/infra/drift-detection" with '{"reconcile":true}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":[]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/schedule" as "required"
    When token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 2 * *"]}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/schedule/0" as "format"
    When token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 2 * * *"],"timezone":"Mars/Olympus"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/timezone" as "format"
    When token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 2 * * *"]}' through A
    Then it answers 200
    When token "h" sends "POST /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 3 * * *"]}' through B
    Then it answers a 409 problem "already-exists"
    When token "h" sends "PUT /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 4 * * *"]}' through A
    Then it answers 200
    And the answer's ETag is kept as "second"
    When token "h" sends "PATCH /api/v1/stacks/infra/drift-detection" with '{"reconcile":true}' through B
    Then it answers 200
    When token "h" sends "PUT /api/v1/stacks/infra/drift-detection" with '{"reconcile":false,"schedule":["0 5 * * *"]}' if matching the ETag "second" through A
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "PATCH /api/v1/stacks/infra/drift-detection" with '{"reconcile":false}' if matching the ETag "second" through B
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "DELETE /api/v1/stacks/infra/drift-detection" if matching the ETag "second" through A
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "DELETE /api/v1/stacks/nope/drift-detection" through B
    Then it answers a 404 problem "not-found"

  @op:stackIntegrationDriftDetectionCreate @case:denial
  Scenario: An organization whose tier lacks drift detection is refused the configuration
    When token "op" gives the accountAdmin organization the tier "Starter" through B
    And token "op" turns billing on through A
    Then "POST /api/v1/stacks/infra/drift-detection" through A with token "h" eventually answers a 403 problem "feature-not-in-tier"
    And "POST /api/v1/stacks/infra/drift-detection" through B with token "h" eventually answers a 403 problem "feature-not-in-tier"

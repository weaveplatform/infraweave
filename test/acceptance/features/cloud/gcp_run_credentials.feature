@run-credentials @postgres @objectstore @vcs @docker @tofu
Feature: Runs receive an access token of their stack's Google Cloud service account
  A stack's Google Cloud integration is a service account the
  installation creates for that stack alone in its own Google Cloud
  project, cloud.gcp.project: account ID iw- and the stack's ULID in
  lower case, display name the stack's slug, and description
  infraweave-<account>-<ULID>. Its email is shown so the customer can
  grant it roles in their own projects. At each phase's handover the
  server mints a one-hour access token for the account with the
  integration's scopes, as the installation's own identity, and hands it
  to the run as GOOGLE_OAUTH_ACCESS_TOKEN, on the read and the write side
  alike; the run's log masks it, and no log, artifact, saved workspace,
  answer, server log or database row holds it. Creating the integration
  again keeps the account and replaces the scopes; deleting the
  integration, or its stack, deletes the account. Google Cloud refusing
  the token fails the run in preparation, naming the integration. Without
  cloud.gcp.project the installation answers the integration as
  unsupported. Each hook prints the SHA-256 of the token, which the
  scenario compares with the tokens the fake Google Cloud issued. The
  servers run on Google Cloud as the service account
  100000000000000000001, whose metadata server issues the installation's
  own token; the project is infraweave-acceptance. The accountAdmin key
  is space-admin on the account's top space; stacks live in legacy, keep
  their state in infraweave and run on the pool, whose launcher is real.
  ref: decision 0006
  ref: decision 0021
  ref: report 12 section 5

  Background:
    Given the servers run on Google Cloud as the service account "100000000000000000001"
    And the release indexes serve the recorded fixtures
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Git repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"

  @op:stackIntegrationGcpCreate @op:stack @case:success
  Scenario: A stack's Google Cloud integration creates a dedicated service account and shows its email
    Given the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    When token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/compute","https://www.googleapis.com/auth/devstorage.read_write"]}' through B
    Then it answers 200
    And the answer's serviceAccountEmail is the service account Google Cloud created for the stack "infra" of the account "acme", kept as "sa"
    And the answer's serviceAccountEmail is "sa" and its tokenScopes are "https://www.googleapis.com/auth/compute, https://www.googleapis.com/auth/devstorage.read_write"
    And Google Cloud holds 1 service account
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then the answer's Google Cloud integration is "sa" with the token scopes "https://www.googleapis.com/auth/compute, https://www.googleapis.com/auth/devstorage.read_write"
    And the answer's runtimeConfig lists the computed write-only variables "GOOGLE_OAUTH_ACCESS_TOKEN"
    When token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["compute"]}' through A
    Then it answers a 422 problem "validation-failed"
    When token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":[]}' through B
    Then it answers a 400 problem "invalid-request"
    And Google Cloud created 1 service account in all

  @op:stackIntegrationGcpCreate @op:runTrigger @op:runConfirm @op:runLogs @case:success
  Scenario: A run receives an access token for its stack's service account with the scopes the integration names
    Given the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"gcp: $(d \"$GOOGLE_OAUTH_ACCESS_TOKEN\")\"","echo \"token: $GOOGLE_OAUTH_ACCESS_TOKEN\""],"afterApply":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"gcp: $(d \"$GOOGLE_OAUTH_ACCESS_TOKEN\")\""]},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/cloud-platform"]}' through A
    And the answer's serviceAccountEmail is the service account Google Cloud created for the stack "infra" of the account "acme", kept as "sa"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And Google Cloud issued the service account "sa" 2 tokens with the scopes "https://www.googleapis.com/auth/cloud-platform" for 3600 seconds, whose digests are kept as "planned, applied"
    And token "h" reads the run "run"'s PLANNING log through A, which holds "{planned}\ntoken: *****" and not "{applied}"
    And token "h" reads the run "run"'s APPLYING log through B, which holds "{applied}" and not "{planned}"
    And no token Google Cloud issued is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket

  @op:stackIntegrationGcpCreate @op:runTrigger @op:runLogs @case:success
  Scenario: Creating the integration again keeps the service account and replaces the scopes
    Given the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"gcp: $(d \"$GOOGLE_OAUTH_ACCESS_TOKEN\")\""]},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/compute"]}' through A
    And the answer's serviceAccountEmail is the service account Google Cloud created for the stack "infra" of the account "acme", kept as "sa"
    When token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/cloud-platform.read-only"]}' through B
    Then it answers 200
    And the answer's serviceAccountEmail is "sa" and its tokenScopes are "https://www.googleapis.com/auth/cloud-platform.read-only"
    And Google Cloud holds 1 service account
    And Google Cloud created 1 service account in all
    When token "h" sends "POST /api/v1/stacks/infra/proposed-runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "proposed"
    Then token "h" eventually reads the run "proposed" in the state "FINISHED" through B
    And Google Cloud issued the service account "sa" 1 token with the scopes "https://www.googleapis.com/auth/cloud-platform.read-only" for 3600 seconds, whose digests are kept as "proposal"
    And token "h" reads the run "proposed"'s PLANNING log through A, which holds "{proposal}" and not "token:"

  @op:stackIntegrationGcpCreate @op:stackIntegrationGcpDelete @op:runTrigger @op:runLogs @case:success
  Scenario: Deleting the integration deletes the service account, and the next run receives no token
    Given the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["echo \"gcp variables: $(env | grep -c ^GOOGLE_OAUTH_ACCESS_TOKEN=)\""]},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/compute"]}' through A
    And the answer's serviceAccountEmail is the service account Google Cloud created for the stack "infra" of the account "acme", kept as "sa"
    When token "h" sends "DELETE /api/v1/stacks/infra/gcp-service-account" through B
    Then it answers 200
    And the answer's serviceAccountEmail is "none" and its tokenScopes are ""
    And Google Cloud holds 0 service accounts
    When token "h" sends "DELETE /api/v1/stacks/infra/gcp-service-account" through A
    Then it answers 200
    And the answer's serviceAccountEmail is "none" and its tokenScopes are ""
    When token "h" sends "POST /api/v1/stacks/infra/proposed-runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "proposed"
    Then token "h" eventually reads the run "proposed" in the state "FINISHED" through B
    And token "h" reads the run "proposed"'s PLANNING log through A, which holds "gcp variables: 0" and not "gcp variables: 1"
    And Google Cloud issued the service account "sa" no token after the 0 it issued

  @op:stackIntegrationGcpCreate @op:runTrigger @op:run @case:failure
  Scenario: Google Cloud refusing the token fails the run in preparation, naming the integration
    Given the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/compute"]}' through A
    And the answer's serviceAccountEmail is the service account Google Cloud created for the stack "infra" of the account "acme", kept as "sa"
    And Google Cloud refuses the next call with PERMISSION_DENIED
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "refused"
    Then token "h" eventually reads the run "refused" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, FAILED"
    And the answer's last state transition's note contains 'Google Cloud integration of stack infra could not mint a token for {sa}: Google Cloud answered 403 PERMISSION_DENIED: '
    And Google Cloud issued the service account "sa" no token after the 0 it issued

  @op:stackIntegrationGcpCreate @case:success
  Scenario: Creating the integration waits until Google Cloud lets its service account be read
    Given the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And Google Cloud answers the first 2 reads of each service account it creates as if it were unknown
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    When token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/compute"]}' through B
    Then it answers 200
    And the answer's serviceAccountEmail is the service account Google Cloud created for the stack "infra" of the account "acme", kept as "sa"
    And Google Cloud answered the last read of the service account "sa" after refusing 2

  @op:stackIntegrationGcpCreate @op:stackIntegrationGcpDelete @case:failure
  Scenario: A member without the stack's write access cannot create or delete the integration
    Given the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/compute"]}' through B
    And the answer's serviceAccountEmail is the service account Google Cloud created for the stack "infra" of the account "acme", kept as "sa"
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/cloud-platform"]}' through A
    Then it answers a 403 problem "forbidden"
    When token "m" sends "DELETE /api/v1/stacks/infra/gcp-service-account" through B
    Then it answers a 403 problem "forbidden"
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then the answer's Google Cloud integration is "sa" with the token scopes "https://www.googleapis.com/auth/compute"
    And Google Cloud holds 1 service account

  @op:stackIntegrationGcpCreate @op:stackIntegrationGcpDelete @case:failure
  Scenario: An installation with no Google Cloud project answers the integration as unsupported
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    When token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/compute"]}' through B
    Then it answers a 403 problem "installation-unsupported"
    And the problem's detail names "The installation has no Google Cloud project to create stacks' service accounts in."
    When token "h" sends "DELETE /api/v1/stacks/infra/gcp-service-account" through A
    Then it answers a 403 problem "installation-unsupported"

  @op:stackIntegrationGcpCreate @op:stackDelete @case:success
  Scenario: Deleting a stack deletes its service account
    Given the installation creates stacks' Google Cloud service accounts in the project "infraweave-acceptance" as the servers' service account
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    And token "h" sends "PUT /api/v1/stacks/infra/gcp-service-account" with '{"tokenScopes":["https://www.googleapis.com/auth/compute"]}' through B
    And the answer's serviceAccountEmail is the service account Google Cloud created for the stack "infra" of the account "acme", kept as "sa"
    And Google Cloud holds 1 service account
    When token "h" sends "DELETE /api/v1/stacks/infra" through A
    Then it answers 200
    And Google Cloud holds 0 service accounts

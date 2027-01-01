@postgres
Feature: Outgoing dependencies
  Every call a server makes to another system is counted by the system's name
  from a fixed list and by how the call ended, and timed by the name. A call
  that a guard stops, or that nobody answers, is unreachable. No label holds
  an address, an account or anything a customer chose.
  ref: decision 0017 § "Outgoing dependencies"

  @objectstore @vcs @notification-policies
  Scenario: A webhook's calls count by how each ended, as do the source, the store and the release index
    Given the release indexes serve the recorded fixtures
    And a running infraweave server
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
    And a webhook receiver "fine"
    And the receiver "fine" answers 200
    And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"fine","space":"legacy","endpoint":"{fine}","enabled":true,"labels":[]}' through A
    And it answers 201
    And a webhook receiver "locked"
    And the receiver "locked" answers 401
    And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"locked","space":"legacy","endpoint":"{locked}","enabled":true,"labels":[]}' through A
    And it answers 201
    And a webhook receiver "busy"
    And the receiver "busy" answers 429
    And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"busy","space":"legacy","endpoint":"{busy}","enabled":true,"labels":[]}' through A
    And it answers 201
    And a webhook receiver "gone"
    And the receiver "gone" answers 404
    And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"gone","space":"legacy","endpoint":"{gone}","enabled":true,"labels":[]}' through A
    And it answers 201
    And a webhook receiver "broken"
    And the receiver "broken" answers 503
    And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"broken","space":"legacy","endpoint":"{broken}","enabled":true,"labels":[]}' through A
    And it answers 201
    And a webhook receiver "inside" on the loopback address
    And token "h" sends "POST /api/v1/named-webhooks-integrations" with '{"name":"inside","space":"legacy","endpoint":"{inside}","enabled":true,"labels":[]}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/policies" with '{"name":"Caller","type":"NOTIFICATION","space":"legacy","body":"package infraweave\nwebhook contains {\"endpoint_id\": hook.id} if {\n  input.run_updated.state == \"READY\"\n  some hook in input.webhook_endpoints\n}\n"}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}","runType":"TRACKED"}' through A
    Then it answers 200
    And a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="webhook",outcome="ok"}' at 1
    And a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="webhook",outcome="unauthorized"}' at 1
    And a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="webhook",outcome="throttled"}' at 1
    And a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="webhook",outcome="client_error"}' at 1
    And a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="webhook",outcome="server_error"}' at 1
    And a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="webhook",outcome="unreachable"}' at 1
    And the receiver "inside" got 0 requests
    And a scrape of the server eventually shows 'infraweave_dependency_duration_seconds{dependency="webhook"}' at 6
    And a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="vcs.git",outcome="ok"}'
    And a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="vendor.index",outcome="ok"}'
    And a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="objectstore",outcome="ok"}'
    And no label of the scrape but worker_pool_id holds an ID

  @github
  Scenario: GitHub's answers count as its own
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a GitHub App "ent" installed on the organization "acme"
    When token "h" sends "POST /api/v1/github-enterprise-integrations" with '{"apiHost":"{githubHost}","appID":"{entID}","privateKey":"{entKey}","customInput":{"name":"Enterprise","spaceID":"legacy"}}' through A
    Then it answers 201
    And a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="vcs.github",outcome="ok"}'

  Scenario: A role that AWS refuses counts as unauthorized
    Given the servers hold AWS credentials of the account "111111111111"
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"Infra","repository":"infra","branch":"main","space":"legacy"},"manageState":false}' through A
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Deploy","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":false,"labels":[]}' through A
    And the answer's id names "deploy"
    When token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{deploy}" with '{"read":true,"write":false}' through A
    Then a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="cloud.aws",outcome="unauthorized"}'

  Scenario: Slack's answers count as its own
    Given Slack and two infraweave servers, A and B, with an app of the installation's
    And the accountAdmin key is exchanged through A for token "h"
    When token "h" connects the Slack workspace "T0ONE" with the app "installation" through A
    Then a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="slack",outcome="ok"}'

  @identity @oidc
  Scenario: A sign-in counts the calls to the identity provider
    Given two infraweave servers, A and B, on one database, trusting the scenario's OIDC issuers
    And the accountAdmin organization has the OIDC provider "okta" at the in-process issuer, enabled with the admin login "root"
    And the provider "okta" signs in "nora" next with the claims '{"preferred_username":"nora","email":"nora@example.com","email_verified":true,"groups":["ops"]}'
    When the browser signs in through the provider "okta" at A
    Then a scrape of the server eventually shows 'infraweave_dependency_requests_total{dependency="oidc",outcome="ok"}'

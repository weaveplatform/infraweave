@run-credentials @postgres @objectstore @vcs @docker @tofu
Feature: A worker assumes its runs' AWS roles itself
  An AWS integration that generates credentials in the worker hands the
  run no credentials from the server: the launcher assumes the role
  before the phase starts and hands the run AWS_ACCESS_KEY_ID,
  AWS_SECRET_ACCESS_KEY, AWS_SECURITY_TOKEN and AWS_SESSION_TOKEN, which
  the run's log masks. With WORKER_CREDENTIALS, the default, the launcher
  calls AssumeRole with its own AWS identity and the integration's
  external ID, its custom one or the one the server generates for the
  side; with RUN_TOKEN it calls AssumeRoleWithWebIdentity, unsigned, with
  the run's OIDC federation token, and sends no external ID or session
  tags. Either way the session name is the run's and the duration the
  integration's, which may exceed an hour. A role that refuses the
  launcher fails the run in preparation, naming the integration and the
  trust relationship. No credential the launcher receives reaches an
  answer, a server's log, the database or the scenario's bucket. The
  fake AWS STS knows the servers' credentials, of account 111111111111,
  and the launchers', of the identity
  arn:aws:iam::333333333333:role/launcher; the launcher reaches it
  through AWS_ENDPOINT_URL_STS. Each hook prints the SHA-256 of the four
  variables, which the scenario compares with the credentials the fake
  issued. The accountAdmin key is space-admin on the account's top space; stacks
  live in legacy, keep their state in infraweave and run on the pool,
  whose launcher is real.
  ref: decision 0006
  ref: decision 0008

  Background:
    Given the servers hold AWS credentials of the account "111111111111"
    And the launchers hold AWS credentials of the identity "arn:aws:iam::333333333333:role/launcher"
    And the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Gitea repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A

  @op:awsIntegrationCreate @op:awsIntegrationAttach @op:runTrigger @op:runConfirm @op:runLogs @case:success
  Scenario: A tracked run plans and applies with roles the launcher assumes with its own AWS identity, for two hours
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"aws: $(d \"$AWS_ACCESS_KEY_ID\") $(d \"$AWS_SECRET_ACCESS_KEY\") $(d \"$AWS_SECURITY_TOKEN\") $(d \"$AWS_SESSION_TOKEN\")\"","echo \"secret: $AWS_SECRET_ACCESS_KEY\""],"afterApply":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"aws: $(d \"$AWS_ACCESS_KEY_ID\") $(d \"$AWS_SECRET_ACCESS_KEY\") $(d \"$AWS_SECURITY_TOKEN\") $(d \"$AWS_SESSION_TOKEN\")\""]},"manageState":true}' through B
    When token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Deploy","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":true,"durationSeconds":7200,"tagAssumeRole":true,"labels":[]}' through A
    Then it answers 201
    And the answer's workerAssumeWith is '"WORKER_CREDENTIALS"'
    And the answer's id names "deploy"
    And the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the launchers' identity with the external ID "acme@{deploy}@infra@*" for up to 2 hours
    And token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{deploy}" with '{"read":true,"write":true}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    And token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And AWS STS issued the run "run" credentials with the external IDs "acme@{deploy}@infra@read, acme@{deploy}@infra@write" alone
    And the launchers' identity made each assumption that issued the run "run" credentials
    And AWS STS issued the run "run" credentials of the role "arn:aws:iam::222222222222:role/deploy" with the external ID "acme@{deploy}@infra@read", the session name "{run}@infra@acme", 7200 seconds and the session tags "run={run},space=legacy,stack=infra"
    And AWS STS issued the run "run" credentials of the role "arn:aws:iam::222222222222:role/deploy" with the external ID "acme@{deploy}@infra@write", the session name "{run}@infra@acme", 7200 seconds and the session tags "run={run},space=legacy,stack=infra"
    And the digests of the credentials AWS STS issued the run "run" with the external ID "acme@{deploy}@infra@read" are kept as "read"
    And the digests of the credentials AWS STS issued the run "run" with the external ID "acme@{deploy}@infra@write" are kept as "write"
    And token "h" reads the run "run"'s PLANNING log through A, which holds "{read}\nsecret: *****" and not "{write}"
    And token "h" reads the run "run"'s APPLYING log through B, which holds "{write}" and not "{read}"
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Other","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"aws: $(d \"$AWS_ACCESS_KEY_ID\") $(d \"$AWS_SECRET_ACCESS_KEY\") $(d \"$AWS_SECURITY_TOKEN\") $(d \"$AWS_SESSION_TOKEN\")\""]},"manageState":true}' through A
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Custom","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/custom","generateCredentialsInWorker":true,"externalID":"ours","labels":[]}' through B
    And the answer's id names "custom"
    And the AWS role "arn:aws:iam::222222222222:role/custom" trusts the launchers' identity with the external ID "ours" for up to 1 hours
    And token "h" sends "PUT /api/v1/stacks/other/aws-integrations/{custom}" with '{"read":true,"write":false}' through A
    When token "h" sends "POST /api/v1/stacks/other/proposed-runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "proposed"
    Then token "h" eventually reads the run "proposed" in the state "FINISHED" through A
    And AWS STS issued the run "proposed" credentials with the external IDs "ours" alone
    And the launchers' identity made each assumption that issued the run "proposed" credentials
    And AWS STS issued the run "proposed" credentials of the role "arn:aws:iam::222222222222:role/custom" with the external ID "ours", the session name "{proposed}@other@acme", 3600 seconds and the session tags ""
    And the digests of the credentials AWS STS issued the run "proposed" with the external ID "ours" are kept as "custom"
    And token "h" reads the run "proposed"'s PLANNING log through B, which holds "{custom}" and not "{read}"
    And no credential AWS STS issued is in an answer, a server's log, the database or any of at least 3 objects of the scenario's bucket

  @op:awsIntegrationCreate @op:awsIntegrationAttach @op:runTrigger @op:runLogs @case:success
  Scenario: A proposed run plans with a role the launcher assumes with the run's federation token
    Given the cloud token services verify federation tokens against the issuer through B
    And AWS IAM holds the OIDC provider of the fixture "aws/oidc-provider.json" in the account "111111111111"
    And the AWS role "arn:aws:iam::111111111111:role/web" trusts web identities as the fixture "aws/trust-stack.json" says
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"afterPlan":["d() { printf %s \"$1\" | sha256sum | cut -c1-64; }; echo \"aws: $(d \"$AWS_ACCESS_KEY_ID\") $(d \"$AWS_SECRET_ACCESS_KEY\") $(d \"$AWS_SECURITY_TOKEN\") $(d \"$AWS_SESSION_TOKEN\")\""]},"manageState":true}' through B
    When token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Web","space":"legacy","roleArn":"arn:aws:iam::111111111111:role/web","generateCredentialsInWorker":true,"workerAssumeWith":"RUN_TOKEN","tagAssumeRole":true,"labels":[]}' through A
    Then it answers 201
    And the answer's workerAssumeWith is '"RUN_TOKEN"'
    And the answer's id names "web"
    And token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{web}" with '{"read":true,"write":true}' through B
    When token "h" sends "POST /api/v1/stacks/infra/proposed-runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And AWS STS issued the run "run" credentials of the role "arn:aws:iam::111111111111:role/web" for its verified federation token with the subject "space:legacy:stack:infra:run_type:PROPOSED:scope:read", unsigned, with the session name "{run}@infra@acme" and 3600 seconds
    And the digests of the credentials AWS STS issued the run "run" for its federation token are kept as "web"
    And token "h" reads the run "run"'s PLANNING log through A, which holds "{web}" and not "Error"
    And no credential AWS STS issued is in an answer, a server's log, the database or any of at least 2 objects of the scenario's bucket

  @op:awsIntegrationCreate @op:awsIntegrationAttach @op:runTrigger @op:run @case:failure
  Scenario: A role that does not trust the launcher, or a run token it does not trust, fails the run in preparation with the trust relationship, and a run token refuses a custom external ID
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Deploy","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":true,"labels":[]}' through A
    And the answer's id names "deploy"
    And the AWS role "arn:aws:iam::222222222222:role/deploy" trusts the launchers' identity with the external ID "someone-else" for up to 1 hours
    And token "h" sends "PUT /api/v1/stacks/infra/aws-integrations/{deploy}" with '{"read":true,"write":true}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "refused"
    Then token "h" eventually reads the run "refused" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, FAILED"
    And the answer's last state transition's note contains 'AWS integration Deploy could not assume role arn:aws:iam::222222222222:role/deploy: AccessDenied: you need to configure trust relationship'
    And AWS STS issued the run "refused" credentials with the external IDs "" alone
    Given token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Other","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":true}' through A
    And token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Web","space":"legacy","roleArn":"arn:aws:iam::111111111111:role/web","generateCredentialsInWorker":true,"workerAssumeWith":"RUN_TOKEN","labels":[]}' through B
    And the answer's id names "web"
    And token "h" sends "PUT /api/v1/stacks/other/aws-integrations/{web}" with '{"read":true,"write":true}' through A
    When token "h" sends "POST /api/v1/stacks/other/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "untrusted"
    Then token "h" eventually reads the run "untrusted" in the state "FAILED" through A
    And the answer's last state transition's note contains 'AWS integration Web could not assume role arn:aws:iam::111111111111:role/web: AWS STS failed: InvalidIdentityToken.'
    When token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Mixed","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":true,"workerAssumeWith":"RUN_TOKEN","externalID":"ours","labels":[]}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/externalID" as "rule"
    When token "h" sends "POST /api/v1/aws-integrations" with '{"name":"Server","space":"legacy","roleArn":"arn:aws:iam::222222222222:role/deploy","generateCredentialsInWorker":false,"workerAssumeWith":"RUN_TOKEN","labels":[]}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/workerAssumeWith" as "rule"

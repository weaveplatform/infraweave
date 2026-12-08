@run-credentials @postgres @objectstore @vcs @docker @tofu @oidc
Feature: Runs reach AWS, Google Cloud and Azure through their OIDC federation token
  A run reaches a cloud through its OIDC federation token alone, with no
  integration in infraweave: a context mounts the cloud's own client
  configuration, and the stack's hook exchanges the token at the cloud's
  token service as the cloud's SDK does. AWS STS's
  AssumeRoleWithWebIdentity takes the role AWS_ROLE_ARN names and the
  token AWS_WEB_IDENTITY_TOKEN_FILE holds; Google's Security Token
  Service and IAM Credentials take the external account credential
  configuration GOOGLE_APPLICATION_CREDENTIALS names, whose
  credential_source is the token's file; Entra ID's token endpoint takes
  the token ARM_OIDC_TOKEN_FILE_PATH holds as the client assertion of
  ARM_CLIENT_ID, with ARM_USE_OIDC. Each token service verifies the token
  against the discovery document and JWKS the servers serve before it
  matches it: AWS against the OIDC provider's client IDs and the role's
  StringEquals and StringLike conditions on the subject and audience,
  whose * spans the subject's segments in order, and, for a stack
  labelled feature:aws_oidc_session_tagging, the principal tags its token
  sets, which a role allowing sts:TagSession matches as
  aws:RequestTag/<key>; Google Cloud against the
  workload identity provider's allowed audiences, its attribute mapping,
  which refuses a google.subject over 127 bytes, and its attribute
  condition; Entra against a federated credential's issuer, exact subject
  and audience, so a stack needs one credential per run type and scope.
  A refused exchange fails the run in initialization, and its log holds
  the token service's refusal but not the token. Each relying party's
  configuration is a fixture of test/fixtures/federation. The hooks print
  the token with its dots replaced by commas, which the masker does not
  match, so the scenario reads it. The token services' AWS account is
  111111111111, Google's project 123456789012 and Entra's tenant
  11111111-2222-3333-4444-555555555555. The accountAdmin key is space-admin on
  the account's top space; the repository's configuration has a
  terraform_data resource alone, so no provider is downloaded. The pool
  lives in the top space, and legacy and the spaces the scenarios create
  inherit from their parents, so every stack runs on it.
  ref: decision 0006
  ref: decision 0021
  ref: report 12 section 7

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database, with an operator key
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And the cloud token services verify federation tokens against the issuer through B
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Gitea repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "PUT /api/v1/spaces/legacy" with '{"name":"legacy","description":"","inheritEntities":true,"parentSpace":"acme"}' through B
    And it answers 200
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"acme","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Elsewhere","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "elsewhere"

  @case:success
  Scenario: A stack's run assumes an AWS role whose trust names the stack, after STS verified its token
    Given AWS IAM holds the OIDC provider of the fixture "aws/oidc-provider.json" in the account "111111111111"
    And the AWS role "arn:aws:iam::111111111111:role/deploy" trusts web identities as the fixture "aws/trust-stack.json" says
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/aws-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "AWS" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "aws/aws-exchange.sh" and setting:
      | AWS_ROLE_ARN                | arn:aws:iam::111111111111:role/deploy |
      | AWS_WEB_IDENTITY_TOKEN_FILE | /mnt/workspace/infraweave.oidc        |
      | AWS_ROLE_SESSION_NAME       | infraweave                            |
      | AWS_ENDPOINT_URL_STS        | {aws.sts}                             |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "aws: assumed arn:aws:sts::111111111111:assumed-role/deploy/infraweave" and not "refused"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "token"
    And the AWS token service exchanged the run "run"'s verified federation token with the subject "space:legacy:stack:infra:run_type:PROPOSED:scope:read"

  @op:accountSetOIDCSubjectTemplate @case:success
  Scenario: With a spacePath subject template, an AWS role's StringLike on the path admits a space created below it after the role
    Given AWS IAM holds the OIDC provider of the fixture "aws/oidc-provider.json" in the account "111111111111"
    And the AWS role "arn:aws:iam::111111111111:role/deploy" trusts web identities as the fixture "aws/trust-space-path.json" says
    And "POST /api/v1/account/set-oidc-subject-template" through A with token "h" and '{"template":"{spacePath}"}' answers '"{spacePath}"'
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"legacy"}' through B
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/aws-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "AWS" in the space "{team}", attached to the stack "infra", through A, mounting the fixtures "aws/aws-exchange.sh" and setting:
      | AWS_ROLE_ARN                | arn:aws:iam::111111111111:role/deploy |
      | AWS_WEB_IDENTITY_TOKEN_FILE | /mnt/workspace/infraweave.oidc        |
      | AWS_ROLE_SESSION_NAME       | infraweave                            |
      | AWS_ENDPOINT_URL_STS        | {aws.sts}                             |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "aws: assumed arn:aws:sts::111111111111:assumed-role/deploy/infraweave" and not "refused"
    And the AWS token service exchanged the run "run"'s verified federation token with the subject "/acme/legacy/{team}"

  @case:failure
  Scenario Outline: AWS STS refuses <refusal>, and the run fails without the token in its log
    Given AWS IAM holds the OIDC provider of the fixture "aws/<provider>" in the account "111111111111"
    And the AWS role "arn:aws:iam::111111111111:role/deploy" trusts web identities as the fixture "aws/<trust>" says
    And the cloud token services' clocks run "<ahead>" ahead
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"<space>","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/aws-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "AWS" in the space "<space>", attached to the stack "infra", through A, mounting the fixtures "aws/aws-exchange.sh" and setting:
      | AWS_ROLE_ARN                | arn:aws:iam::111111111111:role/deploy |
      | AWS_WEB_IDENTITY_TOKEN_FILE | /mnt/workspace/infraweave.oidc        |
      | AWS_ROLE_SESSION_NAME       | infraweave                            |
      | AWS_ENDPOINT_URL_STS        | {aws.sts}                             |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, FAILED"
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "aws: refused" and not "aws: assumed"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "token"
    And the AWS token service refused the run "run"'s federation token, answering "<answer>"

    Examples:
      | refusal                                     | provider                         | trust            | ahead | space       | answer                                    |
      | a stack in another space                    | oidc-provider.json               | trust-stack.json | 0s    | {elsewhere} | AccessDenied                              |
      | another account's token                     | oidc-provider-other-account.json | trust-stack.json | 0s    | legacy      | InvalidIdentityToken: Incorrect token audience |
      | an expired token                            | oidc-provider.json               | trust-stack.json | 2h    | legacy      | ExpiredTokenException                     |
      | a read token the role's condition excludes | oidc-provider.json               | trust-write.json | 0s    | legacy      | AccessDenied                              |

  @case:success
  Scenario: A stack labelled for AWS session tags assumes a role whose trust conditions on aws:RequestTag/callerId, and STS maps the token's tags to principal tags
    Given AWS IAM holds the OIDC provider of the fixture "aws/oidc-provider.json" in the account "111111111111"
    And the AWS role "arn:aws:iam::111111111111:role/deploy" trusts web identities as the fixture "aws/trust-session-tags.json" says
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","labels":["feature:aws_oidc_session_tagging"],"vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/aws-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "AWS" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "aws/aws-exchange.sh" and setting:
      | AWS_ROLE_ARN                | arn:aws:iam::111111111111:role/deploy |
      | AWS_WEB_IDENTITY_TOKEN_FILE | /mnt/workspace/infraweave.oidc        |
      | AWS_ROLE_SESSION_NAME       | infraweave                            |
      | AWS_ENDPOINT_URL_STS        | {aws.sts}                             |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "aws: assumed arn:aws:sts::111111111111:assumed-role/deploy/infraweave" and not "refused"
    And the AWS token service exchanged the run "run"'s verified federation token with the subject "space:legacy:stack:infra:run_type:PROPOSED:scope:read"
    And the AWS token service read the session tags "callerId=infra, callerType=stack, runId={run}, runType=PROPOSED, scope=read, spaceId=legacy", passing on "spaceId, callerId", in the run "run"'s tokens

  @case:failure
  Scenario Outline: A role whose trust conditions on aws:RequestTag/callerId refuses <refusal>
    Given AWS IAM holds the OIDC provider of the fixture "aws/oidc-provider.json" in the account "111111111111"
    And the AWS role "arn:aws:iam::111111111111:role/deploy" trusts web identities as the fixture "aws/trust-session-tags.json" says
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"<name>","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","labels":<labels>,"vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/aws-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "AWS" in the space "legacy", attached to the stack "<stack>", through A, mounting the fixtures "aws/aws-exchange.sh" and setting:
      | AWS_ROLE_ARN                | arn:aws:iam::111111111111:role/deploy |
      | AWS_WEB_IDENTITY_TOKEN_FILE | /mnt/workspace/infraweave.oidc        |
      | AWS_ROLE_SESSION_NAME       | infraweave                            |
      | AWS_ENDPOINT_URL_STS        | {aws.sts}                             |
    When token "h" sends "POST /api/v1/stacks/<stack>/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "aws: refused" and not "aws: assumed"
    And the AWS token service refused the run "run"'s federation token, answering "AccessDenied"
    And the AWS token service read the session tags "<tags>", passing on "<passing>", in the run "run"'s tokens

    Examples:
      | refusal                                           | name  | stack | labels                                | tags                                                                                                | passing           |
      | another stack's tagged token                      | Other | other | ["feature:aws_oidc_session_tagging"] | callerId=other, callerType=stack, runId={run}, runType=PROPOSED, scope=read, spaceId=legacy        | spaceId, callerId |
      | the token of a stack without the label, which carries no tags | Infra | infra | []                       |                                                                                                     |                   |

  @case:success
  Scenario: Google Cloud exchanges the token of a run in a space and of a run in a space below it, whose paths the provider's condition admits, and impersonates the service account
    Given Google Cloud holds the workload identity provider of the fixture "gcp/provider.json"
    And Google's service account "deploy@acme-prod.iam.gserviceaccount.com" has the IAM policy of the fixture "gcp/service-account-policy.json"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"legacy"}' through B
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/gcp-exchange.sh"]},"manageState":true}' through B
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Platform","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/gcp-exchange.sh"]},"manageState":true}' through A
    And token "h" creates the context "GCP" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "gcp/gcp-exchange.sh, gcp/gcp-credentials.json" and setting:
      | GOOGLE_APPLICATION_CREDENTIALS | /mnt/workspace/gcp-credentials.json |
    And token "h" sends "PUT /api/v1/stacks/platform/contexts/gcp" with '{"priority":0}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    And token "h" sends "POST /api/v1/stacks/platform/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through B
    And the answer's id names "below"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" eventually reads the run "below" in the state "FINISHED" through A
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "gcp: impersonated the service account until" and not "refused"
    And token "h" reads the run "below"'s INITIALIZING log through B, which holds "gcp: impersonated the service account until" and not "refused"
    And the Google Cloud token service exchanged the run "run"'s verified federation token with the subject "space:legacy:stack:infra:run_type:PROPOSED:scope:read"
    And the Google Cloud token service exchanged the run "below"'s verified federation token with the subject "space:{team}:stack:platform:run_type:PROPOSED:scope:read"
    And Google Cloud issued the run "run" an access token of the service account "deploy@acme-prod.iam.gserviceaccount.com"
    And Google Cloud issued the run "below" an access token of the service account "deploy@acme-prod.iam.gserviceaccount.com"

  @case:failure
  Scenario: Google Cloud refuses a spacePath subject over 127 bytes mapped as google.subject, and the run fails without the token in its log
    Given Google Cloud holds the workload identity provider of the fixture "gcp/provider.json"
    And Google's service account "deploy@acme-prod.iam.gserviceaccount.com" has the IAM policy of the fixture "gcp/service-account-policy.json"
    And "POST /api/v1/account/set-oidc-subject-template" through A with token "h" and '{"template":"{spacePath}"}' answers '"{spacePath}"'
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Platform Engineering Shared Services","description":"","inheritEntities":true,"parentSpace":"legacy"}' through B
    And the answer's id is the space "shared"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Regional Platform Engineering Teams","description":"","inheritEntities":true,"parentSpace":"{shared}"}' through A
    And the answer's id is the space "regional"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{regional}","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/gcp-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "GCP" in the space "{regional}", attached to the stack "infra", through A, mounting the fixtures "gcp/gcp-exchange.sh, gcp/gcp-credentials.json" and setting:
      | GOOGLE_APPLICATION_CREDENTIALS | /mnt/workspace/gcp-credentials.json |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "gcp sts: refused" and not "gcp: impersonated"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "token"
    And the Google Cloud token service refused the run "run"'s federation token, answering "The size of mapped attribute google.subject exceeds the 127 bytes limit"

  @case:failure
  Scenario Outline: Google Cloud refuses <refusal>, and the run fails without the token in its log
    Given Google Cloud holds the workload identity provider of the fixture "gcp/<provider>"
    And Google's service account "deploy@acme-prod.iam.gserviceaccount.com" has the IAM policy of the fixture "gcp/service-account-policy.json"
    And the cloud token services' clocks run "<ahead>" ahead
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"<space>","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/gcp-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "GCP" in the space "<space>", attached to the stack "infra", through A, mounting the fixtures "gcp/gcp-exchange.sh, gcp/gcp-credentials.json" and setting:
      | GOOGLE_APPLICATION_CREDENTIALS | /mnt/workspace/gcp-credentials.json |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, FAILED"
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "gcp sts: refused" and not "gcp: impersonated"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "token"
    And the Google Cloud token service refused the run "run"'s federation token, answering "<answer>"

    Examples:
      | refusal                                          | provider                         | ahead | space       | answer                                                     |
      | a stack in another space                         | provider.json                    | 0s    | {elsewhere} | The given credential is rejected by the attribute condition |
      | another account's token                          | provider-other-account.json      | 0s    | legacy      | does not match the expected audience                       |
      | an expired token                                 | provider.json                    | 2h    | legacy      | The ID Token has expired                                   |
      | a read token the provider's condition excludes   | provider-write.json              | 0s    | legacy      | The given credential is rejected by the attribute condition |

  @case:success
  Scenario: Entra ID matches each run type and scope of a stack's runs to its own federated credential
    Given Entra ID's application "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" of the tenant "11111111-2222-3333-4444-555555555555" holds the federated credentials of the fixture "azure/federated-credentials.json"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/azure-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "Azure" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "azure/azure-exchange.sh" and setting:
      | ARM_USE_OIDC             | true                                 |
      | ARM_OIDC_TOKEN_FILE_PATH | /mnt/workspace/infraweave.oidc       |
      | ARM_CLIENT_ID            | aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee |
      | ARM_TENANT_ID            | 11111111-2222-3333-4444-555555555555 |
      | AZURE_AUTHORITY_HOST     | {entra.url}                          |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "tracked"
    Then token "h" eventually reads the run "tracked" in the state "UNCONFIRMED" through B
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{tracked}"}' through A
    Then it answers 200
    And token "h" eventually reads the run "tracked" in the state "FINISHED" through B
    And token "h" reads the run "tracked"'s APPLYING log through A, which holds "entra: issued a Bearer token" and not "refused"
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through B
    And the answer's id names "proposed"
    Then token "h" eventually reads the run "proposed" in the state "FINISHED" through A
    When token "h" sends "POST /api/v1/stacks/infra/tasks" with '{"command":"echo task"}' through A
    Then it answers 201
    And the answer's id names "task"
    And token "h" eventually reads the run "task" in the state "FINISHED" through B
    When token "h" sends "POST /api/v1/stacks/infra/destroy-runs" through B
    Then it answers 201
    And the answer's id names "destroy"
    And token "h" eventually reads the run "destroy" in the state "FINISHED" through A
    And Entra ID matched the run "tracked"'s verified federation tokens to the federated credentials "tracked-read, tracked-write"
    And Entra ID matched the run "proposed"'s verified federation tokens to the federated credentials "proposed-read"
    And Entra ID matched the run "task"'s verified federation tokens to the federated credentials "task-write"
    And Entra ID matched the run "destroy"'s verified federation tokens to the federated credentials "destroy-write"

  @case:failure
  Scenario Outline: Entra ID refuses <refusal>, and the run fails without the token in its log
    Given Entra ID's application "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" of the tenant "11111111-2222-3333-4444-555555555555" holds the federated credentials of the fixture "azure/<credentials>"
    And the cloud token services' clocks run "<ahead>" ahead
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"<space>","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/azure-exchange.sh"]},"manageState":true}' through B
    And token "h" creates the context "Azure" in the space "<space>", attached to the stack "infra", through A, mounting the fixtures "azure/azure-exchange.sh" and setting:
      | ARM_USE_OIDC             | true                                 |
      | ARM_OIDC_TOKEN_FILE_PATH | /mnt/workspace/infraweave.oidc       |
      | ARM_CLIENT_ID            | aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee |
      | ARM_TENANT_ID            | 11111111-2222-3333-4444-555555555555 |
      | AZURE_AUTHORITY_HOST     | {entra.url}                          |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, FAILED"
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "entra: refused" and not "entra: issued"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "token"
    And the Entra token service refused the run "run"'s federation token, answering "<answer>"

    Examples:
      | refusal                                                | credentials                                | ahead | space       | answer       |
      | a stack in another space                               | federated-credentials.json                 | 0s    | {elsewhere} | AADSTS700213 |
      | another account's token                                | federated-credentials-other-account.json   | 0s    | legacy      | AADSTS700212 |
      | an expired token                                       | federated-credentials.json                 | 2h    | legacy      | AADSTS700024 |
      | a planning token where only the apply has a credential | federated-credentials-write.json           | 0s    | legacy      | AADSTS700213 |

@run-credentials @postgres @objectstore @vcs @docker @tofu @oidc @kubernetes
Feature: A Kubernetes API server admits a run by its OIDC federation token
  A Kubernetes API server whose structured authentication configuration
  holds a JWT authenticator for the installation's issuer admits a run's
  OIDC federation token with no integration in infraweave: it discovers
  the issuer through the discovery document and JWKS the servers serve,
  accepts the account's audience, the issuer's host followed by its slug,
  and names the user by the sub claim alone, and RBAC then decides what
  that user reads. The authenticator needs an https issuer, so the
  servers' federation issuer is an HTTPS front, under a certificate
  authority of the scenario's own, which the authenticator trusts; the
  API server is a k3s control plane of the scenario's own, with no node.
  The stack's hook reads ConfigMaps with the token's file as its bearer
  token, as kubectl does with a token credential: a ConfigMap the user's
  RoleBinding names is read, another is forbidden, and a token the
  authenticator refuses answers 401, which fails the run in
  initialization without the token in its log. The authenticator keeps
  the JWKS it reads for the hour its Cache-Control allows, and refuses a
  key it has not read meanwhile, so a rotation reaches it by publishing
  the next key before that key signs: once the authenticator has read the
  JWKS holding the next key, the promoted key signs the next run's token,
  which it accepts without being reconfigured. Before a run, the scenario
  waits until the authenticator admits a token it signs itself with the
  run's claims, since the authenticator discovers its issuer in the
  background once the API server starts. The hooks print
  the token with its dots replaced by commas, which the masker does not
  match, so the scenario reads it. The accountAdmin key is space-admin on the
  account's top space, and the otherAccount key on acme-dev's; the repository's
  configuration has a terraform_data resource alone, so no provider is
  downloaded.
  ref: decision 0006
  ref: decision 0016
  ref: report 12 section 6.6

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database, with an operator key and the federation issuer at an HTTPS front relying parties reach
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a Kubernetes API server authenticates the issuer's tokens for the audience "{audience}" as their sub
    And the Kubernetes ConfigMap "granted" holds "read through federation"
    And the Kubernetes ConfigMap "withheld" holds "never read"
    And a Kubernetes RoleBinding lets the user "space:legacy:stack:infra:run_type:PROPOSED:scope:read" get the ConfigMap "granted"
    And a certificate signing request for a P-256 key is kept as "csr"
    And a Gitea repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B

  @case:success
  Scenario: The API server admits a run as its sub, and the RoleBinding decides which ConfigMap it reads
    Given a token of a proposed run of the stack "infra" in the space "legacy", signed by the active federation key, is kept as "probe"
    And the Kubernetes API server eventually admits the token "probe" as the user "space:legacy:stack:infra:run_type:PROPOSED:scope:read"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/kubernetes-read.sh"]},"manageState":true}' through B
    And token "h" creates the context "Kubernetes" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "kubernetes/kubernetes-read.sh" and setting:
      | KUBERNETES_URL        | {kubernetes.url}  |
      | KUBERNETES_CA         | {kubernetes.ca}   |
      | KUBERNETES_CONFIGMAPS | granted withheld  |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "kubernetes: read granted: read through federation\nkubernetes: 403 reading withheld" and not "never read"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "token"
    And the federation token "token" verifies against the issuer "{issuer}" discovered through A, with the claims:
      | iss        | "{issuer}" |
      | aud        | "{audience}" |
      | sub        | "space:legacy:stack:infra:run_type:PROPOSED:scope:read" |
      | spaceId    | "legacy" |
      | spacePath  | "/acme/legacy" |
      | callerType | "stack" |
      | callerId   | "infra" |
      | runType    | "PROPOSED" |
      | runId      | "{run}" |
      | scope      | "read" |

  @case:failure
  Scenario: The API server answers 401 to another account's run, which fails without the token in its log
    Given a token of a proposed run of the stack "infra" in the space "legacy", signed by the active federation key, is kept as "probe"
    And the Kubernetes API server eventually admits the token "probe" as the user "space:legacy:stack:infra:run_type:PROPOSED:scope:read"
    And the otherAccount key is exchanged through A for token "s"
    And a certificate signing request for a P-256 key is kept as "devcsr"
    And token "s" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{devcsr}"}' through A
    And the answer's id names "devpool"
    And token "s" starts the launcher "dl" of the pool "devpool" with the key of "devcsr" through A
    And token "s" eventually reads the worker "dl" of the pool "devpool" as "IDLE" through B
    And token "s" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{devpool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/kubernetes-read.sh"]},"manageState":true}' through B
    And token "s" creates the context "Kubernetes" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "kubernetes/kubernetes-read.sh" and setting:
      | KUBERNETES_URL        | {kubernetes.url}  |
      | KUBERNETES_CA         | {kubernetes.ca}   |
      | KUBERNETES_CONFIGMAPS | granted           |
    When token "s" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "devrun"
    Then token "s" eventually reads the run "devrun" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, FAILED"
    And token "s" reads the run "devrun"'s INITIALIZING log through A, which holds "kubernetes: 401 reading granted: Unauthorized" and not "kubernetes: read"
    And token "s" reads the run "devrun"'s INITIALIZING log through B, whose federation token is kept as "dev"
    And the federation token "dev" verifies against the issuer "{issuer}" discovered through B, with the claims:
      | iss        | "{issuer}" |
      | aud        | "{audience.other}" |
      | sub        | "space:legacy:stack:infra:run_type:PROPOSED:scope:read" |
      | spaceId    | "legacy" |
      | spacePath  | "/acme-dev/legacy" |
      | callerType | "stack" |
      | callerId   | "infra" |
      | runType    | "PROPOSED" |
      | runId      | "{devrun}" |
      | scope      | "read" |

  @case:success
  Scenario: After the federation key rotates, the API server admits a token of the new key without being reconfigured
    Given "GET /.well-known/jwks" with no credential through A answers cacheable JSON
    And the JWKS's one federation key is kept as "fed.one"
    When the active federation key is aged past its lifetime, and authn.keys.rotate publishes a next key, kept as "fed.two"
    And the JWKS through A eventually holds the federation keys "fed.one, fed.two"
    And the JWKS through B eventually holds the federation keys "fed.one, fed.two"
    And a token of a proposed run of the stack "infra" in the space "legacy", signed by the active federation key, is kept as "probe"
    And the Kubernetes API server eventually admits the token "probe" as the user "space:legacy:stack:infra:run_type:PROPOSED:scope:read"
    And the next federation key is aged past its publication, and authn.keys.rotate promotes it
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/kubernetes-read.sh"]},"manageState":true}' through B
    And token "h" creates the context "Kubernetes" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "kubernetes/kubernetes-read.sh" and setting:
      | KUBERNETES_URL        | {kubernetes.url}  |
      | KUBERNETES_CA         | {kubernetes.ca}   |
      | KUBERNETES_CONFIGMAPS | granted           |
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "kubernetes: read granted: read through federation" and not "kubernetes: 401"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "after"
    And the federation token "after" is signed by the federation key "fed.two"

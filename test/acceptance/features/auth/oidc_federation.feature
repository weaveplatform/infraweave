@run-credentials @postgres @objectstore @vcs @docker @tofu @oidc @vault
Feature: Vault accepts a run's OIDC federation token
  Any relying party that trusts the installation's issuer accepts a run's
  OIDC federation token with no integration in infraweave, and refuses one
  its rules exclude. Here Vault's jwt auth method is that relying party:
  it discovers the issuer through the discovery document and JWKS the
  servers serve, and each role names the audience, the issuer's host
  followed by the account's slug, and a glob over the spacePath claim or
  an exact subject, or an audience a stack names besides the account's,
  which the stack's runs' tokens list after it. The servers' federation issuer is an HTTPS front,
  under a certificate authority of the scenario's own, which Vault's
  container dials and trusts. The stack's hook logs in as the Vault
  provider's auth_login_jwt does, with the token's file, and reads a KV
  secret with the Vault token it answers; a refused login fails the run in
  initialization, and its log holds Vault's refusal but not the token.
  Tokens the scenario signs itself, with the run's claims, show that an
  expired token and one of an api-token key are refused too. go-oidc
  verifies a run's token against the served discovery document and JWKS
  as any standard relying party does. A rotated federation key signs the
  next run's token, which Vault accepts without being reconfigured, by
  reading the JWKS again for the new key. Vault's roles are fixtures of
  test/fixtures/federation/vault. The hooks print the token with its dots
  replaced by commas, which the masker does not match, so the scenario
  reads it. The accountAdmin key is space-admin on the account's top space; the
  repository's configuration has a terraform_data resource alone, so no
  provider is downloaded. The pool lives in the top space, and legacy and
  the spaces the scenarios create inherit from their parents.
  ref: decision 0006
  ref: decision 0016
  ref: report 12 section 6.6
  ref: report 12 section 7.4

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database, with an operator key and the federation issuer at an HTTPS front relying parties reach
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And Vault's jwt auth method trusts the issuer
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

  @case:success
  Scenario: A run in a space the role's spacePath glob covers logs in to Vault and reads its secret, and go-oidc verifies the token against the served discovery document
    Given Vault's jwt auth method holds the role "space" of the fixture "vault/role-space-path.json"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"legacy"}' through B
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"{team}","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/vault-login.sh"]},"manageState":true}' through B
    And token "h" creates the context "Vault" in the space "{team}", attached to the stack "infra", through A, mounting the fixtures "vault/vault-login.sh" and setting:
      | VAULT_ADDR      | {vault.addr}   |
      | VAULT_AUTH_PATH | {vault.auth}   |
      | VAULT_ROLE      | space          |
      | VAULT_SECRET    | {vault.secret} |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "vault: read opened through federation" and not "refused"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "token"
    And the federation token "token" verifies against the issuer "{issuer}" discovered through A, with the claims:
      | iss        | "{issuer}" |
      | aud        | "{audience}" |
      | sub        | "space:{team}:stack:infra:run_type:PROPOSED:scope:read" |
      | spaceId    | "{team}" |
      | spacePath  | "/acme/legacy/{team}" |
      | callerType | "stack" |
      | callerId   | "infra" |
      | runType    | "PROPOSED" |
      | runId      | "{run}" |
      | scope      | "read" |

  @op:accountSetOIDCSubjectTemplate @case:success
  Scenario: A role bound to a subject refuses the default subject, and admits the subject a spacePath template renders
    Given Vault's jwt auth method holds the role "subject" of the fixture "vault/role-subject.json"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/vault-login.sh"]},"manageState":true}' through B
    And token "h" creates the context "Vault" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "vault/vault-login.sh" and setting:
      | VAULT_ADDR      | {vault.addr}   |
      | VAULT_AUTH_PATH | {vault.auth}   |
      | VAULT_ROLE      | subject        |
      | VAULT_SECRET    | {vault.secret} |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "default"
    Then token "h" eventually reads the run "default" in the state "FAILED" through B
    And token "h" reads the run "default"'s INITIALIZING log through A, which holds "vault: refused" and not "vault: read"
    And token "h" reads the run "default"'s INITIALIZING log through B, whose federation token is kept as "default"
    When "POST /api/v1/account/set-oidc-subject-template" through A with token "h" and '{"template":"{spacePath}"}' answers '"{spacePath}"'
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through B
    And the answer's id names "custom"
    Then token "h" eventually reads the run "custom" in the state "FINISHED" through A
    And token "h" reads the run "custom"'s INITIALIZING log through B, which holds "vault: read opened through federation" and not "refused"
    And token "h" reads the run "custom"'s INITIALIZING log through A, whose federation token is kept as "custom"
    And the federation token "custom" verifies against the issuer "{issuer}" discovered through B, with the claims:
      | iss        | "{issuer}" |
      | aud        | "{audience}" |
      | sub        | "/acme/legacy" |
      | spaceId    | "legacy" |
      | spacePath  | "/acme/legacy" |
      | callerType | "stack" |
      | callerId   | "infra" |
      | runType    | "PROPOSED" |
      | runId      | "{custom}" |
      | scope      | "read" |

  @op:stackCreate @op:stack @case:success
  Scenario: A stack's OIDC audiences follow the account's in its runs' tokens, and a Vault role bound to one of them alone admits the run
    Given Vault's jwt auth method holds the role "space" of the fixture "vault/role-stack-audience.json"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"oidcAudiences":["vault.infraweave.test","sts.amazonaws.com"],"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/vault-login.sh"]},"manageState":true}' through B
    Then it answers 201
    And the answer's oidcAudiences is '["vault.infraweave.test","sts.amazonaws.com"]'
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then it answers 200
    And the answer's oidcAudiences is '["vault.infraweave.test","sts.amazonaws.com"]'
    And token "h" creates the context "Vault" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "vault/vault-login.sh" and setting:
      | VAULT_ADDR      | {vault.addr}   |
      | VAULT_AUTH_PATH | {vault.auth}   |
      | VAULT_ROLE      | space          |
      | VAULT_SECRET    | {vault.secret} |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "vault: read opened through federation" and not "refused"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "token"
    And the federation token "token" verifies against the issuer "{issuer}" discovered through A, with the claims:
      | iss        | "{issuer}" |
      | aud        | ["{audience}","vault.infraweave.test","sts.amazonaws.com"] |
      | sub        | "space:legacy:stack:infra:run_type:PROPOSED:scope:read" |
      | spaceId    | "legacy" |
      | callerId   | "infra" |
      | runId      | "{run}" |

  @op:stackUpdate @case:success
  Scenario: A Vault role bound to an extra audience refuses a stack's token until an update names the audience
    Given Vault's jwt auth method holds the role "space" of the fixture "vault/role-stack-audience.json"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/vault-login.sh"]},"manageState":true}' through B
    And the answer's oidcAudiences is '[]'
    And token "h" creates the context "Vault" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "vault/vault-login.sh" and setting:
      | VAULT_ADDR      | {vault.addr}   |
      | VAULT_AUTH_PATH | {vault.auth}   |
      | VAULT_ROLE      | space          |
      | VAULT_SECRET    | {vault.secret} |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "before"
    Then token "h" eventually reads the run "before" in the state "FAILED" through B
    And token "h" reads the run "before"'s INITIALIZING log through A, which holds "vault: refused: {\"errors\":[\"error validating token: invalid audience (aud) claim" and not "vault: read"
    And token "h" reads the run "before"'s INITIALIZING log through B, whose federation token is kept as "before"
    And the federation token "before" verifies against the issuer "{issuer}" discovered through A, with the claims:
      | aud        | "{audience}" |
      | runId      | "{before}" |
    When token "h" sends "PUT /api/v1/stacks/infra" with '{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"oidcAudiences":["vault.infraweave.test"],"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/vault-login.sh"]}' through A
    Then it answers 200
    And the answer's oidcAudiences is '["vault.infraweave.test"]'
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through B
    And the answer's id names "after"
    Then token "h" eventually reads the run "after" in the state "FINISHED" through A
    And token "h" reads the run "after"'s INITIALIZING log through B, which holds "vault: read opened through federation" and not "refused"
    And token "h" reads the run "after"'s INITIALIZING log through A, whose federation token is kept as "after"
    And the federation token "after" verifies against the issuer "{issuer}" discovered through B, with the claims:
      | aud        | ["{audience}","vault.infraweave.test"] |
      | runId      | "{after}" |

  @op:stackCreate @op:stackUpdate @case:failure
  Scenario Outline: A stack's OIDC audiences refuse <fault>, naming the entry
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","space":"legacy","oidcAudiences":<audiences>},"manageState":false}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/oidcAudiences/<entry>" as "<reason>"
    When token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","space":"legacy"},"manageState":false}' through A
    Then it answers 201
    When token "h" sends "PUT /api/v1/stacks/infra" with '{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","space":"legacy","oidcAudiences":<audiences>}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/oidcAudiences/<entry>" as "<reason>"
    When token "h" sends "GET /api/v1/stacks/infra" through A
    Then the answer's oidcAudiences is '[]'

    Examples:
      | fault                 | audiences                     | entry | reason     |
      | a sixth audience      | ["a","b","c","d","e","f"]     | 5     | max-length |
      | an audience with whitespace | ["vault","vault rp"]    | 1     | pattern    |

  @case:failure
  Scenario Outline: Vault refuses <refusal>, and the run fails without the token in its log
    Given Vault's jwt auth method holds the role "space" of the fixture "vault/<role>"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Elsewhere","description":"","inheritEntities":true,"parentSpace":"acme"}' through A
    And the answer's id is the space "elsewhere"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"<space>","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/vault-login.sh"]},"manageState":true}' through B
    And token "h" creates the context "Vault" in the space "<space>", attached to the stack "infra", through A, mounting the fixtures "vault/vault-login.sh" and setting:
      | VAULT_ADDR      | {vault.addr}   |
      | VAULT_AUTH_PATH | {vault.auth}   |
      | VAULT_ROLE      | space          |
      | VAULT_SECRET    | {vault.secret} |
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, FAILED"
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "vault: refused: {\"errors\":[\"<answer>" and not "vault: read"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "token"

    Examples:
      | refusal                                           | role                                | space       | answer |
      | a token whose audience is another account's       | role-space-path-other-account.json  | legacy      | error validating token: invalid audience (aud) claim |
      | a run in a space outside the role's spacePath glob | role-space-path.json                | {elsewhere} | error validating claims: claim |

  @case:failure
  Scenario Outline: Vault refuses a token of a run's claims <fault>
    Given Vault's jwt auth method holds the role "space" of the fixture "vault/role-space-path.json"
    And a token of a proposed run of the stack "infra" in the space "legacy", signed by the active federation key, is kept as "valid"
    And Vault's role "space" admits the token "valid"
    When a token of a proposed run of the stack "infra" in the space "legacy", signed by the active <key> key<expired>, is kept as "forged"
    Then Vault's role "space" refuses the token "forged", answering "<answer>"

    Examples:
      | fault                                                 | key        | expired                | answer |
      | that expired an hour ago                              | federation | , expired an hour ago  | token is expired |
      | signed by an api-token key under the federation issuer | api-token  |                        | failed to verify id token signature |

  @case:success
  Scenario: After the federation key rotates, Vault accepts a token of the new key without being reconfigured
    Given Vault's jwt auth method holds the role "space" of the fixture "vault/role-space-path.json"
    And "GET /.well-known/jwks" with no credential through A answers cacheable JSON
    And the JWKS's one federation key is kept as "fed.one"
    And a token of a proposed run of the stack "infra" in the space "legacy", signed by the active federation key, is kept as "before"
    And Vault's role "space" admits the token "before"
    When the active federation key is aged past its lifetime, and authn.keys.rotate publishes a next key, kept as "fed.two"
    And the JWKS through A eventually holds the federation keys "fed.one, fed.two"
    And the JWKS through B eventually holds the federation keys "fed.one, fed.two"
    And the next federation key is aged past its publication, and authn.keys.rotate promotes it
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}},"beforeInit":["t=$(printf %s \"$INFRAWEAVE_OIDC_TOKEN\" | tr . ,)","echo \"oidc token: $t\"","sh /mnt/workspace/vault-login.sh"]},"manageState":true}' through B
    And token "h" creates the context "Vault" in the space "legacy", attached to the stack "infra", through A, mounting the fixtures "vault/vault-login.sh" and setting:
      | VAULT_ADDR      | {vault.addr}   |
      | VAULT_AUTH_PATH | {vault.auth}   |
      | VAULT_ROLE      | space          |
      | VAULT_SECRET    | {vault.secret} |
    And token "h" sends "POST /api/v1/stacks/infra/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s INITIALIZING log through A, which holds "vault: read opened through federation" and not "refused"
    And token "h" reads the run "run"'s INITIALIZING log through B, whose federation token is kept as "after"
    And the federation token "after" is signed by the federation key "fed.two"
    And the federation token "after" verifies against the issuer "{issuer}" discovered through A, with the claims:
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

@postgres
Feature: GPG keys
  An account admin registers an ASCII-armoured public GPG key under a
  name, lists the account's keys newest first with revoked keys among
  them, changes a key's description and revokes a key. A key's ID is its
  primary key's long key ID, 16 upper-case hexadecimal characters, which
  a request may spell in either case. There is no delete: a key leaves
  only by being revoked, and a revoked key can still be described but is
  never registered or revoked again. Armoured secret key material is
  refused and never kept. The accountAdmin key is space-admin on the
  account's top space; the noRole key holds only the bindings a scenario
  gives it.
  ref: decision 0014 § "GPG keys"; DV-146

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"

  @op:gpgKeyCreate @op:gpgKeyUpdate @op:gpgKeyPatch @op:gpgKeyRevoke @case:denial
  Scenario: A caller who is not an account admin registers, describes and revokes no key
    Given the noRole key is space-writer on the space "{top}"
    When token "m" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"not a key"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ACCOUNT_ADMIN"'
    When token "m" sends "PUT /api/v1/gpg-keys/0000000000000000" with '{"description":"rotated"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ACCOUNT_ADMIN"'
    When token "m" sends "PATCH /api/v1/gpg-keys/0000000000000000" with '{"description":"rotated"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ACCOUNT_ADMIN"'
    When token "m" sends "POST /api/v1/gpg-keys/0000000000000000/revoke" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ACCOUNT_ADMIN"'

  @op:gpgKeys @case:denial
  Scenario: A caller without the right to list keys lists none
    Given the noRole key is space-writer on the space "{top}"
    And the GPG key fixture "primary-signs" is kept as "primary"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{primary}"}' through A
    And it answers 201
    When token "m" sends "GET /api/v1/gpg-keys" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"ACCOUNT_ADMIN"'

  @op:gpgKeyCreate @op:gpgKeys @case:success
  Scenario: An account admin registers public keys and lists them newest first
    Given the GPG key fixture "subkey-signs" is kept as "subkey"
    And the GPG key fixture "primary-signs" is kept as "primary"
    When token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","description":"Release signing","asciiArmor":"{subkey}"}' through A
    Then it answers 201
    And the answer's id is '"B50361E549F7E95C"'
    And the answer's name is '"release"'
    And the answer's description is '"Release signing"'
    And the answer's createdBy is '"{accountAdmin.key}"'
    And the answer's createdAt and updatedAt are one Unix second of the last minute
    And the answer has no member "revokedAt"
    And the answer has no member "revokedBy"
    When token "h" sends "POST /api/v1/gpg-keys" with '{"name":"nightly","asciiArmor":"{primary}"}' through A
    Then it answers 201
    And the answer's id is '"541EC2D1D961DF30"'
    When token "h" sends "GET /api/v1/gpg-keys" through B
    Then the answer lists the GPG keys "541EC2D1D961DF30,B50361E549F7E95C"

  @op:gpgKeyCreate @case:failure
  Scenario: Secret key material, text that is no key and an empty name are refused and nothing is stored
    Given a generated private key block is kept as "secret"
    And the GPG key fixture "primary-signs" is kept as "primary"
    When token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{secret}"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/asciiArmor"
    When token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"not a key"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/asciiArmor" saying "could not parse the key: openpgp: invalid argument: no armored data found"
    When token "h" sends "POST /api/v1/gpg-keys" with '{"name":"","asciiArmor":"{primary}"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/name" saying "name must not be empty"
    When token "h" sends "POST /api/v1/gpg-keys" with '{"asciiArmor":"{primary}"}' through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/name"
    When token "h" sends "GET /api/v1/gpg-keys" through A
    Then the answer lists the GPG keys ""

  @op:gpgKeyCreate @case:failure
  Scenario: A key already in use, and a name already taken, are refused
    Given the GPG key fixture "subkey-signs" is kept as "subkey"
    And the GPG key fixture "primary-signs" is kept as "primary"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/gpg-keys" with '{"name":"other","asciiArmor":"{subkey}"}' through B
    Then it answers a 409 problem "already-exists"
    And the problem's detail names "this key is already in use"
    When token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{primary}"}' through A
    Then it answers a 409 problem "already-exists"
    And the problem's detail names "key with this name already exists in this account"
    When token "h" sends "GET /api/v1/gpg-keys" through B
    Then the answer lists the GPG keys "B50361E549F7E95C"
    When token "h" sends "POST /api/v1/gpg-keys/B50361E549F7E95C/revoke" through A
    Then it answers 200
    When token "h" sends "POST /api/v1/gpg-keys" with '{"name":"again","asciiArmor":"{subkey}"}' through B
    Then it answers a 409 problem "already-exists"
    And the problem's detail names "this key is already in use"

  @op:gpgKeys @case:failure
  Scenario: A page of keys asked for with a cursor the server did not issue is refused
    Given the GPG key fixture "subkey-signs" is kept as "subkey"
    And the GPG key fixture "primary-signs" is kept as "primary"
    And a generated public key block is kept as "generated"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"first","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"second","asciiArmor":"{primary}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"third","asciiArmor":"{generated}"}' through A
    And it answers 201
    And the answer's id names "third"
    When token "h" sends "GET /api/v1/gpg-keys?cursor=nope" through B
    Then it answers a 400 problem "invalid-cursor"
    When token "h" sends "GET /api/v1/gpg-keys?limit=2" through B
    Then the answer lists the GPG keys "{third},541EC2D1D961DF30"
    And the answer's nextCursor is kept as "next"
    When token "h" sends "GET /api/v1/gpg-keys?limit=2&cursor={next}" through A
    Then the answer lists the GPG keys "B50361E549F7E95C"
    And the answer has no member "nextCursor"

  @op:gpgKeyUpdate @op:gpgKeyPatch @case:success
  Scenario: An account admin describes a key, clears the description and spells the ID in either case
    Given the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","description":"first","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the answer's createdAt is kept as "created"
    And the clock passes the second kept as "created"
    When token "h" sends "PUT /api/v1/gpg-keys/B50361E549F7E95C" with '{"description":"rotated yearly"}' through B
    Then it answers 200
    And the answer's id is '"B50361E549F7E95C"'
    And the answer's name is '"release"'
    And the answer's description is '"rotated yearly"'
    And the answer's createdAt is equal to the one kept as "created"
    And the answer's updatedAt is later than the one kept as "created"
    When token "h" sends "PUT /api/v1/gpg-keys/B50361E549F7E95C" with '{}' through A
    Then it answers 200
    And the answer has no member "description"
    When token "h" sends "PUT /api/v1/gpg-keys/b50361e549f7e95c" with '{"description":"spelt low"}' through B
    Then it answers 200
    And the answer's id is '"B50361E549F7E95C"'
    And the answer's description is '"spelt low"'
    When token "h" sends "PATCH /api/v1/gpg-keys/B50361E549F7E95C" with '{"description":"again"}' through A
    Then it answers 200
    And the answer's description is '"again"'
    When token "h" sends "PATCH /api/v1/gpg-keys/B50361E549F7E95C" with '{}' through B
    Then it answers 200
    And the answer's description is '"again"'
    When token "h" sends "PATCH /api/v1/gpg-keys/b50361e549f7e95c" with '{"description":null}' through A
    Then it answers 200
    And the answer has no member "description"
    When token "h" sends "GET /api/v1/gpg-keys" through B
    Then the answer lists the GPG keys "B50361E549F7E95C"
    And the accountAdmin account's audit trail holds by the accountAdmin key:
      | action         | of                       | times |
      | gpg_key.create | GPG_KEY B50361E549F7E95C | 1     |
      | gpg_key.update | GPG_KEY B50361E549F7E95C | 6     |

  @op:gpgKeyUpdate @op:gpgKeyPatch @case:failure
  Scenario: A description for an unknown key, with a name, or under a stale ETag is refused
    Given the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    When token "h" sends "PUT /api/v1/gpg-keys/B50361E549F7E95C" with '{"name":"other"}' through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/name"
    When token "h" sends "PUT /api/v1/gpg-keys/0000000000000000" with '{"description":"x"}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "PATCH /api/v1/gpg-keys/0000000000000000" with '{"description":"x"}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "PUT /api/v1/gpg-keys/B50361E549F7E95C" with '{"description":"one"}' through A
    Then it answers 200
    And the answer's ETag is kept as "one"
    When token "h" sends "PUT /api/v1/gpg-keys/B50361E549F7E95C" with '{"description":"two"}' if matching the ETag "one" through B
    Then it answers 200
    When token "h" sends "PUT /api/v1/gpg-keys/B50361E549F7E95C" with '{"description":"three"}' if matching the ETag "one" through A
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "PATCH /api/v1/gpg-keys/B50361E549F7E95C" with '{"description":"three"}' if matching the ETag "one" through B
    Then it answers a 412 problem "precondition-failed"

  @op:gpgKeyRevoke @case:success
  Scenario: An account admin revokes a key once, and the key stays listed and describable
    Given the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/gpg-keys/b50361e549f7e95c/revoke" through B
    Then it answers 200
    And the answer's id is '"B50361E549F7E95C"'
    And the answer's revokedBy is '"{accountAdmin.key}"'
    And the answer's revokedAt is kept as "revoked"
    When token "h" sends "GET /api/v1/gpg-keys" through A
    Then the answer lists the GPG keys "B50361E549F7E95C"
    When token "h" sends "PUT /api/v1/gpg-keys/B50361E549F7E95C" with '{"description":"retired"}' through B
    Then it answers 200
    And the answer's description is '"retired"'
    And the answer's revokedAt is equal to the one kept as "revoked"

  @op:gpgKeyRevoke @case:failure
  Scenario: Revoking an unknown key or a revoked key is refused
    Given the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/gpg-keys/0000000000000000/revoke" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/gpg-keys/B50361E549F7E95C/revoke" through A
    Then it answers 200
    And the answer's revokedAt is kept as "revoked"
    When token "h" sends "POST /api/v1/gpg-keys/B50361E549F7E95C/revoke" through B
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "key already revoked by {accountAdmin.key}"
    When token "h" sends "PUT /api/v1/gpg-keys/B50361E549F7E95C" with '{}' through A
    Then the answer's revokedBy is '"{accountAdmin.key}"'
    And the answer's revokedAt is equal to the one kept as "revoked"
    When token "h" sends "DELETE /api/v1/gpg-keys/B50361E549F7E95C" through B
    Then it answers a 405 problem "method-not-allowed"
    When token "h" sends "GET /api/v1/gpg-keys" through A
    Then the answer lists the GPG keys "B50361E549F7E95C"

@postgres
Feature: Terraform providers
  A Terraform provider lives in a space under a type of lowercase letters
  and digits that is unique in the account and is the provider's ID. A
  space admin creates, replaces and deletes providers; after a delete the
  type can be created again at once. Labels are stored de-duplicated and
  sorted, and a provider starts private. A provider in a space the caller
  cannot read answers as one that does not exist. The accountAdmin key is
  space-admin on the account's top space; the noRole key holds only the
  bindings a scenario gives it.
  ref: decision 0014 § "Providers"

  Background:
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through A for token "m"

  @op:terraformProviderCreate @case:denial
  Scenario: A space writer is refused creating a provider
    Given the noRole key is space-writer on the space "legacy"
    When token "m" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_CREATE"'

  @op:terraformProviderCreate @op:terraformProviders @case:success
  Scenario: A space admin creates a provider and lists it by its type
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy","description":"Widgets","labels":["b","a","a"]}' through A
    Then it answers 201
    And the answer's id is '"widgets"'
    And the answer's public is 'false'
    And the answer has no member "latestVersionNumber"
    And the answer's labels is '["a","b"]'
    And the answer's space is '"legacy"'
    And the answer's description is '"Widgets"'
    And the answer's versions is '[]'
    And the answer's deleted is 'false'
    And the answer's createdAt and updatedAt are one Unix second of the last minute
    When token "h" sends "GET /api/v1/terraform-providers" through B
    Then the answer lists the Terraform providers "widgets"

  @op:terraformProviders @op:terraformProvider @op:terraformProviderUpdate @op:terraformProviderPatch @op:terraformProviderDelete @op:terraformProviderSetVisibility @case:denial
  Scenario: A space reader reads the providers of its spaces alone and changes none
    Given the otherAccount key is exchanged through B for token "s"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"open","space":"legacy"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"closed","space":"{team}"}' through A
    And it answers 201
    And the noRole key is space-reader on the space "legacy"
    When token "h" sends "GET /api/v1/terraform-providers/open" through B
    Then it answers 200
    And the answer's allowedActions holds exactly "TERRAFORM_PROVIDER_SET_VISIBILITY,TERRAFORM_PROVIDER_DELETE,TERRAFORM_PROVIDER_UPDATE,TERRAFORM_PROVIDER_VERSION_CREATE"
    When token "m" sends "GET /api/v1/terraform-providers" through B
    Then the answer lists the Terraform providers "open"
    When token "m" sends "GET /api/v1/terraform-providers/open" through B
    Then it answers 200
    And the answer's allowedActions is '[]'
    And the answer's spaceDetails is '{"id":"legacy"}'
    When token "m" sends "GET /api/v1/terraform-providers/closed" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "PUT /api/v1/terraform-providers/closed" with '{"space":"legacy"}' through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "PATCH /api/v1/terraform-providers/closed" with '{}' through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "DELETE /api/v1/terraform-providers/closed" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "POST /api/v1/terraform-providers/closed/set-visibility" with '{"public":true}' through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "PUT /api/v1/terraform-providers/open" with '{"space":"legacy"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_UPDATE"'
    When token "m" sends "PATCH /api/v1/terraform-providers/open" with '{}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_UPDATE"'
    When token "m" sends "DELETE /api/v1/terraform-providers/open" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_DELETE"'
    When token "m" sends "POST /api/v1/terraform-providers/open/set-visibility" with '{"public":true}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_SET_VISIBILITY"'
    When token "s" sends "GET /api/v1/terraform-providers" through B
    Then the answer lists the Terraform providers ""

  @op:terraformProviderCreate @case:failure
  Scenario: A provider's type is lowercase letters and digits, once per account
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"Widgets","space":"legacy"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/type" saying "Provider type must consist of lowercase letters and numbers only."
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"my-widgets","space":"legacy"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/type" saying "Provider type must consist of lowercase letters and numbers only."
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"my_widgets","space":"legacy"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/type" saying "Provider type must consist of lowercase letters and numbers only."
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"","space":"legacy"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/type"
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets2","space":"legacy"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"2widgets","space":"legacy"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through B
    Then it answers a 409 problem "already-exists"
    And the problem's detail names "this provider already exists in this account"
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"{team}"}' through B
    Then it answers a 409 problem "already-exists"
    And the problem's detail names "this provider already exists in this account"
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"gadgets","space":"nosuchspace"}' through A
    Then it answers a 404 problem "not-found"

  @op:terraformProviders @case:failure
  Scenario: A page of providers asked for with a cursor the server did not issue is refused
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"zeta","space":"legacy"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"alpha","space":"legacy"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"mid","space":"legacy"}' through A
    And it answers 201
    When token "h" sends "GET /api/v1/terraform-providers?limit=2" through B
    Then the answer lists the Terraform providers "alpha,mid"
    And the answer's nextCursor is kept as "next"
    When token "h" sends "GET /api/v1/terraform-providers?limit=2&cursor={next}" through A
    Then the answer lists the Terraform providers "zeta"
    And the answer has no member "nextCursor"
    When token "h" sends "GET /api/v1/terraform-providers?cursor=nope" through B
    Then it answers a 400 problem "invalid-cursor"

  @op:terraformProviderUpdate @op:terraformProviderPatch @op:terraformProvider @case:success
  Scenario: A space admin describes, labels and moves a provider
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy","description":"Old","labels":["b"]}' through A
    Then it answers 201
    And the answer's updatedAt is kept as "created"
    And the clock passes the second kept as "created"
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"legacy","description":"New"}' through B
    Then it answers 200
    And the answer's description is '"New"'
    And the answer's labels is '[]'
    And the answer's updatedAt is later than the one kept as "created"
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"legacy","labels":["z","a","z"]}' through A
    Then it answers 200
    And the answer has no member "description"
    And the answer's labels is '["a","z"]'
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"legacy","description":"Kept"}' through A
    And token "h" sends "PATCH /api/v1/terraform-providers/widgets" with '{"labels":["a"]}' through B
    Then it answers 200
    And the answer's description is '"Kept"'
    And the answer's labels is '["a"]'
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through A
    Then it answers 200
    And the answer's description is '"Kept"'
    And the answer's labels is '["a"]'
    When token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And the noRole key is space-reader on the space "legacy"
    And token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"{team}","description":"Moved"}' through B
    Then it answers 200
    And the answer's space is '"{team}"'
    When token "m" sends "GET /api/v1/terraform-providers/widgets" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"legacy"}' through A
    Then it answers 200
    When the noRole key is space-admin on the space "legacy"
    And the noRole key is space-writer on the space "{team}"
    And token "m" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"{team}"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_CREATE"'

  @op:terraformProviderUpdate @op:terraformProviderPatch @op:terraformProvider @case:failure
  Scenario: A provider change without a space, of an unknown provider, or under a stale ETag is refused
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    Then it answers 201
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"description":"New"}' through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/space"
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"legacy","type":"gadgets"}' through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/type"
    When token "h" sends "PUT /api/v1/terraform-providers/nosuch" with '{"space":"legacy"}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/terraform-providers/nosuch" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"legacy","description":"one"}' through A
    Then it answers 200
    And the answer's ETag is kept as "one"
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"legacy","description":"two"}' if matching the ETag "one" through B
    Then it answers 200
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"legacy","description":"three"}' if matching the ETag "one" through A
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "PATCH /api/v1/terraform-providers/widgets" with '{"description":"three"}' if matching the ETag "one" through B
    Then it answers a 412 problem "precondition-failed"

  @op:terraformProviderSetVisibility @case:success
  Scenario: A space admin makes a provider public and private again
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/terraform-providers/widgets/set-visibility" with '{"public":true}' through B
    Then it answers 200
    And the answer's public is 'true'
    When token "h" sends "POST /api/v1/terraform-providers/widgets/set-visibility" with '{"public":false}' through B
    Then it answers 200
    And the answer's public is 'false'
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through A
    Then it answers 200
    And the answer's public is 'false'

  @op:terraformProviderSetVisibility @case:failure
  Scenario: Visibility of an unknown provider, without a value, or set again is refused
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/terraform-providers/nosuch/set-visibility" with '{"public":true}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/terraform-providers/widgets/set-visibility" with '{}' through A
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/public"
    When token "h" sends "POST /api/v1/terraform-providers/widgets/set-visibility" with '{"public":false}' through B
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "provider is already private"
    When token "h" sends "POST /api/v1/terraform-providers/widgets/set-visibility" with '{"public":true}' through A
    Then it answers 200
    When token "h" sends "POST /api/v1/terraform-providers/widgets/set-visibility" with '{"public":true}' through B
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "provider is already public"
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through A
    Then it answers 200
    And the answer's public is 'true'

  @op:terraformProviderDelete @case:success
  Scenario: A space admin deletes a provider and reuses its type
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy","description":"Widgets"}' through A
    Then it answers 201
    When token "h" sends "DELETE /api/v1/terraform-providers/widgets" through B
    Then it answers 200
    And the answer's id is '"widgets"'
    And the answer's deleted is 'true'
    And the answer's description is '"Widgets"'
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    Then it answers 201

  @op:terraformProviderDelete @case:failure
  Scenario: Deleting a provider twice, or under a stale ETag, is refused
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    Then it answers 201
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through A
    Then it answers 200
    And the answer's ETag is kept as "first"
    When token "h" sends "PUT /api/v1/terraform-providers/widgets" with '{"space":"legacy","description":"New"}' through B
    Then it answers 200
    When token "h" sends "DELETE /api/v1/terraform-providers/widgets" if matching the ETag "first" through B
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "DELETE /api/v1/terraform-providers/widgets" through A
    Then it answers 200
    When token "h" sends "DELETE /api/v1/terraform-providers/widgets" through B
    Then it answers a 404 problem "not-found"

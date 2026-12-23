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

  # A publisher creates a draft version with the inputs Spacelift takes and,
  # beside each checksum, the size of the file it names, and receives a URL
  # for each checksum file that takes the declared bytes alone. The signing
  # key may be named by its ID in either case or by a signing subkey's ID
  # (C370's fallback).
  # ref: decision 0014 § "Provider versions", § "GPG keys"; decision 0005 § "Object storage"; DV-147; C370
  @op:terraformProviderVersionCreate @op:terraformProviderVersion @case:success
  Scenario: A publisher creates a draft version and uploads its checksum files
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the provider file "sums" holds '0000000000000000000000000000000000000000000000000000000000000000  terraform-provider-widgets_1.2.0_linux_amd64.zip\n'
    And the provider file "sig" holds 'a detached signature'
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["5.0","6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    Then it answers 201
    And the answer's version.status is '"DRAFT"'
    And the answer's version.number is '"1.2.0"'
    And the answer's version.signingKeyId is '"B50361E549F7E95C"'
    And the answer's version.protocolVersions is '["5.0","6.0"]'
    And the answer's version.platforms is '[]'
    And the answer's version.verifiedAt is 'null'
    And the answer's version.verificationFailure is 'null'
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    When the provider file "sums", changed in one byte, put at the upload "sumsURL" answers 422
    Then the provider file "sums" put at the upload "sumsURL" answers a status below 300
    When the provider file "sig" with one byte more put at the upload "sigURL" answers 413
    Then the provider file "sig" put at the upload "sigURL" answers a status below 300
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through B
    Then it answers 200
    And the answer's id is '"{v}"'
    And the answer's status is '"DRAFT"'
    And the answer's signingKeyId is '"B50361E549F7E95C"'
    And the answer's protocolVersions is '["5.0","6.0"]'
    And the answer has no member "sha256SumsUploadURL"
    And the answer has no member "sha256SumsSigUploadURL"
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through B
    Then it answers 200
    And the answer's versions lists the provider versions "1.2.0"
    And the answer has no member "latestVersionNumber"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.3.0","protocolVersions":["6.0"],"signingKeyId":"b50361e549f7e95c","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    Then it answers 201
    And the answer's version.signingKeyId is '"B50361E549F7E95C"'
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.4.0","protocolVersions":["6.0"],"signingKeyId":"DA6C33A10C7B8D0F","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    Then it answers 201
    And the answer's version.signingKeyId is '"B50361E549F7E95C"'

  # The same uploads on the S3-compatible store, which refuses a body that
  # is not the declared one itself, with a status of its own.
  # ref: decision 0005 § "Object storage"; DV-147
  @objectstore @op:terraformProviderVersionCreate @op:terraformProviderVersion @case:success
  Scenario: A publisher creates a draft version and uploads its checksum files to the S3-compatible store
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the provider file "sums" holds '0000000000000000000000000000000000000000000000000000000000000000  terraform-provider-widgets_1.2.0_linux_amd64.zip\n'
    And the provider file "sig" holds 'a detached signature'
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["5.0","6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    Then it answers 201
    And the answer's version.status is '"DRAFT"'
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    When the provider file "sums", changed in one byte, put at the upload "sumsURL" answers a status of 400 or more
    Then the provider file "sums" put at the upload "sumsURL" answers a status below 300
    When the provider file "sig" with one byte more put at the upload "sigURL" answers a status of 400 or more
    Then the provider file "sig" put at the upload "sigURL" answers a status below 300
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through B
    Then it answers 200
    And the answer's id is '"{v}"'
    And the answer has no member "sha256SumsUploadURL"

  # Each rule is Spacelift's own text: the key "must be registered with the
  # Spacelift account, and may not be revoked"; the number is "Semantically
  # versioned" and "unique for this provider"; each checksum is
  # "Hex-encoded SHA 256". A pre-release is accepted, and a two-part
  # number, a leading v and build metadata are refused (C369's fallback);
  # no refusal asserts Spacelift's words until C370 and C371 record them.
  # ref: decision 0014 § "Provider versions"; C369; C370; C371
  @op:terraformProviderVersionCreate @op:terraformProviderVersion @case:failure
  Scenario: A draft with an unusable key, a taken or malformed number or a malformed checksum is refused
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the GPG key fixture "primary-signs" is kept as "primary"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"old","asciiArmor":"{primary}"}' through A
    And it answers 201
    And the answer's id is kept as the version "oldKey"
    And token "h" sends "POST /api/v1/gpg-keys/{oldKey}/revoke" through A
    And it answers 200
    And the provider file "sums" holds 'sums'
    And the provider file "sig" holds 'signature'
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"0123456789ABCDEF","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/signingKeyId"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"{oldKey}","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/signingKeyId"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    Then it answers a 409 problem "already-exists"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"not-a-version","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/number"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/number"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"v1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/number"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0+build.5","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/number"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.3.0-rc.1","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    Then it answers 201
    And the answer's version.number is '"1.3.0-rc.1"'
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.4.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"not-a-checksum","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/shaSumsFileSHA"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"nosuch","input":{"number":"1.4.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=9.9.9" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version" through B
    Then it answers a 400 problem "invalid-request"

  # A SHA256SUMS file is at most registry.providers.max_sums_size, 1 MiB by
  # default, and its signature at most 64 KiB; a size over either is
  # refused before any upload is declared.
  # ref: decision 0014 § "Settings"; DV-147
  @op:terraformProviderVersionCreate @case:failure
  Scenario: A checksum file or signature over its size limit is refused
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.0.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1048577,"signatureFileSize":1}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/shaSumsFileSize"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.0.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":65537}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/signatureFileSize"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.0.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1048576,"signatureFileSize":65536}}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.1.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","signatureFileSize":1}}' through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/input/shaSumsFileSize"

  # A version is authorized on its provider's space. Its allowedActions
  # are the caller's actions there among the five that act on a version
  # that exists; a version-level list was not observed on Spacelift, so the
  # five stand under C373's fallback, as does a space writer's create.
  # ref: decision 0007; decision 0014 § "Provider versions"; DV-084; C373
  @op:terraformProviderVersion @op:terraformProviderVersionCreate @op:terraformProviderVersionRegisterPlatformV2 @op:terraformProviderVersionUpdate @op:terraformProviderVersionPatch @op:terraformProviderVersionDelete @case:denial
  Scenario: A space reader reads a provider's versions and changes none
    Given token "h" sends "POST /api/v1/spaces" with '{"name":"Team","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "team"
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"open","space":"legacy"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"closed","space":"{team}"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"open","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "openV"
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"closed","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "closedV"
    And the noRole key is space-reader on the space "legacy"
    When token "h" sends "GET /api/v1/terraform-providers/open/version?number=1.2.0" through B
    Then it answers 200
    And the answer's allowedActions holds exactly "TERRAFORM_PROVIDER_VERSION_UPDATE,TERRAFORM_PROVIDER_VERSION_DELETE,TERRAFORM_PROVIDER_VERSION_PUBLISH,TERRAFORM_PROVIDER_VERSION_REVOKE,TERRAFORM_PROVIDER_VERSION_REGISTER_PLATFORM"
    When token "m" sends "GET /api/v1/terraform-providers/open/version?number=1.2.0" through B
    Then it answers 200
    And the answer's allowedActions is '[]'
    When token "m" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"open","input":{"number":"1.3.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_CREATE"'
    When token "m" sends "POST /api/v1/terraform-provider-versions/{openV}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":1}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_REGISTER_PLATFORM"'
    When token "m" sends "PUT /api/v1/terraform-provider-versions/{openV}" with '{"description":"x"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_UPDATE"'
    When token "m" sends "PATCH /api/v1/terraform-provider-versions/{openV}" with '{"description":"x"}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_UPDATE"'
    When token "m" sends "DELETE /api/v1/terraform-provider-versions/{openV}" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_DELETE"'
    When token "m" sends "GET /api/v1/terraform-providers/closed/version?number=1.2.0" through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "POST /api/v1/terraform-provider-versions/{closedV}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":1}' through A
    Then it answers a 404 problem "not-found"
    When token "m" sends "PUT /api/v1/terraform-provider-versions/{closedV}" with '{"description":"x"}' through B
    Then it answers a 404 problem "not-found"
    When token "m" sends "PATCH /api/v1/terraform-provider-versions/{closedV}" with '{"description":"x"}' through A
    Then it answers a 404 problem "not-found"
    When token "m" sends "DELETE /api/v1/terraform-provider-versions/{closedV}" through B
    Then it answers a 404 problem "not-found"
    When the noRole key is space-writer on the space "legacy"
    And token "m" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"open","input":{"number":"1.3.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    Then it answers 201
    When the noRole key is space-admin on the space "legacy"
    And token "m" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"closed","input":{"number":"1.3.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through B
    Then it answers a 404 problem "not-found"
    When the noRole key is space-reader on the space "{team}"
    And token "m" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"closed","input":{"number":"1.3.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_CREATE"'

  # Registering a platform answers a signed URL with its headers that takes
  # the declared archive alone. Registering it again is idempotent; a new
  # declaration for the same OS and architecture replaces the old while the
  # version is a draft (C372's fallback). Neither the OS nor the
  # architecture is validated.
  # ref: decision 0014 § "Provider versions"; decision 0005 § "Object storage"; DV-147; C372
  @op:terraformProviderVersionRegisterPlatformV2 @case:success
  Scenario: A publisher registers a platform once per OS and architecture and uploads its archive
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And the provider archive "linux" holds the binary "terraform-provider-widgets_v1.2.0"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{linux.sha256}","binaryChecksum":"{linux.binary}","archiveSize":{linux.size}}' through B
    Then it answers 200
    And the answer's uploadUrl is kept as the upload "first"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{linux.sha256}","binaryChecksum":"{linux.binary}","archiveSize":{linux.size}}' through A
    Then it answers 200
    And the answer's uploadUrl is kept as the upload "again"
    And the provider file "linux", changed in one byte, put at the upload "first" answers a status of 400 or more
    And the provider file "linux" put at the upload "again" answers a status below 300
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through B
    Then the answer's platforms is '[{"architecture":"amd64","os":"linux"}]'
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"plan9","architecture":"mips","archiveChecksum":"{linux.sha256}","binaryChecksum":"{linux.binary}","archiveSize":{linux.size}}' through A
    Then it answers 200
    Given the provider archive "rebuilt" holds the binary "terraform-provider-widgets_v1.2.0_rebuilt"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{rebuilt.sha256}","binaryChecksum":"{rebuilt.binary}","archiveSize":{rebuilt.size}}' through B
    Then it answers 200
    And the answer's uploadUrl is kept as the upload "rebuiltURL"
    And the provider file "rebuilt" put at the upload "rebuiltURL" answers a status below 300
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through A
    Then the answer's platforms is '[{"architecture":"amd64","os":"linux"},{"architecture":"mips","os":"plan9"}]'

  # The same registration on the S3-compatible store.
  # ref: decision 0005 § "Object storage"; DV-147
  @objectstore @op:terraformProviderVersionRegisterPlatformV2 @case:success
  Scenario: A publisher registers a platform and uploads its archive to the S3-compatible store
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And the provider archive "linux" holds the binary "terraform-provider-widgets_v1.2.0"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{linux.sha256}","binaryChecksum":"{linux.binary}","archiveSize":{linux.size}}' through B
    Then it answers 200
    And the answer's uploadUrl is kept as the upload "first"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{linux.sha256}","binaryChecksum":"{linux.binary}","archiveSize":{linux.size}}' through A
    Then it answers 200
    And the answer's uploadUrl is kept as the upload "again"
    And the provider file "linux", changed in one byte, put at the upload "first" answers a status of 400 or more
    And the provider file "linux" put at the upload "again" answers a status below 300
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through B
    Then the answer's platforms is '[{"architecture":"amd64","os":"linux"}]'
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"plan9","architecture":"mips","archiveChecksum":"{linux.sha256}","binaryChecksum":"{linux.binary}","archiveSize":{linux.size}}' through A
    Then it answers 200
    Given the provider archive "rebuilt" holds the binary "terraform-provider-widgets_v1.2.0_rebuilt"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{rebuilt.sha256}","binaryChecksum":"{rebuilt.binary}","archiveSize":{rebuilt.size}}' through B
    Then it answers 200
    And the answer's uploadUrl is kept as the upload "rebuiltURL"
    And the provider file "rebuilt" put at the upload "rebuiltURL" answers a status below 300
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through A
    Then the answer's platforms is '[{"architecture":"amd64","os":"linux"},{"architecture":"mips","os":"plan9"}]'

  # A platform archive is at most registry.providers.max_archive_size, 512
  # MiB by default, and its checksum is "Hex-encoded SHA 256 checksum of the
  # zip archive."; a platform of an unknown version is not found, as
  # Spacelift answered it.
  # ref: decision 0014 § "Settings"; Spacelift as observed, 2026-12-19
  @op:terraformProviderVersionRegisterPlatformV2 @case:failure
  Scenario: A platform with a malformed checksum or on an unknown version is refused
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"not-a-checksum","binaryChecksum":"{64 × d}","archiveSize":1}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/archiveChecksum"
    When token "h" sends "POST /api/v1/terraform-provider-versions/01KAAAAAAAAAAAAAAAAAAAAAAA/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":1}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":1}' through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/os"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}"}' through A
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/archiveSize"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":536870913}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/archiveSize"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":536870912}' through A
    Then it answers 200

  # A version's description is Markdown, such as release notes; a PUT
  # replaces it and a merge patch's null clears it.
  # ref: decision 0022; DV-085; DV-086; DV-088
  @op:terraformProviderVersionUpdate @op:terraformProviderVersionPatch @case:success
  Scenario: A publisher describes a version
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through A
    And the answer's updatedAt is kept as "created"
    And the clock passes the second kept as "created"
    When token "h" sends "PUT /api/v1/terraform-provider-versions/{v}" with '{"description":"## 1.2.0\n- first"}' through B
    Then it answers 200
    And the answer's description is '"## 1.2.0\n- first"'
    And the answer's updatedAt is later than the one kept as "created"
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through A
    Then the answer's description is '"## 1.2.0\n- first"'
    When token "h" sends "PATCH /api/v1/terraform-provider-versions/{v}" with '{"description":null}' through A
    Then it answers 200
    And the answer has no member "description"
    When token "h" sends "PATCH /api/v1/terraform-provider-versions/{v}" with '{"description":"patched"}' through B
    Then it answers 200
    And the answer's description is '"patched"'

  @op:terraformProviderVersionUpdate @op:terraformProviderVersionPatch @case:failure
  Scenario: A description for an unknown version, or under a stale ETag, is refused
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    When token "h" sends "PUT /api/v1/terraform-provider-versions/01KAAAAAAAAAAAAAAAAAAAAAAA" with '{"description":"x"}' through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "PATCH /api/v1/terraform-provider-versions/01KAAAAAAAAAAAAAAAAAAAAAAA" with '{"description":"x"}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "PUT /api/v1/terraform-provider-versions/{v}" with '{}' through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/description"
    When token "h" sends "PUT /api/v1/terraform-provider-versions/{v}" with '{"description":"x","number":"2.0.0"}' through A
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/number"
    When token "h" sends "PUT /api/v1/terraform-provider-versions/{v}" with '{"description":"one"}' through A
    Then it answers 200
    And the answer's ETag is kept as "one"
    When token "h" sends "PUT /api/v1/terraform-provider-versions/{v}" with '{"description":"two"}' if matching the ETag "one" through B
    Then it answers 200
    When token "h" sends "PUT /api/v1/terraform-provider-versions/{v}" with '{"description":"three"}' if matching the ETag "one" through A
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "PATCH /api/v1/terraform-provider-versions/{v}" with '{"description":"three"}' if matching the ETag "one" through B
    Then it answers a 412 problem "precondition-failed"

  # Deleting a draft answers it with deleted true and frees its number, as
  # Spacelift's documentation says; its files leave with it. An unknown
  # version is not found, the route's answer for the null Spacelift gave.
  # ref: report 15 § 10.2; decision 0014 § "Storage"; Spacelift as observed, 2026-12-19
  @op:terraformProviderVersionDelete @case:success
  Scenario: A publisher deletes a draft and reuses its number
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":1}' through A
    And it answers 200
    When token "h" sends "DELETE /api/v1/terraform-provider-versions/{v}" through B
    Then it answers 200
    And the answer's id is '"{v}"'
    And the answer's number is '"1.2.0"'
    And the answer's deleted is 'true'
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through B
    Then it answers 201

  @op:terraformProviderVersionDelete @case:failure
  Scenario: Deleting an unknown version, or under a stale ETag, is refused
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    When token "h" sends "DELETE /api/v1/terraform-provider-versions/01KAAAAAAAAAAAAAAAAAAAAAAA" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "PUT /api/v1/terraform-provider-versions/{v}" with '{"description":"one"}' through A
    And the answer's ETag is kept as "one"
    And token "h" sends "PUT /api/v1/terraform-provider-versions/{v}" with '{"description":"two"}' through B
    And it answers 200
    When token "h" sends "DELETE /api/v1/terraform-provider-versions/{v}" if matching the ETag "one" through A
    Then it answers a 412 problem "precondition-failed"
    When token "h" sends "DELETE /api/v1/terraform-provider-versions/{v}" through B
    Then it answers 200
    When token "h" sends "DELETE /api/v1/terraform-provider-versions/{v}" through A
    Then it answers a 404 problem "not-found"

  # Deleting a provider deletes its drafts with their platforms and files.
  # Spacelift's answer for a provider with versions was not observed; this
  # is C374's fallback.
  # ref: decision 0014 § "Storage"; C374
  @op:terraformProviderDelete @case:success
  Scenario: A space admin deletes a provider with a draft and starts again
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "old"
    And token "h" sends "POST /api/v1/terraform-provider-versions/{old}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":1}' through A
    And it answers 200
    When token "h" sends "DELETE /api/v1/terraform-providers/widgets" through B
    Then it answers 200
    And the answer's deleted is 'true'
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through B
    Then it answers 201
    And the answer's provider version is kept as "new"
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through A
    Then the answer's versions lists the provider versions "1.2.0"
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through B
    Then the answer's id is '"{new}"'

  # Publishing commits every declared file and checks it against its
  # declaration, not the signature: "a failed verification blocks neither
  # publishing nor use". The provider names the last version published.
  # Spacelift's artifacts were not observed; their names stand under C378's
  # fallback, and latestVersionNumber under C379's.
  # ref: decision 0014 § "Provider versions"; DV-053; report 15 § 10.5; C377; C378; C379
  @op:terraformProviderVersionPublish @case:success
  Scenario: A publisher publishes a draft whose files are all uploaded
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the provider archive "linux" holds the binary "terraform-provider-widgets_v1.2.0"
    And the provider file "sums" holds '{linux.sha256}  terraform-provider-widgets_1.2.0_linux_amd64.zip\n'
    And the provider file "sig" holds 'bytes no key made'
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    And the provider file "sums" put at the upload "sumsURL" answers a status below 300
    And the provider file "sig" put at the upload "sigURL" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{linux.sha256}","binaryChecksum":"{linux.binary}","archiveSize":{linux.size}}' through A
    And it answers 200
    And the answer's uploadUrl is kept as the upload "linuxURL"
    And the provider file "linux" put at the upload "linuxURL" answers a status below 300
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through B
    Then it answers 200
    And the answer's status is '"PUBLISHED"'
    And the answer's artifacts is '[{"filename":"terraform-provider-widgets_1.2.0_SHA256SUMS","sizeBytes":{sums.size}},{"filename":"terraform-provider-widgets_1.2.0_SHA256SUMS.sig","sizeBytes":{sig.size}},{"filename":"terraform-provider-widgets_1.2.0_linux_amd64.zip","sizeBytes":{linux.size}}]'
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through B
    Then it answers 200
    And the answer's latestVersionNumber is '"1.2.0"'

  # A role holding a space's read and the publishing action alone
  # publishes there.
  # ref: decision 0007 § "Roles and the action catalogue"
  @op:terraformProviderVersionPublish @case:denial
  Scenario: A role that may only publish publishes, and a reader does not
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the provider file "sums" holds 'no archive\n'
    And the provider file "sig" holds 'bytes no key made'
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    And the provider file "sums" put at the upload "sumsURL" answers a status below 300
    And the provider file "sig" put at the upload "sigURL" answers a status below 300
    And token "h" sends "POST /api/v1/roles" with '{"name":"Publishers","actions":["SPACE_READ","TERRAFORM_PROVIDER_VERSION_PUBLISH"]}' through B
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_PUBLISH"'
    When the noRole key is publishers on the space "legacy"
    And token "m" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through B
    Then it answers 200
    And the answer's status is '"PUBLISHED"'

  # A missing or mismatched file answers 409 invalid-state naming it, and
  # the version stays a draft; a draft without a platform publishes, as
  # only what was registered is checked. Publishing a published version is
  # refused, Spacelift's answer standing unobserved.
  # ref: decision 0014 § "Provider versions"; DV-053; C136; C377
  @op:terraformProviderVersionPublish @case:failure
  Scenario: Publishing while a file is missing or mismatched is refused, and the version stays a draft
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the provider archive "linux" holds the binary "terraform-provider-widgets_v1.3.0"
    And the provider file "sums" holds '{linux.sha256}  terraform-provider-widgets_1.3.0_linux_amd64.zip\n'
    And the provider file "sig" holds 'bytes no key made'
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.3.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    And the provider file "sums" put at the upload "sumsURL" answers a status below 300
    And the provider file "sig" put at the upload "sigURL" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{linux.sha256}","binaryChecksum":"{linux.binary}","archiveSize":{linux.size}}' through A
    And it answers 200
    And the answer's uploadUrl is kept as the upload "linuxURL"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through B
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "terraform-provider-widgets_1.3.0_linux_amd64.zip"
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.3.0" through A
    Then the answer's status is '"DRAFT"'
    When the provider file "linux" put at the upload "linuxURL" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through A
    Then it answers 200
    And the answer's status is '"PUBLISHED"'
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through B
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.4.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "nosig"
    And the answer's sha256SumsUploadURL is kept as the upload "nosigSums"
    And the answer's sha256SumsSigUploadURL is kept as the upload "nosigSig"
    And the provider file "sums" put at the upload "nosigSums" answers a status below 300
    When token "h" sends "POST /api/v1/terraform-provider-versions/{nosig}/publish" through B
    Then it answers a 409 problem "invalid-state"
    And the problem's detail names "terraform-provider-widgets_1.4.0_SHA256SUMS.sig"
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.4.0" through A
    Then the answer's status is '"DRAFT"'
    When the provider file "sig" put at the upload "nosigSig" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{nosig}/publish" through A
    Then it answers 200
    When token "h" sends "POST /api/v1/terraform-provider-versions/01KAAAAAAAAAAAAAAAAAAAAAAA/publish" through B
    Then it answers a 404 problem "not-found"

  # A revoked version stays listed and readable, and its number is never
  # used again. The provider then names the PUBLISHED version published
  # last, C379's fallback.
  # ref: report 15 § 10.2; decision 0014 § "Provider versions"; C379
  @op:terraformProviderVersionRevoke @case:success
  Scenario: A publisher revokes a published version
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the provider file "sums" holds 'no archive\n'
    And the provider file "sig" holds 'bytes no key made'
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.1.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "old"
    And the answer's sha256SumsUploadURL is kept as the upload "oldSums"
    And the answer's sha256SumsSigUploadURL is kept as the upload "oldSig"
    And the provider file "sums" put at the upload "oldSums" answers a status below 300
    And the provider file "sig" put at the upload "oldSig" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{old}/publish" through A
    And it answers 200
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    And it answers 201
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    And the provider file "sums" put at the upload "sumsURL" answers a status below 300
    And the provider file "sig" put at the upload "sigURL" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through B
    And it answers 200
    And token "h" sends "GET /api/v1/terraform-providers/widgets" through A
    And the answer's latestVersionNumber is '"1.2.0"'
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/revoke" through A
    Then it answers 200
    And the answer's status is '"REVOKED"'
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through B
    Then the answer's versions lists the provider versions "1.1.0,1.2.0"
    And the answer's latestVersionNumber is '"1.1.0"'
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through A
    Then it answers 200
    And the answer's status is '"REVOKED"'
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    Then it answers a 409 problem "already-exists"

  # ref: decision 0007 § "Roles and the action catalogue"
  @op:terraformProviderVersionRevoke @case:denial
  Scenario: A role that may only revoke revokes, and a reader does not
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the provider file "sums" holds 'no archive\n'
    And the provider file "sig" holds 'bytes no key made'
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    And the provider file "sums" put at the upload "sumsURL" answers a status below 300
    And the provider file "sig" put at the upload "sigURL" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through A
    And it answers 200
    And token "h" sends "POST /api/v1/roles" with '{"name":"Revokers","actions":["SPACE_READ","TERRAFORM_PROVIDER_VERSION_REVOKE"]}' through B
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "POST /api/v1/terraform-provider-versions/{v}/revoke" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_REVOKE"'
    When the noRole key is revokers on the space "legacy"
    And token "m" sends "POST /api/v1/terraform-provider-versions/{v}/revoke" through B
    Then it answers 200
    And the answer's status is '"REVOKED"'

  # Revoking applies to a published version alone, and a revoked one is
  # not published again, Spacelift's answer standing unobserved.
  # ref: decision 0014 § "Provider versions"; C136
  @op:terraformProviderVersionRevoke @case:failure
  Scenario: Revoking a draft, a revoked version or an unknown version is refused
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the provider file "sums" holds 'no archive\n'
    And the provider file "sig" holds 'bytes no key made'
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/revoke" through B
    Then it answers a 409 problem "invalid-state"
    And the provider file "sums" put at the upload "sumsURL" answers a status below 300
    And the provider file "sig" put at the upload "sigURL" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through A
    And it answers 200
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/revoke" through B
    And it answers 200
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/revoke" through A
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through B
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "POST /api/v1/terraform-provider-versions/01KAAAAAAAAAAAAAAAAAAAAAAA/revoke" through A
    Then it answers a 404 problem "not-found"

  # Outside a draft a version's files are fixed: it takes no platform and
  # cannot be deleted, while its description still changes, Spacelift's
  # answer standing unobserved.
  # ref: decision 0014 § "Provider versions"; report 15 § 10.2; C136
  @op:terraformProviderVersionRegisterPlatformV2 @op:terraformProviderVersionDelete @case:failure
  Scenario: A published or revoked version takes no new platform and cannot be deleted
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the provider file "sums" holds 'no archive\n'
    And the provider file "sig" holds 'bytes no key made'
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    And the provider file "sums" put at the upload "sumsURL" answers a status below 300
    And the provider file "sig" put at the upload "sigURL" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through A
    And it answers 200
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":1}' through B
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "DELETE /api/v1/terraform-provider-versions/{v}" through A
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "PUT /api/v1/terraform-provider-versions/{v}" with '{"description":"published"}' through B
    Then it answers 200
    And the answer's description is '"published"'
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/revoke" through A
    And it answers 200
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":1}' through B
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "DELETE /api/v1/terraform-provider-versions/{v}" through A
    Then it answers a 409 problem "invalid-state"
    When token "h" sends "PATCH /api/v1/terraform-provider-versions/{v}" with '{"description":"revoked"}' through B
    Then it answers 200
    And the answer's description is '"revoked"'
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.2.0" through A
    Then the answer's platforms is '[]'
    And the answer's status is '"REVOKED"'

  # Verifying checks "the GPG signature of the SHA256SUMS file, confirm the
  # file contains entries for all registered platform archives and verify
  # their checksums", sets verifiedAt or verificationFailure with the first
  # failure, and never changes the status. It reads no archive, C376's
  # fallback.
  # ref: Spacelift's request docs, "Verify Version"; decision 0014 § "Provider versions"; C376
  @op:terraformProviderVersionVerify @case:success
  Scenario: A publisher verifies a correctly signed version
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And it answers 201
    And the provider archive "linux" holds the binary "terraform-provider-widgets_v1.2.0"
    And the provider file "sums" holds '{linux.sha256}  terraform-provider-widgets_1.2.0_linux_amd64.zip\n'
    And the provider file "sums" signed by the key "release" is the provider file "sig"
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"{releaseID}","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    And the provider file "sums" put at the upload "sumsURL" answers a status below 300
    And the provider file "sig" put at the upload "sigURL" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"amd64","archiveChecksum":"{linux.sha256}","binaryChecksum":"{linux.binary}","archiveSize":{linux.size}}' through A
    And it answers 200
    And the answer's uploadUrl is kept as the upload "linuxURL"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/verify" through B
    Then it answers 200
    And the answer's status is '"DRAFT"'
    And the answer's verificationFailure is 'null'
    And the answer's verifiedAt is a Unix second
    When the provider file "linux" put at the upload "linuxURL" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through A
    And it answers 200
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/verify" through B
    Then it answers 200
    And the answer's status is '"PUBLISHED"'
    And the answer's verificationFailure is 'null'
    And the answer's verifiedAt is a Unix second

  # ref: Spacelift's schema, verificationFailure; report 15 § 10.5; C376
  @op:terraformProviderVersionVerify @case:failure
  Scenario: A version signed by another key, missing an archive line or unknown fails verification
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And a generated signing key is kept as "stranger" with its key ID as "strangerID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And it answers 201
    And the provider archive "linux" holds the binary "terraform-provider-widgets_v1.2.0"
    And the provider file "sums" holds '{linux.sha256}  terraform-provider-widgets_1.2.0_linux_amd64.zip\n'
    And the provider file "sums" signed by the key "stranger" is the provider file "strangerSig"
    And the provider file "sums" signed by the key "release" is the provider file "sig"
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"{releaseID}","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{strangerSig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{strangerSig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "other"
    And the answer's sha256SumsUploadURL is kept as the upload "otherSums"
    And the answer's sha256SumsSigUploadURL is kept as the upload "otherSig"
    And the provider file "sums" put at the upload "otherSums" answers a status below 300
    And the provider file "strangerSig" put at the upload "otherSig" answers a status below 300
    When token "h" sends "POST /api/v1/terraform-provider-versions/{other}/verify" through B
    Then it answers 200
    And the answer's status is '"DRAFT"'
    And the answer's verificationFailure is not empty
    And the answer's verifiedAt is 'null'
    When token "h" sends "POST /api/v1/terraform-provider-versions/{other}/publish" through A
    Then it answers 200
    Given token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.3.0","protocolVersions":["6.0"],"signingKeyId":"{releaseID}","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    And it answers 201
    And the answer's provider version is kept as "unlisted"
    And the answer's sha256SumsUploadURL is kept as the upload "unlistedSums"
    And the answer's sha256SumsSigUploadURL is kept as the upload "unlistedSig"
    And the provider file "sums" put at the upload "unlistedSums" answers a status below 300
    And the provider file "sig" put at the upload "unlistedSig" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{unlisted}/register-platform" with '{"os":"darwin","architecture":"arm64","archiveChecksum":"{64 × c}","binaryChecksum":"{64 × d}","archiveSize":1}' through A
    And it answers 200
    When token "h" sends "POST /api/v1/terraform-provider-versions/{unlisted}/verify" through B
    Then it answers 200
    And the answer's verificationFailure names "terraform-provider-widgets_1.3.0_darwin_arm64.zip"
    And the answer's verifiedAt is 'null'
    Given token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.4.0","protocolVersions":["6.0"],"signingKeyId":"{releaseID}","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "nosums"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{nosums}/verify" through B
    Then it answers 200
    And the answer's verificationFailure names "SHA256SUMS"
    And the answer's status is '"DRAFT"'
    When token "h" sends "POST /api/v1/terraform-provider-versions/01KAAAAAAAAAAAAAAAAAAAAAAA/verify" through A
    Then it answers a 404 problem "not-found"

  # No action of Spacelift's names verification; C138's fallback gates it
  # with TERRAFORM_PROVIDER_VERSION_UPDATE.
  # ref: report 15 § 10.7; decision 0007 § "Roles and the action catalogue"; C138
  @op:terraformProviderVersionVerify @case:denial
  Scenario: A role holding only the verifying action verifies, and a reader does not
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{64 × a}","signatureFileSHA":"{64 × b}","shaSumsFileSize":1,"signatureFileSize":1}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And token "h" sends "POST /api/v1/roles" with '{"name":"Others","actions":["SPACE_READ","TERRAFORM_PROVIDER_VERSION_CREATE","TERRAFORM_PROVIDER_VERSION_DELETE","TERRAFORM_PROVIDER_VERSION_PUBLISH","TERRAFORM_PROVIDER_VERSION_REVOKE","TERRAFORM_PROVIDER_VERSION_REGISTER_PLATFORM"]}' through B
    And token "h" sends "POST /api/v1/roles" with '{"name":"Verifiers","actions":["SPACE_READ","TERRAFORM_PROVIDER_VERSION_UPDATE"]}' through A
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "POST /api/v1/terraform-provider-versions/{v}/verify" through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_UPDATE"'
    When the noRole key is others on the space "legacy"
    And token "m" sends "POST /api/v1/terraform-provider-versions/{v}/verify" through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_UPDATE"'
    When the noRole key is verifiers on the space "legacy"
    And token "m" sends "POST /api/v1/terraform-provider-versions/{v}/verify" through A
    Then it answers 200
    And the answer's status is '"DRAFT"'

  # Deleting a provider deletes its versions whatever their status, with
  # their platforms and files, and frees their numbers: C374's fallback.
  # ref: decision 0014 § "Storage"; C374
  @op:terraformProviderDelete @case:success
  Scenario: Deleting a provider that has published versions
    Given token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And it answers 201
    And the GPG key fixture "subkey-signs" is kept as "subkey"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{subkey}"}' through A
    And it answers 201
    And the provider file "sums" holds 'no archive\n'
    And the provider file "sig" holds 'bytes no key made'
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.1.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "revoked"
    And the answer's sha256SumsUploadURL is kept as the upload "revokedSums"
    And the answer's sha256SumsSigUploadURL is kept as the upload "revokedSig"
    And the provider file "sums" put at the upload "revokedSums" answers a status below 300
    And the provider file "sig" put at the upload "revokedSig" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{revoked}/publish" through A
    And it answers 200
    And token "h" sends "POST /api/v1/terraform-provider-versions/{revoked}/revoke" through B
    And it answers 200
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    And it answers 201
    And the answer's provider version is kept as "published"
    And the answer's sha256SumsUploadURL is kept as the upload "publishedSums"
    And the answer's sha256SumsSigUploadURL is kept as the upload "publishedSig"
    And the provider file "sums" put at the upload "publishedSums" answers a status below 300
    And the provider file "sig" put at the upload "publishedSig" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{published}/publish" through A
    And it answers 200
    When token "h" sends "DELETE /api/v1/terraform-providers/widgets" through B
    Then it answers 200
    And the answer's deleted is 'true'
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["6.0"],"signingKeyId":"B50361E549F7E95C","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through B
    Then it answers 201
    And the answer's provider version is kept as "again"
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through A
    Then the answer's versions lists the provider versions "1.2.0"
    And the answer has no member "latestVersionNumber"

  # One artifact of a version is read through a signed URL, for "Temporary
  # presigned URL for downloading the artifact.", which is not limited to
  # what the registry protocol serves: a revoked version's files stay
  # readable to a reader of the provider.
  # ref: report 15 § 10.2; decision 0014 § "Signed file URLs"
  @objectstore @op:terraformProviderVersionArtifactDownloadUrl @case:success
  Scenario: A reader downloads an artifact of a published and of a revoked version
    Given a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/artifact-download-url?filename=terraform-provider-widgets_1.1.0_linux_amd64.zip" through B
    Then it answers 200
    And the answer is an object store URL that serves the provider file "1.1.0 linux amd64"
    When token "m" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/artifact-download-url?filename=terraform-provider-widgets_1.1.0_SHA256SUMS" through A
    Then the answer is an object store URL that serves the provider file "1.1.0 sums"
    When token "m" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/artifact-download-url?filename=terraform-provider-widgets_1.1.0_SHA256SUMS.sig" through B
    Then the answer is an object store URL that serves the provider file "1.1.0 sig"
    Given token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/revoke" through A
    When token "m" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/artifact-download-url?filename=terraform-provider-widgets_1.1.0_linux_amd64.zip" through B
    Then it answers 200
    And the answer is an object store URL that serves the provider file "1.1.0 linux amd64"

  @op:terraformProviderVersionArtifactDownloadUrl @case:denial
  Scenario: A caller who cannot read the provider's space gets no artifact URL
    Given the otherAccount key is exchanged through B for token "s"
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Apart","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "apart"
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"{apart}"}' through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/artifact-download-url?filename=terraform-provider-widgets_1.1.0_SHA256SUMS" through B
    Then it answers a 404 problem "not-found"
    When token "s" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/artifact-download-url?filename=terraform-provider-widgets_1.1.0_SHA256SUMS" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/artifact-download-url?filename=terraform-provider-widgets_1.1.0_SHA256SUMS" through A
    Then it answers 200

  @op:terraformProviderVersionArtifactDownloadUrl @case:failure
  Scenario: An artifact the version does not list, or no file name, is refused
    Given a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And token "h" drafts the version "1.2.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    When token "h" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/artifact-download-url?filename=terraform-provider-widgets_1.1.0_windows_amd64.zip" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/terraform-provider-versions/{v1.2.0}/artifact-download-url?filename=terraform-provider-widgets_1.2.0_SHA256SUMS" through B
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/artifact-download-url" through A
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "#/query/filename"
    When token "h" sends "GET /api/v1/terraform-provider-versions/01KAAAAAAAAAAAAAAAAAAAAAAA/artifact-download-url?filename=x" through B
    Then it answers a 404 problem "not-found"

  # Each file is typed by its path alone, and named by its last path
  # element. An upload replaces the version's whole documentation, and
  # every status takes one: publishing fixes the files a provider installs,
  # and its documentation is not one of them.
  # ref: decision 0014 § "Documentation"; C137; report 15 § 10.6
  @op:terraformProviderVersionUploadDocs @case:success
  Scenario: A publisher uploads a version's documentation and reads it classified
    Given a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" drafts the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And the documentation archive "docs" holds in its directory "docs" the files:
      | index.md               | # Widgets\n |
      | resources/widget.md    | # widget\n  |
      | data-sources/widget.md | # widgets\n |
      | guides/start.md        | # Café\n    |
    And the documentation archive "one" holds the files:
      | index.md | # Second\n |
    And the documentation archive "plain" holds the files:
      | README.md | # Readme\n |
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.1.0" through B
    Then the answer's docs lists 0 files
    And the answer's docs.overviewContent is '""'
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{docs}"}' through A
    Then it answers 200
    And the answer's status is '"DRAFT"'
    And the answer's docs lists in the directory "docs" the files:
      | data-sources/widget.md | widget.md | DATA_SOURCE |
      | guides/start.md        | start.md  | UNKNOWN     |
      | index.md               | index.md  | OVERVIEW    |
      | resources/widget.md    | widget.md | RESOURCE    |
    And the answer's docs.overviewContent is '"# Widgets\n"'
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.1.0" through B
    Then the answer's docs lists 4 files
    And the answer's docs.overviewContent is '"# Widgets\n"'
    When token "h" sends "GET /api/v1/terraform-providers/widgets" through B
    Then it answers 200
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{one}"}' through B
    Then it answers 200
    And the answer's docs lists the files:
      | index.md | index.md | OVERVIEW |
    And the answer's docs.overviewContent is '"# Second\n"'
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/publish" through A
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{plain}"}' through A
    Then it answers 200
    And the answer's status is '"PUBLISHED"'
    And the answer's docs lists the files:
      | README.md | README.md | UNKNOWN |
    And the answer's docs.overviewContent is '""'
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/revoke" through B
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{docs}"}' through B
    Then it answers 200
    And the answer's status is '"REVOKED"'
    And the answer's docs lists 4 files

  # The upload's body is bounded by registry.providers.max_docs_size, 10 MiB
  # decoded, whatever server.max_body_bytes, 1 MiB, is.
  # ref: decision 0014 § "Settings"
  @op:terraformProviderVersionUploadDocs @case:failure
  Scenario: A documentation archive of several megabytes is accepted and one over the limit is not
    Given a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" drafts the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And the documentation archive "large" holds 3 files of 921600 bytes
    And the documentation archive "over" is 10485761 bytes that are no archive
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{large}"}' through A
    Then it answers 200
    And the answer's docs lists 3 files
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{over}"}' through B
    Then it answers a 413 problem "payload-too-large"
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.1.0" through B
    Then the answer's docs lists 3 files

  # Nothing is stored before the whole archive has passed, so a refusal
  # leaves the documentation the version had.
  # ref: decision 0014 § "Settings"
  @op:terraformProviderVersionUploadDocs @case:failure
  Scenario: A malformed, oversized or unsafe documentation archive is refused and nothing is stored
    Given a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" drafts the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And the documentation archive "largest" holds 1 file of 1048576 bytes named "index.md"
    And the documentation archive "most" holds 1000 files of 1 bytes
    And the documentation archive "many" holds 1001 files of 1 bytes
    And the documentation archive "large" holds 1 file of 1048577 bytes named "large.md"
    And the documentation archive "plain" is 64 bytes that are no archive
    And the documentation archive "outside" holds the files:
      | ../outside.md | x |
    And the documentation archive "link" holds the symbolic link "link.md" to "index.md"
    And the documentation archive "twice" holds the files:
      | index.md | one |
      | index.md | two |
    And the documentation archive "latin" holds "latin.md", which is not UTF-8
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{largest}"}' through A
    Then it answers 200
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{most}"}' through B
    Then it answers 200
    And the answer's docs lists 1000 files
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"not base64!"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/archive"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{plain}"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/archive"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{many}"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/archive"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{large}"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/archive"
    And the problem's detail names 'large.md'
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{outside}"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/archive"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{link}"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/archive"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{twice}"}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/archive"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{latin}"}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/archive"
    And the problem's detail names 'latin.md'
    When token "h" sends "POST /api/v1/terraform-provider-versions/01KAAAAAAAAAAAAAAAAAAAAAAA/upload-docs" with '{"archive":"{most}"}' through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/terraform-providers/widgets/version?number=1.1.0" through A
    Then the answer's docs lists 1000 files

  # The action that updates a version uploads its documentation: the
  # catalogue names none for the upload.
  # ref: decision 0007 § "Roles and the action catalogue"; C138; DV-084
  @op:terraformProviderVersionUploadDocs @case:denial
  Scenario: A role holding only the documenting action uploads documentation, and a reader does not
    Given a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Apart","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "apart"
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"closed","space":"{apart}"}' through A
    And token "h" drafts the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And token "h" drafts the version "2.1.0" of the provider "closed" for "linux/amd64" signed by the key "release" through A
    And token "h" sends "POST /api/v1/roles" with '{"name":"Documenters","actions":["SPACE_READ","TERRAFORM_PROVIDER_VERSION_UPDATE"]}' through B
    And the documentation archive "docs" holds the files:
      | index.md | # Widgets\n |
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{docs}"}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"TERRAFORM_PROVIDER_VERSION_UPDATE"'
    When token "m" sends "POST /api/v1/terraform-provider-versions/{v2.1.0}/upload-docs" with '{"archive":"{docs}"}' through B
    Then it answers a 404 problem "not-found"
    When the noRole key is documenters on the space "legacy"
    And token "m" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{docs}"}' through B
    Then it answers 200
    And the answer's docs lists 1 files

  # ref: report 15 § 10.6
  @op:terraformProviderVersionDocsContent @case:success
  Scenario: A reader reads one documentation file by its key
    Given a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" drafts the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And the documentation archive "docs" holds in its directory "docs" the files:
      | resources/widget.md | # widget\n |
      | guides/start.md     | # Café\n   |
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{docs}"}' through A
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/docs/content?key=docs%2Fresources%2Fwidget.md" through A
    Then the answer is the documentation file "resources/widget.md" in the directory "docs" of the archive "docs"
    When token "m" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/docs/content?key=docs%2Fguides%2Fstart.md" through B
    Then the answer is the documentation file "guides/start.md" in the directory "docs" of the archive "docs"

  # ref: DV-084
  @op:terraformProviderVersionDocsContent @case:denial
  Scenario: A caller who cannot read the provider's space reads no documentation file
    Given the otherAccount key is exchanged through B for token "s"
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Apart","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "apart"
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"{apart}"}' through A
    And token "h" drafts the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And the documentation archive "docs" holds the files:
      | index.md | # Widgets\n |
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{docs}"}' through A
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/docs/content?key=index.md" through B
    Then it answers a 404 problem "not-found"
    When token "s" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/docs/content?key=index.md" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/docs/content?key=index.md" through B
    Then the answer is the documentation file "index.md" of the archive "docs"

  # ref: C137
  @op:terraformProviderVersionDocsContent @case:failure
  Scenario: A documentation file that does not exist, or no key, is refused
    Given a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" drafts the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And the documentation archive "docs" holds the files:
      | index.md | # Widgets\n |
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/upload-docs" with '{"archive":"{docs}"}' through A
    When token "h" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/docs/content?key=other.md" through A
    Then it answers a 404 problem "not-found"
    When token "h" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/docs/content" through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "#/query/key"
    When token "h" sends "GET /api/v1/terraform-provider-versions/01KAAAAAAAAAAAAAAAAAAAAAAA/docs/content?key=index.md" through B
    Then it answers a 404 problem "not-found"

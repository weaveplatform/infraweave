@postgres @objectstore
Feature: Publishing and installing a Terraform provider
  A publisher registers a GPG key's public half, creates a provider and a
  draft version of it, uploads the checksum file, its signature and an
  archive per platform, verifies, describes and publishes the version. The
  requests are those of Spacelift's own publishing client, in its order.
  terraform init and tofu init then install the provider from
  <host>/<account>/<type>, verify its signature with the key the registry
  hands them and record its checksum in the lock file.
  ref: decision 0014 § "Verification"; report 15 § 10.3

  Background:
    Given two infraweave servers, A and B, on one database, behind the registry's HTTPS front
    And the accountAdmin key is exchanged through A for token "h"

  # A public provider needs no credential, and a revoked version is not
  # listed, so a tool that requires it finds none.
  # ref: C135; DV-053
  @op:gpgKeyCreate @op:terraformProviderCreate @op:terraformProviderVersionCreate @op:terraformProviderVersionRegisterPlatformV2 @op:terraformProviderVersionVerify @op:terraformProviderVersionUpdate @op:terraformProviderVersionUploadDocs @op:terraformProviderVersionPublish @op:terraformProviderSetVisibility @op:terraformProviderVersionRevoke @op:registryProviderVersions @op:registryProviderDownload @case:success
  Scenario Outline: A signed provider is published, installed with a key token, installed as a public provider and refused once revoked
    Given the provider archive "zip" holds the stand-in provider for the tools' platform as "terraform-provider-widgets_v1.2.0"
    And the provider file "sums" holds '{zip.sha256}  terraform-provider-widgets_1.2.0_linux_{zip.arch}.zip\n'
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And the provider file "sums" signed by the key "release" is the provider file "sig"
    And the documentation archive "docs" holds in its directory "docs" the files:
      | index.md            | # Widgets\n |
      | resources/widget.md | # widget\n  |
    And the noRole key is space-reader on the space "legacy"
    When token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    Then it answers 201
    When token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through B
    Then it answers 201
    When token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["5.0"],"signingKeyId":"{releaseID}","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    Then it answers 201
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    And the provider file "sums" put at the upload "sumsURL" answers a status below 300
    And the provider file "sig" put at the upload "sigURL" answers a status below 300
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"{zip.arch}","archiveChecksum":"{zip.sha256}","binaryChecksum":"{zip.binary}","archiveSize":{zip.size}}' through B
    Then it answers 200
    And the answer's uploadUrl is kept as the upload "zipURL"
    And the provider file "zip" put at the upload "zipURL" answers a status below 300
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/verify" through A
    Then it answers 200
    And the answer's verifiedAt is a Unix second
    And the answer's verificationFailure is 'null'
    When token "h" sends "PUT /api/v1/terraform-provider-versions/{v}" with '{"description":"Adds widgets."}' through B
    Then it answers 200
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/upload-docs" with '{"archive":"{docs}"}' through A
    Then it answers 200
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through B
    Then it answers 200
    And the answer's status is '"PUBLISHED"'
    And the answer's description is '"Adds widgets."'
    And the answer's docs.overviewContent is '"# Widgets\n"'
    When <tool> init of the provider "acme/widgets" version "1.2.0" with the API key token of the noRole key, in the workspace "keyed", exits 0
    Then the workspace "keyed" installed the provider "acme/widgets" version "1.2.0" from the archive "zip"
    When token "h" sends "POST /api/v1/terraform-providers/widgets/set-visibility" with '{"public":true}' through A
    Then it answers 200
    When <tool> init of the provider "acme/widgets" version "1.2.0" with no credential, in the workspace "public", exits 0
    Then the workspace "public" installed the provider "acme/widgets" version "1.2.0" from the archive "zip"
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/revoke" through B
    Then it answers 200
    When <tool> init of the provider "acme/widgets" version "1.2.0" with the API key token of the noRole key, in the workspace "revoked", exits 1
    Then the workspace "revoked" installed no provider, and its output names "acme/widgets"

    @terraform
    Examples: Terraform
      | tool      |
      | terraform |

    @tofu
    Examples: OpenTofu
      | tool |
      | tofu |

  # Publishing checks the files against their declared checksums and not the
  # signature, which verification reports and the tool refuses.
  # ref: decision 0014 § "Provider versions"; report 15 § 10.5; C376
  @op:terraformProviderVersionVerify @op:terraformProviderVersionPublish @op:registryProviderDownload @case:failure
  Scenario Outline: A provider whose checksums another key signed is published and refused by the tool
    Given the provider archive "zip" holds the stand-in provider for the tools' platform as "terraform-provider-widgets_v1.2.0"
    And the provider file "sums" holds '{zip.sha256}  terraform-provider-widgets_1.2.0_linux_{zip.arch}.zip\n'
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And a generated signing key is kept as "other" with its key ID as "otherID"
    And the provider file "sums" signed by the key "other" is the provider file "sig"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through B
    And token "h" sends "POST /api/v1/terraform-provider-versions" with '{"provider":"widgets","input":{"number":"1.2.0","protocolVersions":["5.0"],"signingKeyId":"{releaseID}","shaSumsFileSHA":"{sums.sha256}","signatureFileSHA":"{sig.sha256}","shaSumsFileSize":{sums.size},"signatureFileSize":{sig.size}}}' through A
    And it answers 201
    And the answer's provider version is kept as "v"
    And the answer's sha256SumsUploadURL is kept as the upload "sumsURL"
    And the answer's sha256SumsSigUploadURL is kept as the upload "sigURL"
    And the provider file "sums" put at the upload "sumsURL" answers a status below 300
    And the provider file "sig" put at the upload "sigURL" answers a status below 300
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v}/register-platform" with '{"os":"linux","architecture":"{zip.arch}","archiveChecksum":"{zip.sha256}","binaryChecksum":"{zip.binary}","archiveSize":{zip.size}}' through B
    And the answer's uploadUrl is kept as the upload "zipURL"
    And the provider file "zip" put at the upload "zipURL" answers a status below 300
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/verify" through A
    Then it answers 200
    And the answer's verificationFailure is not empty
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v}/publish" through B
    Then it answers 200
    And the answer's status is '"PUBLISHED"'
    When <tool> init of the provider "acme/widgets" version "1.2.0" with the API key token of the accountAdmin key, in the workspace "unsigned", exits 1
    Then the workspace "unsigned" installed no provider, and its output names "acme/widgets"

    @terraform
    Examples: Terraform
      | tool      |
      | terraform |

    @tofu
    Examples: OpenTofu
      | tool |
      | tofu |

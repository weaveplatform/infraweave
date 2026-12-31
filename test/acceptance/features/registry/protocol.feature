@postgres @objectstore
Feature: The module and provider registry protocols
  Terraform and OpenTofu find the installation's module registry through
  GET /.well-known/terraform.json, served before authentication, and
  install a module version from /registry/modules/v1/. A module's
  address is <host>/<account>/<name>/<provider>; the acme account's
  module terraform-aws-vpc is acme/vpc/aws. versions lists the ACTIVE
  versions that are not yanked, in ascending order, to a caller who reads
  the module's space, and an empty list to every other caller, never 401
  or 404. download answers 204 with X-Terraform-Get, a signed URL of the
  version's archive, for an ACTIVE version, a yanked one included, and
  404 page not found to a caller who may not read the module. A provider's
  address is <host>/<account>/<type>, served from /registry/providers/v1/:
  versions lists the PUBLISHED versions and download answers a platform's
  package to a caller who reads the provider's space, 401 unauthorized to
  one with no credential and 404 not found to every other. Every protocol
  answer a scenario receives is checked against api/registry.openapi.yaml.
  ref: decision 0014
  ref: decision 0003

  @op:registryDiscovery @case:success
  Scenario: A client with no credential discovers the module registry
    Given two infraweave servers, A and B, on one database
    When the registry is asked "GET /.well-known/terraform.json" with no credential through A
    Then the protocol answers 200 as "application/json" with the body '{"login.v1":{"authz":"http://infraweave.test/terraform-login","client":"terraform-cli","grant_types":["authz_code"],"token":"http://infraweave.test/terraform/token"},"modules.v1":"http://infraweave.test/registry/modules/v1/","providers.v1":"http://infraweave.test/registry/providers/v1/"}'
    And the answer's Cache-Control header is "no-cache, no-store"
    When the registry is asked "GET /.well-known/terraform.json" with no credential through B
    Then the protocol answers 200 as "application/json" with the body '{"login.v1":{"authz":"http://infraweave.test/terraform-login","client":"terraform-cli","grant_types":["authz_code"],"token":"http://infraweave.test/terraform/token"},"modules.v1":"http://infraweave.test/registry/modules/v1/","providers.v1":"http://infraweave.test/registry/providers/v1/"}'

  # Every value is absolute and built from server.public_url, the form
  # Spacelift's discovery host serves; client, grant_types and the paths
  # are as observed on Spacelift.
  # ref: decision 0014 § "Host and discovery"
  # ref: report 15 § 9.2
  @op:registryDiscovery @case:success
  Scenario: A client with no credential discovers the login service
    Given two infraweave servers, A and B, on one database
    When the registry is asked "GET /.well-known/terraform.json" with no credential through B
    Then the protocol answers 200 as "application/json" with the body '{"login.v1":{"authz":"http://infraweave.test/terraform-login","client":"terraform-cli","grant_types":["authz_code"],"token":"http://infraweave.test/terraform/token"},"modules.v1":"http://infraweave.test/registry/modules/v1/","providers.v1":"http://infraweave.test/registry/providers/v1/"}'
    And the answer's Cache-Control header is "no-cache, no-store"

  @vcs @op:registryModuleVersions @case:success
  Scenario: A reader's API key token lists a module's active, unyanked versions in ascending order
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the head of "main" of "terraform-aws-vpc" is kept as "bare"
    And a commit to "main" of "terraform-aws-vpc" writing "network/main.tf":
      """
      terraform {}
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through A
    And it answers 201
    And token "h" releases the versions "0.1.0, 0.5.0, 0.1.1-rc1, 2.0.0, 0.3.0" of "terraform-aws-vpc" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{v2.0.0}/yank" with '{"note":"Leaks a bucket."}' through B
    And it answers 200
    And the version "v0.3.0" of "terraform-aws-vpc" is put back to PENDING
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.4.0","commitSha":"{bare}"}' through A
    And the answer's id is kept as the version "failed"
    And token "h" eventually reads the version "failed" of "terraform-aws-vpc" as "FAILED" through B
    And token "h" counts the account's sessions through A as "before"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the accountAdmin key through A
    Then the protocol lists the versions "0.1.0, 0.1.1-rc1, 0.5.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the accountAdmin key through A
    Then the protocol lists the versions "0.1.0, 0.1.1-rc1, 0.5.0" of "acme/vpc/aws"
    And token "h" counts one session more than "before" through A

  @vcs @op:registryModuleVersions @case:denial
  Scenario: Every caller who may not read a module is listed none of its versions, and none is challenged
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "0.1.0" of "terraform-aws-vpc" through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the accountAdmin key through B
    Then the protocol lists the versions "0.1.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with no credential through B
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    And the answer carries no WWW-Authenticate header
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with a bearer that is no credential through A
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    And the answer carries no WWW-Authenticate header
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the noRole key through B
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    And the answer carries no WWW-Authenticate header
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the otherAccount key through A
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    And the answer carries no WWW-Authenticate header
    When the registry is asked "GET /registry/modules/v1/acme/nothing/aws/versions" with the API key token of the accountAdmin key through B
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/nothing/aws","versions":[]}]}'
    And the answer carries no WWW-Authenticate header
    When the registry is asked "GET /registry/modules/v1/nobody/vpc/aws/versions" with the API key token of the accountAdmin key through A
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"nobody/vpc/aws","versions":[]}]}'
    And the answer carries no WWW-Authenticate header

  @vcs @op:registryModuleDownload @case:success
  Scenario: A reader downloads an active version, yanked or not, through a signed URL of its archive
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={v1.0.0}" through B
    Then the answer's downloadLink is 'null'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through A
    Then the protocol answers 204
    And the answer's X-Terraform-Get is a signed URL of the archive of the version "v1.0.0", living 600 seconds
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={v1.0.0}" through A
    Then the answer's downloadLink is 'null'
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{v1.0.0}/yank" with '{"note":"Leaks a bucket."}' through B
    And it answers 200
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through B
    Then the protocol answers 204
    And the answer's X-Terraform-Get is a signed URL of the archive of the version "v1.0.0", living 600 seconds

  @vcs @op:registryModuleDownload @case:success
  Scenario: A download's signed URL lives registry.download.url_ttl
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, with the settings '{"registry":{"download":{"url_ttl":"5m"}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through B
    Then the protocol answers 204
    And the answer's X-Terraform-Get is a signed URL of the archive of the version "v1.0.0", living 300 seconds

  @vcs @op:registryModuleDownload @case:denial
  Scenario: A caller who may not read a module downloads none of its versions
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with no credential through A
    Then the protocol answers 404 as "text/plain" with the body '404 page not found'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with a bearer that is no credential through B
    Then the protocol answers 404 as "text/plain" with the body '404 page not found'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the noRole key through A
    Then the protocol answers 404 as "text/plain" with the body '404 page not found'

  @vcs @op:registryModuleDownload @case:failure
  Scenario: A failed version and a pending one do not download
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the head of "main" of "terraform-aws-vpc" is kept as "bare"
    And a commit to "main" of "terraform-aws-vpc" writing "network/main.tf":
      """
      terraform {}
      """
    And token "h" sends "POST /api/v1/modules" with '{"provider":"GIT","repository":"terraform-aws-vpc","repositoryURL":"{terraform-aws-vpc.url}","updateInput":{"branch":"main","space":"{top}","projectRoot":"network"}}' through A
    And it answers 201
    And token "h" releases the versions "0.3.0" of "terraform-aws-vpc" through A
    And the version "v0.3.0" of "terraform-aws-vpc" is put back to PENDING
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions" with '{"version":"0.4.0","commitSha":"{bare}"}' through A
    And the answer's id is kept as the version "failed"
    And token "h" eventually reads the version "failed" of "terraform-aws-vpc" as "FAILED" through B
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/0.4.0/download" with the API key token of the accountAdmin key through A
    Then the protocol answers 404 as "text/plain" with the body '404 page not found'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/0.3.0/download" with the API key token of the accountAdmin key through B
    Then the protocol answers 404 as "text/plain" with the body '404 page not found'

  @vcs @op:registryModuleDownload @case:failure
  Scenario Outline: A download's version segment is read leniently
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/<segment>/download" with the API key token of the accountAdmin key through B
    Then the protocol answers <status> with <answer>

    Examples:
      | segment | status | answer                                        |
      | 1.0     | 204    | the archive of the version "v1.0.0"           |
      | v1.0.0  | 204    | the archive of the version "v1.0.0"           |
      | 7.7.7   | 404    | the text '404 page not found'                 |
      | abc     | 400    | the text 'invalid module version: "abc"'      |

  @vcs @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario: A session token lists and downloads a module's version
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through B for token "n"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "h" through B
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with token "h" through A
    Then the protocol answers 204 with the archive of the version "v1.0.0"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "n" through A
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with token "n" through B
    Then the protocol answers 404 with the text '404 page not found'
    Given the accountAdmin key is exchanged through A for token "other"
    And token "other" sends "DELETE /api/v1/sessions" through A
    And it answers 200
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "h" through A
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    And the answer carries no WWW-Authenticate header
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with token "h" through A
    Then the protocol answers 404 with the text '404 page not found'

  @vcs @docker @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario: A run's token reads the registry and the API while the run works
    Given the release indexes serve the recorded fixtures
    And a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And the head of "main" of "infra" is kept as "seed"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "legacy" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
    And token "h" sends "DELETE /api/v1/stacks/infra?destroyResources=true" through A
    And it answers 200
    And token "h" sends "GET /api/v1/stacks/infra/runs" through B
    And the answer's first run names "destroy"
    And token "h" eventually reads the run "destroy" in the state "READY" through A
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    And the answer assigns the run "destroy", its run token kept as "rt"
    And token "rt" sends "GET /worker/v1/runs/{destroy}/spec" through A
    And the specification's sealed part opens with the key of "csr" to an in-run API token, kept as "it"
    And token "rt" sends "POST /worker/v1/runs/{destroy}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
    And it answers 200
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "it" through A
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with token "it" through B
    Then the protocol answers 204 with the archive of the version "v1.0.0"
    When token "it" sends "GET /api/v1/stacks/infra" through A
    Then it answers 200
    When token "it" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers 200
    Given token "rt" sends "POST /worker/v1/runs/{destroy}/reports" with '{"event":"succeeded","state":"INITIALIZING","stateVersion":4}' through A
    And the answer's state is '"PLANNING"'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "it" through B
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with token "it" through A
    Then the protocol answers 204 with the archive of the version "v1.0.0"
    When token "it" sends "GET /api/v1/stacks/infra" through B
    Then it answers 200
    When token "it" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then it answers 200
    Given token "rt" sends "POST /worker/v1/runs/{destroy}/reports" with '{"event":"succeeded","state":"PLANNING","stateVersion":5,"delta":{"add":0,"change":0,"delete":0,"import":0,"outputs":false}}' through B
    And the answer's state is '"DESTROYING"'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "it" through A
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with token "it" through B
    Then the protocol answers 204 with the archive of the version "v1.0.0"
    When token "it" sends "GET /api/v1/stacks/infra" through A
    Then it answers 200
    When token "it" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers 200
    Given token "rt" sends "POST /worker/v1/runs/{destroy}/reports" with '{"event":"succeeded","state":"DESTROYING","stateVersion":6}' through B
    And the answer's action is '"exit"'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "it" through A
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with token "it" through B
    Then the protocol answers 404 with the text '404 page not found'
    When token "it" sends "GET /api/v1/stacks/infra" through A
    Then it answers a 401 problem "unauthenticated"
    When token "it" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then it answers a 401 problem "unauthenticated"

  @op:registryModuleVersions @op:registryModuleDownload @op:registryDiscovery @case:denial
  Scenario: With modules switched off for the installation, the protocol refuses a reader in plain text
    Given the installation switches off the features "modules"
    And two infraweave servers, A and B, on one database
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the accountAdmin key through A
    Then the protocol answers 403 as "text/plain" with the body 'feature disabled'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through B
    Then the protocol answers 403 as "text/plain" with the body 'feature disabled'
    When the registry is asked "GET /.well-known/terraform.json" with the API key token of the accountAdmin key through A
    Then the protocol answers 200 as "application/json"

  @vcs @op:registryModuleVersions @op:registryModuleDownload @op:registryDiscovery @case:success
  Scenario: An organization on the Free tier with billing on is served the protocol
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through B for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "op" gives the accountAdmin organization the tier "Free" through A
    And token "op" turns billing on through A
    And the tier read through A with token "h" is the tier "Free" as token "op" reads it through A
    And the tier read through B with token "h" is the tier "Free" as token "op" reads it through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the accountAdmin key through B
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through A
    Then the protocol answers 204 with the archive of the version "v1.0.0"
    When the registry is asked "GET /.well-known/terraform.json" with no credential through B
    Then the protocol answers 200 as "application/json"

  @vcs @op:registryModuleVersions @op:registryModuleDownload @op:registryDiscovery @case:success
  Scenario: An organization on the Free tier with billing off is served the protocol
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, with an operator key
    And the operator key is exchanged through A for token "op"
    And the accountAdmin key is exchanged through B for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "op" gives the accountAdmin organization the tier "Free" through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the accountAdmin key through B
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through A
    Then the protocol answers 204 with the archive of the version "v1.0.0"
    When the registry is asked "GET /.well-known/terraform.json" with no credential through B
    Then the protocol answers 200 as "application/json"

  @vcs @op:registryModuleDownload @op:moduleVersion @op:module @case:success
  Scenario: A download moves the version's lastPulledAt once a minute
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={v1.0.0}" through B
    Then the answer's lastPulledAt is 'null'
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer's lastPulledAt is 'null'
    Given the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through A
    And the protocol answers 204
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={v1.0.0}" through B
    Then the answer's lastPulledAt is a time within the scenario's run
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through A
    Then the answer's lastPulledAt is 'null'
    Given 30 seconds pass for the last pull of the version "v1.0.0"
    And the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through B
    And the protocol answers 204
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={v1.0.0}" through A
    Then the answer's lastPulledAt is where time passing put the version "v1.0.0"
    Given 31 seconds pass for the last pull of the version "v1.0.0"
    And the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through A
    And the protocol answers 204
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={v1.0.0}" through B
    Then the answer's lastPulledAt is a time within the scenario's run
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/versions/{v1.0.0}/yank" with '{"note":"Leaks a bucket."}' through B
    And it answers 200
    And 61 seconds pass for the last pull of the version "v1.0.0"
    And the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through B
    And the protocol answers 204
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc/version?id={v1.0.0}" through A
    Then the answer's lastPulledAt is a time within the scenario's run
    When token "h" sends "GET /api/v1/modules/terraform-aws-vpc" through B
    Then the answer's lastPulledAt is 'null'

  @op:registryModulesNotFound @case:failure
  Scenario Outline: Every other path under the module protocol is not found
    Given two infraweave servers, A and B, on one database
    When the registry is asked "GET <path>" with <credential> through A
    Then the protocol answers 404 as "text/plain" with the body '{"errors":[{"message":"not found"}]}'

    Examples:
      | path                                       | credential                                 |
      | /registry/modules/v1/                      | no credential                              |
      | /registry/modules/v1/                      | the API key token of the accountAdmin key  |
      | /registry/modules/v1/acme                  | no credential                              |
      | /registry/modules/v1/acme                  | the API key token of the accountAdmin key  |
      | /registry/modules/v1/acme/vpc/aws          | no credential                              |
      | /registry/modules/v1/acme/vpc/aws          | the API key token of the accountAdmin key  |
      | /registry/modules/v1/search                | no credential                              |
      | /registry/modules/v1/search                | the API key token of the accountAdmin key  |
      | /registry/modules/v1/acme/vpc/aws/download | no credential                              |
      | /registry/modules/v1/acme/vpc/aws/download | the API key token of the accountAdmin key  |

  # Terraform's login protocol: terraform login and tofu login open
  # /terraform-login in the member's browser with an S256 challenge and a
  # loopback redirect URI. Any program on the member's computer can open it,
  # so a page always asks the member first, even one of a single account,
  # and only their answer sends the browser to the CLI's listener with a
  # single-use code. Spacelift asks for the account and for no confirmation.
  # ref: decision 0006 § "Terraform login"
  # ref: capture C363
  @oidc @op:terraformLoginAuthorize @op:terraformLoginAnswer @case:success
  Scenario: A signed-in member authorizes the CLI
    Given two infraweave servers, A and B, on one database
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    When the browser opens the CLI's Terraform login through A
    Then the page asks "alice" to authorize Terraform for the account "acme", with "acme" selected
    And no Terraform login code was issued
    When the member authorizes the Terraform login through B
    Then the browser is sent to the CLI's listener with the state "s1" and a code

  # The sign-in returns the browser to the request it came from. A session
  # an identity provider signs in works in no account; the page selects the
  # one account that admits the member, through its groups here, and the
  # code redeems in that account.
  @oidc @op:terraformLoginAuthorize @op:terraformLoginAnswer @op:terraformLoginToken @case:success
  Scenario: A member who is not signed in signs in first
    Given two infraweave servers, A and B, on one database, trusting the scenario's OIDC issuers
    And the accountAdmin organization has the OIDC provider "okta" at the in-process issuer, enabled with the admin login "root"
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/managed-user-groups" with '{"groupName":"platform","roleBindings":[{"roleID":"space-reader","spaceID":"legacy"}]}' through A
    And it answers 201
    When the browser opens the CLI's Terraform login through A
    Then the browser is sent to sign in, returning to the Terraform login
    Given the provider "okta" signs in "nora" next with the claims '{"preferred_username":"nora","groups":["platform"]}'
    When the browser starts signing in through the provider "okta" at A with "return_to={terraform-login-return}"
    And the provider sends the browser back to B
    Then the sign-in sends the browser to "{terraform-login}"
    When the browser opens the same Terraform login again through A
    When the member authorizes the Terraform login through A
    Then the browser is sent to the CLI's listener with the state "s1" and a code
    When the CLI redeems the code through B as token "cli"
    Then the token endpoint answers a Terraform CLI token living 36000 seconds

  # The member chooses the account on the page, whichever the browser works
  # in, and the browser keeps working in its own.
  # ref: decision 0006 § "Terraform login"
  @oidc @op:terraformLoginAuthorize @op:terraformLoginAnswer @op:terraformLoginToken @case:success
  Scenario: A member of several accounts chooses one on the page
    Given two infraweave servers, A and B, on one database, trusting the scenario's OIDC issuers
    And the accountAdmin organization has the OIDC provider "okta" at the in-process issuer, enabled with the admin login "root"
    And the member "nora" is invited to the accountAdmin and otherAccount accounts
    And the provider "okta" signs in "nora" next with the claims '{"preferred_username":"nora","groups":[]}'
    And the browser signs in through the provider "okta" at A
    When the browser opens the CLI's Terraform login through B
    Then the page asks "nora" to authorize Terraform for the accounts "acme,acme-dev", with none selected
    When the browser switches to the otherAccount account through A
    And the browser opens the same Terraform login again through B
    Then the page asks "nora" to authorize Terraform for the accounts "acme,acme-dev", with "acme-dev" selected
    When the member authorizes the Terraform login for the accountAdmin account through A
    Then the browser is sent to the CLI's listener with the state "s1" and a code
    When the CLI redeems the code through B as token "cli"
    Then token "cli" stands for a session of the accountAdmin account
    When the browser opens the same Terraform login again through A
    Then the page asks "nora" to authorize Terraform for the accounts "acme,acme-dev", with "acme-dev" selected

  # A cancelled login stays on the server's page: the CLI has no answer for
  # one and waits on until it is stopped.
  # ref: decision 0006 § "Terraform login"
  @oidc @op:terraformLoginAnswer @case:success
  Scenario: A member cancels the login
    Given two infraweave servers, A and B, on one database
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the browser opens the CLI's Terraform login through A
    When the member cancels the Terraform login through B
    Then the Terraform login answers 200 with a page saying "press Ctrl+C" and no code

  # Another site cannot answer for the member, and an account that does not
  # admit them is refused whatever the form holds.
  # ref: decision 0006 § "Terraform login"
  @oidc @op:terraformLoginAnswer @case:denial
  Scenario: Only the member authorizes a login, and only for their accounts
    Given two infraweave servers, A and B, on one database
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the browser opens the CLI's Terraform login through A
    When another site answers the Terraform login for the member through A
    Then the Terraform login answers 403 with a page saying "did not come from the page" and no code
    When the member authorizes the Terraform login for the otherAccount account through B
    Then the Terraform login answers 403 with a page saying "The account does not admit you." and no code

  # The answer carries the CLI's request again, which is checked again.
  @oidc @op:terraformLoginAnswer @case:failure
  Scenario: An answer to a request the CLI would not make is refused in place
    Given two infraweave servers, A and B, on one database
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the browser opens the CLI's Terraform login through A with redirect_uri=https://example.test/login
    When the member authorizes the Terraform login for the accountAdmin account through A
    Then the Terraform login refuses it in place with "invalid_request"

  # A refused request is answered in place, never sent to a redirect URI
  # that has not passed the loopback rule, as /oauth/authorize answers a
  # request it refuses in place.
  # ref: decision 0006 § "The OAuth authorization server for MCP"
  @oidc @op:terraformLoginAuthorize @case:failure
  Scenario Outline: A request the CLI would not make is refused in place
    Given two infraweave servers, A and B, on one database
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    When the browser opens the CLI's Terraform login through B with <change>
    Then the Terraform login refuses it in place with "<error>"

    Examples:
      | change                                  | error                     |
      | client_id=other                         | invalid_request           |
      | response_type=token                     | unsupported_response_type |
      | code_challenge_method=plain             | invalid_request           |
      | no code_challenge                       | invalid_request           |
      | redirect_uri=https://example.test/login | invalid_request           |

  # The CLI redeems the code with its verifier for a token of a
  # TERRAFORM_CLI session of the member in the code's account, living ten
  # hours, which reads the registry and the served API as the member.
  # ref: decision 0006 § "Token kinds"
  # ref: capture C363
  @vcs @oidc @op:terraformLoginToken @op:registryModuleVersions @case:success
  Scenario: A code becomes a Terraform CLI token
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the browser opens the CLI's Terraform login through A
    And the member authorizes the Terraform login through A
    And the browser is sent to the CLI's listener with the state "s1" and a code
    When the CLI redeems the code through B as token "cli"
    Then the token endpoint answers a Terraform CLI token living 36000 seconds
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "cli" through A
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When token "cli" sends "GET /api/v1/modules" through B
    Then it answers 200
    And token "h" reads 1 session of channel TERRAFORM_CLI through A

  # A code lives auth.tokens.oauth_code.ttl, 60 seconds, and is redeemed
  # once, with the verifier of its challenge and the redirect URI it was
  # issued to; every other code is invalid_grant, which says no more.
  # ref: decision 0006 § "The OAuth authorization server for MCP"
  @vcs @oidc @op:terraformLoginToken @case:failure
  Scenario Outline: A code is refused unless it is fresh, unspent and the CLI's own
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the browser opens the CLI's Terraform login through A
    And the member authorizes the Terraform login through A
    And the browser is sent to the CLI's listener with the state "s1" and a code
    Then the Terraform login code expires 60 seconds after its creation
    When the CLI redeems the code <redemption> through B
    Then the token endpoint refuses the code with "invalid_grant"
    And token "h" reads 0 sessions of channel TERRAFORM_CLI through A

    Examples:
      | redemption                |
      | with another verifier     |
      | with another redirect URI |
      | once it has expired       |
      | that no login issued      |

  # A code presented again ends the session its first redemption issued.
  # ref: decision 0006 § "The OAuth authorization server for MCP"
  @vcs @oidc @op:terraformLoginToken @op:registryModuleVersions @case:failure
  Scenario: A code presented again ends the session it issued
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the browser opens the CLI's Terraform login through A
    And the member authorizes the Terraform login through A
    And the browser is sent to the CLI's listener with the state "s1" and a code
    And the CLI redeems the code through B as token "cli"
    When the CLI redeems the code again through B
    Then the token endpoint refuses the code with "invalid_grant"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "cli" through B
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    When token "cli" sends "GET /api/v1/modules" through B
    Then it answers a 401 problem "unauthenticated"
    And token "h" reads 0 sessions of channel TERRAFORM_CLI through A

  # The session has no parent, so it outlives the browser's logout, and
  # the member's next login replaces only their earlier session of the
  # channel; another member's login replaces nothing. The earlier token
  # reads nothing any more, where Spacelift's still reads the registry.
  # ref: decision 0006 § "Sessions"
  # ref: report 14 § 10
  # ref: capture C363
  @vcs @oidc @op:terraformLoginToken @op:registryModuleVersions @case:success
  Scenario: A Terraform CLI session is its own
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the browser opens the CLI's Terraform login through A
    And the member authorizes the Terraform login through A
    And the browser is sent to the CLI's listener with the state "s1" and a code
    And the CLI redeems the code through B as token "first"
    When the browser logs out through A
    And the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "first" through B
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    Given the accountAdmin account's member signs in again in the browser
    And the browser opens the CLI's Terraform login through A
    And the member authorizes the Terraform login through A
    And the browser is sent to the CLI's listener with the state "s1" and a code
    And the CLI redeems the code through B as token "second"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "first" through B
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    When token "first" sends "GET /api/v1/modules" through B
    Then it answers a 401 problem "unauthenticated"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "second" through A
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When token "second" sends "GET /api/v1/modules" through A
    Then it answers 200
    And token "h" reads 1 session of channel TERRAFORM_CLI through A
    Given another member of the accountAdmin account, "bob", signs in in the browser
    And the browser opens the CLI's Terraform login through B
    And the member authorizes the Terraform login through A
    And the browser is sent to the CLI's listener with the state "s1" and a code
    And the CLI redeems the code through A as token "bob"
    Then token "h" reads 2 sessions of channel TERRAFORM_CLI through B
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "second" through B
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"

  # auth.tokens.terraform_cli.ttl sets the token's and its session's life,
  # ten hours by default.
  # ref: decision 0006 § "Token kinds"
  # ref: capture C363
  @vcs @oidc @op:terraformLoginToken @op:registryModuleVersions @case:success
  Scenario: The Terraform CLI token lives its configured lifetime
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, with the settings '{"auth":{"tokens":{"terraform_cli":{"ttl":"1h"}}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And the accountAdmin account's member has a browser session, admitted to accountAdmin alone
    And the browser opens the CLI's Terraform login through A
    And the member authorizes the Terraform login through A
    And the browser is sent to the CLI's listener with the state "s1" and a code
    When the CLI redeems the code through B as token "cli"
    Then the token endpoint answers a Terraform CLI token living 3600 seconds
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "cli" through A
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    Given the Terraform CLI session of token "cli" expires
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with token "cli" through A
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    When token "cli" sends "GET /api/v1/modules" through B
    Then it answers a 401 problem "unauthenticated"

  @op:terraformLoginToken @case:failure
  Scenario: A Terraform CLI token that would not live refuses the start
    When infraweave all is started on the scenario's database with the settings '{"auth":{"tokens":{"terraform_cli":{"ttl":"0s"}}}}'
    Then it exits before it listens, saying "auth.tokens.terraform_cli.ttl must be positive"

  @vcs @op:registryModuleDownload @op:registryFileDownload @case:success
  Scenario: In proxy mode a download answers the server's own URL of the archive, which serves it to a client with no credential
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, with the settings '{"registry":{"download":{"mode":"proxy"}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through A
    Then the protocol answers 204
    And the answer's X-Terraform-Get is the server's file URL of the archive of the version "v1.0.0", kept as "file"
    When the registry is asked "GET {file}" with no credential through B
    Then the protocol answers 200 as "application/gzip"
    And the answer is the archive of the version "v1.0.0"
    When the registry is asked "GET {file}" with a bearer that is no credential through A
    Then the protocol answers 200 as "application/gzip"
    And the answer is the archive of the version "v1.0.0"
    When the registry is asked "GET {file}.old" with no credential through A
    Then the protocol answers 403 as "text/plain"

  @vcs @op:registryModuleDownload @case:success
  Scenario: In the default mode a download answers the object store's URL, not the server's
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through A
    Then the protocol answers 204
    And the answer's X-Terraform-Get does not begin with the server's file URL prefix

  @vcs @op:registryModuleDownload @case:failure
  Scenario: A server configured with an unknown download mode refuses to start
    When an infraweave server is started with the settings '{"registry":{"download":{"mode":"direct"}}}'
    Then it exits before it listens, naming the setting "registry.download.mode" and its values "presigned" and "proxy"

  @vcs @op:registryFileDownload @case:denial
  Scenario Outline: A file URL is served or refused by what its token holds
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, with the settings '{"registry":{"download":{"mode":"proxy"}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through A
    And the answer's X-Terraform-Get is the server's file URL of the archive of the version "v1.0.0", kept as "file"
    And the token of the URL "file" is sealed again <sealing>
    When the registry is asked "GET {file}" with no credential through B
    Then the file answers <status> with <answer>

    Examples:
      | sealing                                                  | status | answer                                |
      | to expire a minute from now                              | 200    | the archive of the version "v1.0.0"   |
      | to have expired a second ago                             | 403    | an empty text                         |
      | with its last character changed                          | 403    | an empty text                         |
      | for the state backend's download purpose                 | 403    | an empty text                         |
      | for a key of the modules store that holds no object      | 404    | the text '404 page not found'         |

  @vcs @op:registryModuleDownload @case:success
  Scenario Outline: A file URL lives registry.download.url_ttl
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, with the settings '<settings>'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through B
    Then the answer's X-Terraform-Get is the server's file URL of the archive of the version "v1.0.0", kept as "file"
    And the token of the URL "file" expires between <least> and <most> seconds after the request

    Examples:
      | settings                                                         | least | most |
      | {"registry":{"download":{"mode":"proxy"}}}                       | 590   | 600  |
      | {"registry":{"download":{"mode":"proxy","url_ttl":"1m"}}}        | 50    | 60   |

  # Terraform fetches a provider's three files at once, and Spacelift's
  # links to them live a minute where its link to a module lives ten.
  # ref: decision 0014 § "Signed file URLs"; C389
  @vcs @op:registryProviderDownload @op:registryModuleDownload @case:success
  Scenario Outline: A provider's file URLs live registry.download.provider_url_ttl and a module's do not
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, with the settings '<settings>'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with token "h" through B
    Then the answer's download_url is a file URL of the server, kept as "file"
    And the token of the URL "file" expires between <least> and <most> seconds after the request
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with token "h" through A
    Then the answer's X-Terraform-Get is the server's file URL of the archive of the version "v1.0.0", kept as "archive"
    And the token of the URL "archive" expires between 590 and 600 seconds after the request

    Examples:
      | settings                                                            | least | most |
      | {"registry":{"download":{"mode":"proxy"}}}                          | 50    | 60   |
      | {"registry":{"download":{"mode":"proxy","provider_url_ttl":"3m"}}}  | 170   | 180  |

  @vcs @op:registryFileDownload @case:denial
  Scenario: The file route serves nothing in the default mode
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And a file URL of the archive of the version "v1.0.0" is sealed under the scenario's keyring, kept as "file"
    When the registry is asked "GET {file}" with no credential through B
    Then the file answers 404 with the text '404 page not found'

  @vcs @op:registryFileDownload @case:failure
  Scenario: A file download while the object store is unreachable asks for a retry
    Given the scenario's servers reach the object store through a relay of their own
    And a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database, with the settings '{"registry":{"download":{"mode":"proxy"}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And the scenario's object store stops answering
    And the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the accountAdmin key through A
    And the answer's X-Terraform-Get is the server's file URL of the archive of the version "v1.0.0", kept as "file"
    When the registry is asked "GET {file}" with no credential through B
    Then the file answers 503 with an empty text
    And the answer's Retry-After header is "5"
    Given the scenario's object store answers again
    When the registry is asked "GET {file}" with no credential through A
    Then the file answers 200 with the archive of the version "v1.0.0"

  # A share admits a reader of its target space, or of a space inheriting
  # from it, until it is removed.
  # ref: decision 0014 § "Sharing"
  @vcs @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario Outline: A reader of a space a module is shared to installs it until the share is removed
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through B for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Source","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "s"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Target","description":"","inheritEntities":false,"parentSpace":"{top}"}' through B
    And the answer's id is the space "t"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Child","description":"","inheritEntities":true,"parentSpace":"{t}"}' through A
    And the answer's id is the space "child"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{s}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{t}"],"accounts":[]}' through B
    And the noRole key is space-reader on the space "{<space>}"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the noRole key through A
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the noRole key through B
    Then the protocol answers 204 with the archive of the version "v1.0.0"
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":[]}' through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the noRole key through B
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the noRole key through A
    Then the protocol answers 404 as "text/plain" with the body '404 page not found'
    When token "m" sends "GET /api/v1/shared-modules-v2" through B
    Then it answers 200
    And the answer lists the module shares ""

    Examples:
      | space |
      | t     |
      | child |

  @vcs @op:registryModuleVersions @op:registryModuleDownload @case:denial
  Scenario: A reader of a sibling of the space a module is shared to installs nothing of it
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Source","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "s"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Target","description":"","inheritEntities":false,"parentSpace":"{top}"}' through B
    And the answer's id is the space "t"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Sibling","description":"","inheritEntities":true,"parentSpace":"{top}"}' through A
    And the answer's id is the space "sib"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{s}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":["{t}"],"accounts":[]}' through B
    And the noRole key is space-reader on the space "{sib}"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the noRole key through A
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the noRole key through B
    Then the protocol answers 404 as "text/plain" with the body '404 page not found'

  @vcs @op:registryModuleVersions @op:registryModuleDownload @case:success
  Scenario: A member of an account a module is shared with installs it, and an account of another organization does not
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And the otherAccount key is exchanged through B for token "b"
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":["acme-dev"]}' through B
    And it answers 200
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the otherAccount key through A
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the otherAccount key through B
    Then the protocol answers 204 with the archive of the version "v1.0.0"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the otherOrg key through A
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with the API key token of the otherOrg key through B
    Then the protocol answers 404 as "text/plain" with the body '404 page not found'
    Given token "h" sends "POST /api/v1/modules/terraform-aws-vpc/share" with '{"spaces":[],"accounts":[]}' through A
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the otherAccount key through B
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/vpc/aws","versions":[]}]}'

  # ref: decision 0014 § "Sharing", § "Authentication and authorization"
  @vcs @op:registryModuleVersions @op:registryModuleDownload @op:modulePublish @case:success
  Scenario: A caller with no credential installs a published module, and nothing of an unpublished one
    Given a Git repository "terraform-aws-vpc" with the files:
      | main.tf | terraform {} |
    And a Git repository "terraform-aws-edge" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" creates a module from the Git repository "terraform-aws-vpc" in the space "{top}" through A
    And token "h" creates a module from the Git repository "terraform-aws-edge" in the space "{top}" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-edge" through A
    And token "h" releases the versions "1.0.0" of "terraform-aws-vpc" through A
    And token "h" sends "POST /api/v1/modules/terraform-aws-vpc/publish" through B
    And it answers 200
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with no credential through A
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/1.0.0/download" with no credential through B
    Then the protocol answers 204 with the archive of the version "v1.0.0"
    When the registry is asked "GET /registry/modules/v1/acme/vpc/aws/versions" with the API key token of the otherOrg key through B
    Then the protocol lists the versions "1.0.0" of "acme/vpc/aws"
    When the registry is asked "GET /registry/modules/v1/acme/edge/aws/versions" with no credential through A
    Then the protocol answers 200 as "application/json" with the body '{"modules":[{"source":"acme/edge/aws","versions":[]}]}'

  # ref: decision 0014 § "Host and discovery"
  @op:registryDiscovery @case:success
  Scenario: A client with no credential discovers the provider registry
    Given two infraweave servers, A and B, on one database
    When the registry is asked "GET /.well-known/terraform.json" with no credential through A
    Then the protocol answers 200 as "application/json" with the body '{"login.v1":{"authz":"http://infraweave.test/terraform-login","client":"terraform-cli","grant_types":["authz_code"],"token":"http://infraweave.test/terraform/token"},"modules.v1":"http://infraweave.test/registry/modules/v1/","providers.v1":"http://infraweave.test/registry/providers/v1/"}'

  # What Spacelift answers for a published version is not observed; the
  # body is the provider registry protocol's, which Terraform and OpenTofu
  # read, with the PUBLISHED versions alone.
  # ref: decision 0014 § "Provider protocol"
  @op:registryProviderVersions @case:success
  Scenario: A reader lists a provider's published versions by number, and no draft or revoked one
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through B for token "m"
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Source","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "s"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Child","description":"","inheritEntities":true,"parentSpace":"{s}"}' through A
    And the answer's id is the space "child"
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"empty","space":"{s}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"{s}"}' through A
    And token "h" publishes the version "1.0.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v1.0.0}/revoke" through A
    And it answers 200
    And token "h" publishes the version "1.10.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64, darwin/arm64" signed by the key "release" through A
    And token "h" drafts the version "1.2.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    When the registry is asked "GET /registry/providers/v1/acme/empty/versions" with the API key token of the accountAdmin key through B
    Then the protocol answers 200 as "application/json" with the body '{"versions":[]}'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with the API key token of the accountAdmin key through B
    Then the protocol answers 200 as "application/json" with the body '{"versions":[{"version":"1.1.0","protocols":["5.0","6.0"],"platforms":[{"os":"darwin","arch":"arm64"},{"os":"linux","arch":"amd64"}]},{"version":"1.10.0","protocols":["5.0","6.0"],"platforms":[{"os":"linux","arch":"amd64"}]}]}'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with token "h" through B
    Then the protocol answers 200 as "application/json" with the body '{"versions":[{"version":"1.1.0","protocols":["5.0","6.0"],"platforms":[{"os":"darwin","arch":"arm64"},{"os":"linux","arch":"amd64"}]},{"version":"1.10.0","protocols":["5.0","6.0"],"platforms":[{"os":"linux","arch":"amd64"}]}]}'
    Given the noRole key is space-reader on the space "{child}"
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with the API key token of the noRole key through B
    Then the protocol answers 200 as "application/json" with the body '{"versions":[{"version":"1.1.0","protocols":["5.0","6.0"],"platforms":[{"os":"darwin","arch":"arm64"},{"os":"linux","arch":"amd64"}]},{"version":"1.10.0","protocols":["5.0","6.0"],"platforms":[{"os":"linux","arch":"amd64"}]}]}'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with token "m" through B
    Then the protocol answers 200 as "application/json" with the body '{"versions":[{"version":"1.1.0","protocols":["5.0","6.0"],"platforms":[{"os":"darwin","arch":"arm64"},{"os":"linux","arch":"amd64"}]},{"version":"1.10.0","protocols":["5.0","6.0"],"platforms":[{"os":"linux","arch":"amd64"}]}]}'

  # A run reads the providers of the space its stack is in while it works,
  # from its INITIALIZING state on.
  # ref: Spacelift as observed, 2026-12-19
  @vcs @docker @op:registryProviderVersions @op:registryProviderDownload @case:success
  Scenario: A run lists the providers its stack's space reads while it initializes
    Given the release indexes serve the recorded fixtures
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And the head of "main" of "infra" is kept as "seed"
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Apart","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "apart"
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"empty","space":"legacy"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"hidden","space":"{apart}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}"},"manageState":false}' through B
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
    And token "h" sends "DELETE /api/v1/stacks/infra?destroyResources=true" through A
    And it answers 200
    And token "h" sends "GET /api/v1/stacks/infra/runs" through B
    And the answer's first run names "destroy"
    And token "h" eventually reads the run "destroy" in the state "READY" through A
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    And the answer assigns the run "destroy", its run token kept as "rt"
    And token "rt" sends "GET /worker/v1/runs/{destroy}/spec" through A
    And the specification's sealed part opens with the key of "csr" to an in-run API token, kept as "it"
    And token "rt" sends "POST /worker/v1/runs/{destroy}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
    And it answers 200
    When the registry is asked "GET /registry/providers/v1/acme/empty/versions" with token "it" through A
    Then the protocol answers 200 as "application/json" with the body '{"versions":[]}'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with token "it" through B
    Then the protocol answers 200 as "application/json" with the body '{"versions":[{"version":"1.1.0","protocols":["5.0","6.0"],"platforms":[{"os":"linux","arch":"amd64"}]}]}'
    When the registry is asked "GET /registry/providers/v1/acme/hidden/versions" with token "it" through A
    Then the protocol answers 404 as "text/plain" with the body 'not found'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with token "it" through A
    Then the protocol answers 200 as "application/json"
    And the answer's shasum is '"{1.1.0 linux amd64.sha256}"'

  # A provider out of a run's reach is answered as one that does not exist,
  # whether the run is in the space the other inherits nothing from or the
  # provider is.
  # ref: C387
  @vcs @docker @op:registryProviderVersions @op:registryProviderDownload @case:denial
  Scenario Outline: A run is not served a provider its stack's space does not reach
    Given the release indexes serve the recorded fixtures
    And a Git repository "infra" with the files:
      | main.tf | terraform {} |
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the Terraform versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And the head of "main" of "infra" is kept as "seed"
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/spaces" with '{"name":"Apart","description":"","inheritEntities":false,"parentSpace":"{top}"}' through A
    And the answer's id is the space "apart"
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"empty","space":"<stack>"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"hidden","space":"<provider>"}' through A
    And token "h" publishes the version "1.1.0" of the provider "hidden" for "linux/amd64" signed by the key "release" through A
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"<stack>","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and chains to the pool CA, its serial kept as "cert"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"<stack>","workerPool":"{pool}"},"manageState":false}' through B
    And token "h" eventually reads the stack "infra" tracking the commit kept as "seed" through A
    And the launcher "l" registers with the key of "csr" and the certificate "cert" through A
    And token "h" sends "DELETE /api/v1/stacks/infra?destroyResources=true" through A
    And it answers 200
    And token "h" sends "GET /api/v1/stacks/infra/runs" through B
    And the answer's first run names "destroy"
    And token "h" eventually reads the run "destroy" in the state "READY" through A
    And token "l" sends "POST /worker/v1/poll" with '{"busy":false,"wait":5}' through B
    And the answer assigns the run "destroy", its run token kept as "rt"
    And token "rt" sends "GET /worker/v1/runs/{destroy}/spec" through A
    And the specification's sealed part opens with the key of "csr" to an in-run API token, kept as "it"
    And token "rt" sends "POST /worker/v1/runs/{destroy}/reports" with '{"event":"started","state":"INITIALIZING","stateVersion":3}' through B
    And it answers 200
    When the registry is asked "GET /registry/providers/v1/acme/empty/versions" with token "it" through A
    Then the protocol answers 200 as "application/json" with the body '{"versions":[]}'
    When the registry is asked "GET /registry/providers/v1/acme/hidden/versions" with token "it" through A
    Then the protocol answers 404 as "text/plain" with the body 'not found'
    When the registry is asked "GET /registry/providers/v1/acme/hidden/1.1.0/download/linux/amd64" with token "it" through B
    Then the protocol answers 404 as "text/plain" with the body 'not found'
    When the registry is asked "GET /registry/providers/v1/acme/nosuch/versions" with token "it" through B
    Then the protocol answers 404 as "text/plain" with the body 'not found'

    Examples:
      | stack   | provider |
      | legacy  | {apart}  |
      | {apart} | legacy   |

  # The provider protocol challenges nobody: unlike the module protocol it
  # tells a caller with no credential so, and says no more of a provider
  # than that. A caller with one is answered not found, in plain text, for
  # what it may not read and for what does not exist.
  # ref: C385; C386
  @op:registryProviderVersions @op:registryProviderDownload @case:denial
  Scenario: A provider answers 401 without a credential and 404 when it is unknown
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with no credential through B
    Then the protocol answers 401 as "text/plain" with the body 'unauthorized'
    And the answer carries no WWW-Authenticate header
    When the registry is asked "GET /registry/providers/v1/acme/nosuch/versions" with no credential through A
    Then the protocol answers 401 as "text/plain" with the body 'unauthorized'
    And the answer carries no WWW-Authenticate header
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with a bearer that is no credential through B
    Then the protocol answers 401 as "text/plain" with the body 'unauthorized'
    And the answer carries no WWW-Authenticate header
    When the registry is asked "GET /registry/providers/v1/acme/nosuch/versions" with the API key token of the accountAdmin key through A
    Then the protocol answers 404 as "text/plain" with the body 'not found'
    When the registry is asked "GET /registry/providers/v1/nobody/widgets/versions" with the API key token of the accountAdmin key through A
    Then the protocol answers 404 as "text/plain" with the body 'not found'
    When the registry is asked "GET /registry/providers/v1/acme-dev/widgets/versions" with the API key token of the accountAdmin key through B
    Then the protocol answers 404 as "text/plain" with the body 'not found'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with the API key token of the noRole key through B
    Then the protocol answers 404 as "text/plain" with the body 'not found'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with the API key token of the otherAccount key through A
    Then the protocol answers 404 as "text/plain" with the body 'not found'

  # The body is JSON labelled as plain text, as Spacelift's is.
  # ref: C386
  @op:registryProvidersNotFound @case:failure
  Scenario Outline: Every other path under the provider protocol is not found
    Given two infraweave servers, A and B, on one database
    When the registry is asked "GET <path>" with <credential> through A
    Then the protocol answers 404 as "text/plain" with the body '{"errors":[{"message":"not found"}]}'

    Examples:
      | path                                         | credential                                 |
      | /registry/providers/v1/                      | no credential                              |
      | /registry/providers/v1/                      | the API key token of the accountAdmin key  |
      | /registry/providers/v1/acme/widgets          | no credential                              |
      | /registry/providers/v1/acme/widgets          | a bearer that is no credential             |
      | /registry/providers/v1/acme/widgets          | the API key token of the accountAdmin key  |
      | /registry/providers/v1/acme/widgets/1.1.0/download | no credential                        |
      | /registry/providers/v1/acme/widgets/1.1.0/download | the API key token of the accountAdmin key |

  # The members are the provider registry protocol's, as Spacelift answers
  # them. Terraform sends no credential with the three URLs.
  # ref: C388; decision 0014 § "Provider protocol", § "Signed file URLs", § "GPG keys"
  @op:registryProviderDownload @op:registryFileDownload @op:terraformProviderVersionArtifactDownloadUrl @case:success
  Scenario Outline: A reader gets a platform's package, and its URLs serve the uploaded files
    Given two infraweave servers, A and B, on one database, with the settings '{"registry":{"download":{"mode":"<mode>"}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64, darwin/arm64" signed by the key "release" through A
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with no credential through A
    Then the protocol answers 401 as "text/plain" with the body 'unauthorized'
    And the answer carries no WWW-Authenticate header
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with a bearer that is no credential through A
    Then the protocol answers 401 as "text/plain" with the body 'unauthorized'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with the API key token of the accountAdmin key through B
    Then the protocol answers 200 as "application/json"
    And the answer's protocols is '["5.0","6.0"]'
    And the answer's os is '"linux"'
    And the answer's arch is '"amd64"'
    And the answer's filename is '"terraform-provider-widgets_1.1.0_linux_amd64.zip"'
    And the answer's shasum is '"{1.1.0 linux amd64.sha256}"'
    And the answer's signing_keys is '{"gpg_public_keys":[{"key_id":"{releaseID}","ascii_armor":"{release}"}]}'
    And the answer's download_url is <URL> that serves the provider file "1.1.0 linux amd64"
    And the answer's shasums_url is <URL> that serves the provider file "1.1.0 sums"
    And the answer's shasums_signature_url is <URL> that serves the provider file "1.1.0 sig"
    When token "h" sends "GET /api/v1/terraform-provider-versions/{v1.1.0}/artifact-download-url?filename=terraform-provider-widgets_1.1.0_linux_amd64.zip" through A
    Then it answers 200
    And the answer is <URL> that serves the provider file "1.1.0 linux amd64"
    When token "h" sends "POST /api/v1/gpg-keys/{releaseID}/revoke" through B
    Then it answers 200
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with token "h" through A
    Then the answer's signing_keys is '{"gpg_public_keys":[{"key_id":"{releaseID}","ascii_armor":"{release}"}]}'

    Examples:
      | mode      | URL                      |
      | presigned | an object store URL      |
      | proxy     | a file URL of the server |

  # ref: decision 0014 § "Signed file URLs"
  @op:registryProviderDownload @op:registryFileDownload @case:denial
  Scenario: A provider's file URL whose token is altered serves nothing
    Given two infraweave servers, A and B, on one database, with the settings '{"registry":{"download":{"mode":"proxy"}}}'
    And the accountAdmin key is exchanged through A for token "h"
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with token "h" through A
    Then the answer's download_url is a file URL of the server, kept as "file"
    When the registry is asked "GET {file}" with no credential through B
    Then the protocol answers 200 as "application/octet-stream"
    Given the token of the URL "file" is sealed again with its last character changed
    When the registry is asked "GET {file}" with no credential through B
    Then the file answers 403 with an empty text

  # An unknown version and a platform a version was not built for are told
  # apart. A revoked version "can no longer be used", and a draft is not
  # yet: what Spacelift answers for one is not observed.
  # ref: decision 0014 § "Provider protocol"; C388
  @op:registryProviderDownload @op:registryProviderVersions @case:failure
  Scenario: A package that is not published for the platform answers 404
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" publishes the version "1.0.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And token "h" sends "POST /api/v1/terraform-provider-versions/{v1.0.0}/revoke" through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And token "h" drafts the version "1.2.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    When the registry is asked "GET /registry/providers/v1/acme/widgets/9.9.9/download/linux/amd64" with token "h" through A
    Then the protocol answers 404 as "text/plain" with the body 'not found'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/windows/amd64" with token "h" through B
    Then the protocol answers 404 as "text/plain" with the body 'platform not supported'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.2.0/download/linux/amd64" with token "h" through A
    Then the protocol answers 404 as "text/plain" with the body 'not found'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.0.0/download/linux/amd64" with token "h" through B
    Then the protocol answers 404 as "text/plain" with the body 'not found'
    When token "h" sends "POST /api/v1/terraform-provider-versions/{v1.1.0}/revoke" through B
    Then it answers 200
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with token "h" through A
    Then the protocol answers 200 as "application/json" with the body '{"versions":[]}'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with token "h" through A
    Then the protocol answers 404 as "text/plain" with the body 'not found'

  # A public provider answers every caller, one with no credential and one
  # whose bearer does not verify included.
  # ref: decision 0014 § "Authentication and authorization"; C135
  @op:registryProviderVersions @op:registryProviderDownload @op:terraformProviderSetVisibility @case:success
  Scenario: A public provider is listed and downloaded as Spacelift serves one, and not after it is private again
    Given two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And a generated signing key is kept as "release" with its key ID as "releaseID"
    And token "h" sends "POST /api/v1/gpg-keys" with '{"name":"release","asciiArmor":"{release}"}' through A
    And token "h" sends "POST /api/v1/terraform-providers" with '{"type":"widgets","space":"legacy"}' through A
    And token "h" publishes the version "1.1.0" of the provider "widgets" for "linux/amd64" signed by the key "release" through A
    And token "h" sends "POST /api/v1/terraform-providers/widgets/set-visibility" with '{"public":true}' through A
    And it answers 200
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with no credential through B
    Then the protocol answers 200 as "application/json" with the body '{"versions":[{"version":"1.1.0","protocols":["5.0","6.0"],"platforms":[{"os":"linux","arch":"amd64"}]}]}'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with no credential through A
    Then the protocol answers 200 as "application/json"
    And the answer's download_url is an object store URL that serves the provider file "1.1.0 linux amd64"
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with a bearer that is no credential through A
    Then the protocol answers 200 as "application/json" with the body '{"versions":[{"version":"1.1.0","protocols":["5.0","6.0"],"platforms":[{"os":"linux","arch":"amd64"}]}]}'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with a bearer that is no credential through B
    Then the protocol answers 200 as "application/json"
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with the API key token of the otherAccount key through B
    Then the protocol answers 200 as "application/json" with the body '{"versions":[{"version":"1.1.0","protocols":["5.0","6.0"],"platforms":[{"os":"linux","arch":"amd64"}]}]}'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with the API key token of the otherAccount key through B
    Then the protocol answers 200 as "application/json"
    Given token "h" sends "POST /api/v1/terraform-providers/widgets/set-visibility" with '{"public":false}' through B
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with no credential through A
    Then the protocol answers 401 as "text/plain" with the body 'unauthorized'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with the API key token of the otherAccount key through A
    Then the protocol answers 404 as "text/plain" with the body 'not found'

  # ref: decision 0014 § "Features"
  @op:registryProviderVersions @op:registryProviderDownload @case:denial
  Scenario: A switched-off provider registry refuses the protocol
    Given the installation switches off the features "terraform-providers"
    And two infraweave servers, A and B, on one database
    When the registry is asked "GET /registry/providers/v1/acme/widgets/versions" with the API key token of the accountAdmin key through A
    Then the protocol answers 403 as "text/plain" with the body 'feature disabled'
    When the registry is asked "GET /registry/providers/v1/acme/widgets/1.1.0/download/linux/amd64" with the API key token of the accountAdmin key through B
    Then the protocol answers 403 as "text/plain" with the body 'feature disabled'

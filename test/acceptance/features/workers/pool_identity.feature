@postgres
Feature: A private worker pool declares the platform identity of its workers
  A pool may declare the identity its workers hold on their cloud
  platform: an Azure managed identity, whose tokens Entra ID issues with
  the issuer https://login.microsoftonline.com/{tenant}/v2.0 and the
  identity's object ID as the subject, a Google service account, whose ID
  tokens name https://accounts.google.com and its unique ID, or the
  Kubernetes service account of a worker's Pod, whose tokens name the
  cluster's OIDC issuer, kept with its trailing slash, and
  system:serviceaccount:{namespace}:{name}. An
  Azure integration that trusts the workers' identity gives its Entra
  application one federated identity credential per identity its stacks'
  pools declare. A create or a full update without an identity declares
  none, and a merge patch of null drops it. The issuer is an http or
  https URL; a managed identity's subject is a GUID, which the pool keeps
  in lower case, as Entra writes it, and a service account's a run of
  decimal numerals. The accountAdmin key is space-admin on the account's top
  space; the noRole key holds only the bindings a scenario gives it.
  ref: decision 0006
  ref: decision 0008

  Background:
    Given two infraweave servers, A and B, on one database, with an operator key
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through B for token "m"
    And a certificate signing request for a P-256 key is kept as "csr"

  @op:workerPoolCreate @op:workerPool @op:workerPools @op:workerPoolUpdate @op:workerPoolPatch @case:success
  Scenario: An account admin declares, changes and drops a pool's identity
    When token "h" sends "POST /api/v1/worker-pools" with '{"name":"Azure","space":"legacy","certificateSigningRequest":"{csr}","identity":{"provider":"AZURE_MANAGED_IDENTITY","issuer":"https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0","subject":"AAAAAAAA-BBBB-CCCC-DDDD-EEEEEEEEEEEE"}}' through A
    Then it answers 201
    And the answer's id names "pool"
    And the answer's identity is '{"provider":"AZURE_MANAGED_IDENTITY","issuer":"https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0","subject":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}'
    When token "h" sends "GET /api/v1/worker-pools/{pool}" through B
    Then it answers 200
    And the answer's identity is '{"provider":"AZURE_MANAGED_IDENTITY","issuer":"https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0","subject":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}'
    When token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"description":"Azure workers"}' through A
    Then it answers 200
    And the answer's identity is '{"provider":"AZURE_MANAGED_IDENTITY","issuer":"https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0","subject":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}'
    When token "h" sends "PUT /api/v1/worker-pools/{pool}" with '{"name":"Azure","space":"legacy","identity":{"provider":"GCP_SERVICE_ACCOUNT","issuer":"https://accounts.google.com","subject":"112233445566778899000"}}' through B
    Then it answers 200
    And the answer's identity is '{"provider":"GCP_SERVICE_ACCOUNT","issuer":"https://accounts.google.com","subject":"112233445566778899000"}'
    When token "h" sends "GET /api/v1/worker-pools" through A
    Then the answer lists the worker pools "{pool}"
    When token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":null}' through B
    Then it answers 200
    And the answer leaves out "identity"
    When token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"AZURE_MANAGED_IDENTITY","issuer":"https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0","subject":"aaaaaaaa-0000-0000-0000-000000000001"}}' through A
    Then it answers 200
    And the answer's identity is '{"provider":"AZURE_MANAGED_IDENTITY","issuer":"https://login.microsoftonline.com/11111111-2222-3333-4444-555555555555/v2.0","subject":"aaaaaaaa-0000-0000-0000-000000000001"}'
    When token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"KUBERNETES_SERVICE_ACCOUNT","issuer":"https://oidc.example.test/cluster/","subject":"system:serviceaccount:iw-workers:workers-worker-controller"}}' through B
    Then it answers 200
    And the answer's identity is '{"provider":"KUBERNETES_SERVICE_ACCOUNT","issuer":"https://oidc.example.test/cluster/","subject":"system:serviceaccount:iw-workers:workers-worker-controller"}'
    When token "h" sends "PUT /api/v1/worker-pools/{pool}" with '{"name":"Azure","space":"legacy"}' through B
    Then it answers 200
    And the answer leaves out "identity"

  @op:workerPoolCreate @op:workerPoolUpdate @op:workerPoolPatch @case:denial
  Scenario: A space reader declares no pool's identity
    Given token "h" sends "POST /api/v1/worker-pools" with '{"name":"Open","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "open"
    And the noRole key is space-reader on the space "legacy"
    When token "m" sends "POST /api/v1/worker-pools" with '{"name":"Mine","space":"legacy","certificateSigningRequest":"{csr}","identity":{"provider":"GCP_SERVICE_ACCOUNT","issuer":"https://accounts.google.com","subject":"1"}}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"WORKER_POOL_CREATE"'
    When token "m" sends "PUT /api/v1/worker-pools/{open}" with '{"name":"Open","space":"legacy","identity":{"provider":"GCP_SERVICE_ACCOUNT","issuer":"https://accounts.google.com","subject":"1"}}' through A
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"WORKER_POOL_UPDATE"'
    When token "m" sends "PATCH /api/v1/worker-pools/{open}" with '{"identity":{"provider":"GCP_SERVICE_ACCOUNT","issuer":"https://accounts.google.com","subject":"1"}}' through B
    Then it answers a 403 problem "forbidden"
    And the answer's action is '"WORKER_POOL_UPDATE"'
    When token "h" sends "GET /api/v1/worker-pools/{open}" through A
    Then the answer leaves out "identity"

  @op:workerPoolCreate @op:workerPoolUpdate @op:workerPoolPatch @case:failure
  Scenario: An identity no federated credential could trust is refused
    When token "h" sends "POST /api/v1/worker-pools" with '{"name":"Azure","certificateSigningRequest":"{csr}","identity":{"provider":"AWS_ROLE","issuer":"https://sts.amazonaws.com","subject":"x"}}' through A
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/identity/provider" as "enum"
    When token "h" sends "POST /api/v1/worker-pools" with '{"name":"Azure","certificateSigningRequest":"{csr}","identity":{"provider":"GOOGLE_SERVICE_ACCOUNT","issuer":"https://accounts.google.com","subject":"112233445566778899000"}}' through B
    Then it answers a 400 problem "invalid-request"
    And the problem refuses the field "/identity/provider" as "enum"
    When token "h" sends "POST /api/v1/worker-pools" with '{"name":"Azure","certificateSigningRequest":"{csr}","identity":{"provider":"AZURE_MANAGED_IDENTITY","issuer":"login.microsoftonline.com","subject":"not-a-guid"}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/identity/issuer" as "format"
    And the problem refuses the field "/identity/subject" as "format"
    Given token "h" sends "POST /api/v1/worker-pools" with '{"name":"GCP","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    When token "h" sends "PUT /api/v1/worker-pools/{pool}" with '{"name":"GCP","identity":{"provider":"GCP_SERVICE_ACCOUNT","issuer":"https://accounts.google.com","subject":"sa@project.iam.gserviceaccount.com"}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/identity/subject" as "format"
    When token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"GCP_SERVICE_ACCOUNT","issuer":"https://accounts.google.com"}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/identity/subject" as "format"
    When token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"AWS_IAM_ROLE","issuer":"https://0f1e2d3c.tokens.sts.global.api.aws","subject":"arn:aws:sts::444444444444:assumed-role/workers/session"}}' through B
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/identity/subject" as "format"
    When token "h" sends "PATCH /api/v1/worker-pools/{pool}" with '{"identity":{"provider":"KUBERNETES_SERVICE_ACCOUNT","issuer":"https://oidc.example.test/cluster/","subject":"iw-workers:workers-worker-controller"}}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/identity/subject" as "format"
    When token "h" sends "GET /api/v1/worker-pools/{pool}" through B
    Then the answer leaves out "identity"

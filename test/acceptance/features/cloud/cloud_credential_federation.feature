@cloud-credential-federation @run-credentials @postgres @objectstore @vcs @docker @tofu @oidc @target:deployed
Feature: Runs reach each cloud's relying parties on every credential issuing path
  A run is handed a cloud credential on one of three credential issuing
  paths: an OIDC token infraweave issues, which the cloud exchanges; a
  cloud role the server assumes with its own identity; or a cloud role the
  run's worker assumes with its pool's launcher identity. Each scenario
  names its credential issuing path with @credential-issuing-path:, the
  cloud of the pool its run is placed on with @worker-pool-cloud:, and the
  cloud whose relying party it reaches with @run-deploys-into-cloud:, so
  every combination of the three is one scenario that a granted run
  proves by the value it reads and a refused twin proves by its refusal.
  On the process target the clouds are the fakes; on a cloud hosting
  environment they are the relying parties the deployment manifest's
  relyingParties section names.

  A relying party names the slug of the stack whose runs it trusts. The
  stack tracks a repository holding one terraform_data resource and
  federation-read.sh beside each cloud's exchange script, and its
  beforePlan hook runs federation-read.sh, so the verdict is in the run's
  PLANNING log: "federation: admitted" with the principal and
  "federation: value sha256" with the value's hash, which must be the
  relying party's, or "federation: refused" with the service's error
  code. No line holds a token, a credential or the value. On the
  infraweave-issued-oidc-token path the run's token is exchanged at the
  target cloud as its SDK does: AWS STS's AssumeRoleWithWebIdentity, then
  Systems Manager's GetParameter; Entra ID's client assertion grant for
  Azure Storage, then Get Blob; Google's Security Token Service, an
  impersonation of the service account unless the relying party reads
  with the federated token itself, then Cloud Storage's objects.get. A
  refusing relying party differs from its granting twin in one value its
  condition names, another space or another stack, so the exchange of
  the token is refused and the run fails in planning. On gcp the two
  granting relying parties share the token stack's slug, so a scenario
  holds one of them: token-direct on gcp pools and token-impersonated on
  the others. The relying-party steps act with the accountAdmin key's
  token.

  On the server-assumed-cloud-role path the run is handed what the server
  obtains with the hosting environment's identity: an AWS integration's
  role session, which it reads Systems Manager with after
  GetCallerIdentity names it; the client secret of an Azure integration's
  application, which it exchanges at Entra ID for Azure Storage; or the
  access token the server mints for the service account it creates for
  the stack, which tokeninfo names. On the worker-assumed-cloud-role path
  the launcher of the run's pool obtains it with its own identity: the
  AWS role it assumes with the custom external ID, the assertion Entra ID
  takes for a WORKER_IDENTITY integration's application, or the access
  token of a service account it impersonates through a workload identity
  provider. An Azure or Google Cloud relying party granted at run time
  reads only once a grant step stands in for the customer's
  administrator; one never granted refuses the read, and a role or
  provider that trusts another stack or no launcher fails the run in
  preparation, naming the integration. Before the servers start, the
  servers and the launchers hold the cloud identities a deployment's do:
  on the process target the fakes', and each pool's launcher holds its
  worker pool cloud's.
  ref: decision 0006
  ref: decision 0021

  Background:
    Given the servers and the launchers hold this deployment's cloud identities
    And the release indexes serve this deployment's runs
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads an OpenTofu version through A
    And a Git repository "infra" holding the fixtures "federation/federation-read.sh, federation/aws/aws-exchange.sh, federation/azure/azure-exchange.sh, federation/gcp/gcp-exchange.sh" beside the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"

  @credential-issuing-path:infraweave-issued-oidc-token @op:runTrigger @op:run @op:runLogs @case:success
  Scenario Outline: A run on a <pool> worker pool presents its token to <target> and reads the value only that relying party may read
    Given the relying parties of the cloud "<target>" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" whose runs present their token to the relying party "<party>" of "<target>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And the relying party "<party>" of "<target>" admitted the run "run"

    @worker-pool-cloud:aws @run-deploys-into-cloud:aws
    Examples:
      | pool | target | party |
      | aws | aws | token |

    @worker-pool-cloud:aws @run-deploys-into-cloud:azure
    Examples:
      | pool | target | party |
      | aws | azure | token |

    @worker-pool-cloud:aws @run-deploys-into-cloud:gcp
    Examples:
      | pool | target | party |
      | aws | gcp | token-impersonated |

    @worker-pool-cloud:azure @run-deploys-into-cloud:aws
    Examples:
      | pool | target | party |
      | azure | aws | token |

    @worker-pool-cloud:azure @run-deploys-into-cloud:azure
    Examples:
      | pool | target | party |
      | azure | azure | token |

    @worker-pool-cloud:azure @run-deploys-into-cloud:gcp
    Examples:
      | pool | target | party |
      | azure | gcp | token-impersonated |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:aws
    Examples:
      | pool | target | party |
      | gcp | aws | token |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:azure
    Examples:
      | pool | target | party |
      | gcp | azure | token |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:gcp
    Examples:
      | pool | target | party |
      | gcp | gcp | token-direct |

  @credential-issuing-path:infraweave-issued-oidc-token @op:runTrigger @op:run @op:runLogs @case:failure
  Scenario Outline: A relying party of <target> whose condition names another space or stack refuses the run's token
    Given the relying parties of the cloud "<target>" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" whose runs present their token to the relying party "<party>" of "<target>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the relying party "<party>" of "<target>" refused the run "run"

    @worker-pool-cloud:aws @run-deploys-into-cloud:aws
    Examples:
      | pool | target | party |
      | aws | aws | token-other-space |

    @worker-pool-cloud:aws @run-deploys-into-cloud:azure
    Examples:
      | pool | target | party |
      | aws | azure | token-other-stack |

    @worker-pool-cloud:aws @run-deploys-into-cloud:gcp
    Examples:
      | pool | target | party |
      | aws | gcp | token-other-space |

    @worker-pool-cloud:azure @run-deploys-into-cloud:aws
    Examples:
      | pool | target | party |
      | azure | aws | token-other-space |

    @worker-pool-cloud:azure @run-deploys-into-cloud:azure
    Examples:
      | pool | target | party |
      | azure | azure | token-other-stack |

    @worker-pool-cloud:azure @run-deploys-into-cloud:gcp
    Examples:
      | pool | target | party |
      | azure | gcp | token-other-space |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:aws
    Examples:
      | pool | target | party |
      | gcp | aws | token-other-space |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:azure
    Examples:
      | pool | target | party |
      | gcp | azure | token-other-stack |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:gcp
    Examples:
      | pool | target | party |
      | gcp | gcp | token-other-space |

  @credential-issuing-path:server-assumed-cloud-role @op:awsIntegrationCreate @op:awsIntegrationAttach @op:runTrigger @op:runConfirm @op:run @op:runLogs @case:success
  Scenario Outline: A run on a <pool> worker pool applies with an AWS role the server assumes
    Given the relying parties of the cloud "aws" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with an AWS integration whose role the server assumes as the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"TRACKED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    When token "h" sends "POST /api/v1/stacks/{s}/runs/confirm" with '{"run":"{run}"}' through A
    Then it answers 200
    And token "h" eventually reads the run "run" in the state "FINISHED" through B
    And the relying party "<party>" of "aws" admitted the run "run" while it planned and while it applied

    @worker-pool-cloud:aws @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | aws | server |

    @worker-pool-cloud:azure @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | azure | server |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | gcp | server |

  @credential-issuing-path:server-assumed-cloud-role @op:awsIntegrationCreate @op:awsIntegrationAttach @case:failure
  Scenario Outline: An AWS role that trusts another stack refuses the server when a <pool> worker pool's stack attaches its integration, naming the role
    Given the relying parties of the cloud "aws" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with an AWS integration whose role the server assumes as the relying party "<party>"
    Then the relying party "<party>" of "aws" refused the attachment of its integration to the server, naming its role

    @worker-pool-cloud:aws @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | aws | server-other-stack |

    @worker-pool-cloud:azure @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | azure | server-other-stack |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | gcp | server-other-stack |

  @credential-issuing-path:server-assumed-cloud-role @op:azureIntegrationCreate @op:azureIntegrationAttach @op:runTrigger @op:run @op:runLogs @case:success
  Scenario Outline: A run on a <pool> worker pool signs in to Entra ID with the secret the server holds for its Azure integration
    Given the relying parties of the cloud "azure" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with an Azure integration "deploy" whose application the server holds the secret of, reading the relying party "<party>"
    And the application of the Azure integration "deploy" may read the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And the relying party "<party>" of "azure" admitted the run "run"

    @worker-pool-cloud:aws @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | aws | server |

    @worker-pool-cloud:azure @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | azure | server |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | gcp | server |

  @credential-issuing-path:server-assumed-cloud-role @op:azureIntegrationCreate @op:azureIntegrationAttach @op:runTrigger @op:run @op:runLogs @case:failure
  Scenario Outline: A container the integration's application was never granted refuses the run
    Given the relying parties of the cloud "azure" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with an Azure integration "deploy" whose application the server holds the secret of, reading the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the relying party "<party>" of "azure" refused the run "run"

    @worker-pool-cloud:aws @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | aws | server-ungranted |

    @worker-pool-cloud:azure @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | azure | server-ungranted |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | gcp | server-ungranted |

  @credential-issuing-path:server-assumed-cloud-role @op:stackIntegrationGcpCreate @op:runTrigger @op:run @op:runLogs @case:success
  Scenario Outline: A run on a <pool> worker pool reads Google Cloud with the token the server minted for its stack's service account
    Given the relying parties of the cloud "gcp" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with a Google Cloud integration whose token the server mints, reading the relying party "<party>"
    And the Google Cloud integration of the stack "s" may read the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And the relying party "<party>" of "gcp" admitted the run "run"

    @worker-pool-cloud:aws @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | aws | server |

    @worker-pool-cloud:azure @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | azure | server |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | gcp | server |

  @credential-issuing-path:server-assumed-cloud-role @op:stackIntegrationGcpCreate @op:runTrigger @op:run @op:runLogs @case:failure
  Scenario Outline: A bucket the stack's service account was never granted refuses the run
    Given the relying parties of the cloud "gcp" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with a Google Cloud integration whose token the server mints, reading the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the relying party "<party>" of "gcp" refused the run "run"

    @worker-pool-cloud:aws @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | aws | server-ungranted |

    @worker-pool-cloud:azure @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | azure | server-ungranted |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | gcp | server-ungranted |

  @credential-issuing-path:worker-assumed-cloud-role @op:awsIntegrationCreate @op:awsIntegrationAttach @op:runTrigger @op:runConfirm @op:run @op:runLogs @case:success
  Scenario Outline: A run on a <pool> worker pool applies with an AWS role its worker assumes
    Given the relying parties of the cloud "aws" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with an AWS integration whose role the worker assumes as the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"TRACKED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through B
    When token "h" sends "POST /api/v1/stacks/{s}/runs/confirm" with '{"run":"{run}"}' through A
    Then it answers 200
    And token "h" eventually reads the run "run" in the state "FINISHED" through B
    And the relying party "<party>" of "aws" admitted the run "run" while it planned and while it applied

    @worker-pool-cloud:aws @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | aws | worker-aws |

    @worker-pool-cloud:azure @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | azure | worker-azure |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | gcp | worker-gcp |

  @credential-issuing-path:worker-assumed-cloud-role @op:awsIntegrationCreate @op:awsIntegrationAttach @op:runTrigger @op:run @op:runLogs @case:failure
  Scenario Outline: An AWS role that trusts no launcher refuses the worker and the run fails in preparation, naming the integration
    Given the relying parties of the cloud "aws" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with an AWS integration whose role the worker assumes as the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the relying party "<party>" of "aws" refused the run "run" in preparation, naming its integration

    @worker-pool-cloud:aws @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | aws | worker-untrusted |

    @worker-pool-cloud:azure @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | azure | worker-untrusted |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:aws
    Examples:
      | pool | party |
      | gcp | worker-untrusted |

  @credential-issuing-path:worker-assumed-cloud-role @op:azureIntegrationCreate @op:azureIntegrationAttach @op:runTrigger @op:run @op:runLogs @case:success
  Scenario Outline: A run on a <pool> worker pool signs in to Entra ID as its worker
    Given the relying parties of the cloud "azure" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with an Azure integration "deploy" whose application the worker signs in as, reading the relying party "<party>"
    And the application of the Azure integration "deploy" may read the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And the relying party "<party>" of "azure" admitted the run "run"

    @worker-pool-cloud:aws @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | aws | worker-aws |

    @worker-pool-cloud:azure @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | azure | worker-azure |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | gcp | worker-gcp |

  @credential-issuing-path:worker-assumed-cloud-role @op:azureIntegrationCreate @op:azureIntegrationAttach @op:runTrigger @op:run @op:runLogs @case:failure
  Scenario Outline: A container no worker's application was granted refuses the run
    Given the relying parties of the cloud "azure" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with an Azure integration "deploy" whose application the worker signs in as, reading the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the relying party "<party>" of "azure" refused the run "run"

    @worker-pool-cloud:aws @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | aws | worker-ungranted |

    @worker-pool-cloud:azure @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | azure | worker-ungranted |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:azure
    Examples:
      | pool | party |
      | gcp | worker-ungranted |

  @credential-issuing-path:worker-assumed-cloud-role @op:stackIntegrationGcpCreate @op:runTrigger @op:run @op:runLogs @case:success
  Scenario Outline: A run on a <pool> worker pool reads Google Cloud as its worker
    Given the relying parties of the cloud "gcp" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with a Google Cloud integration its worker signs in to as the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through B
    And the relying party "<party>" of "gcp" admitted the run "run"

    @worker-pool-cloud:aws @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | aws | worker-aws |

    @worker-pool-cloud:azure @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | azure | worker-azure |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | gcp | worker-gcp |

  @credential-issuing-path:worker-assumed-cloud-role @op:stackIntegrationGcpCreate @op:runTrigger @op:run @op:runLogs @case:failure
  Scenario Outline: A workload identity provider that trusts no worker refuses the launcher and the run fails in preparation, naming the integration
    Given the relying parties of the cloud "gcp" trust this deployment's issuer
    And a worker pool "p" on the worker pool cloud "<pool>"
    And a stack "s" on the pool "p" with a Google Cloud integration its worker signs in to as the relying party "<party>"
    When token "h" sends "POST /api/v1/stacks/{s}/runs" with '{"runType":"PROPOSED","commitSha":"{seed}"}' through A
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through B
    And the relying party "<party>" of "gcp" refused the run "run" in preparation, naming its integration

    @worker-pool-cloud:aws @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | aws | worker-untrusted |

    @worker-pool-cloud:azure @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | azure | worker-untrusted |

    @worker-pool-cloud:gcp @run-deploys-into-cloud:gcp
    Examples:
      | pool | party |
      | gcp | worker-untrusted |

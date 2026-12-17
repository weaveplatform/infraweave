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
  ref: decision 0006
  ref: decision 0021

  Background:
    Given the release indexes serve this deployment's runs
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

@postgres @objectstore @docker @vcs-provider-integration
Feature: Hosted providers deliver signed pushes, pull requests and comments
  Each scenario runs against the real provider its version control
  provider tag names: a private repository the run provisioned, an
  integration of the run's credentials and a stack on a worker pool. A
  signed push to main creates one tracked run and a push to a branch one
  proposed run, each reporting a native check that is pending before its
  worker reports and then succeeds in the same resource. Opening the
  branch's pull request and an ordinary comment on it each settle with no
  further run.

  Every example runs on the process target and on a deployed one. On
  the process target the scenario's launcher runs the stack's runs and
  the scenario holds their reports; on a deployed target the
  deployment's attached worker pool runs them, and the check is seen
  pending or the provider's own record of it shows it pending.
  ref: decision 0012
  ref: decision 0016

  Background:
    Given the release indexes serve this deployment's runs
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads a Terraform version through A
    And the live lab's worker pool is ready

  @terraform @case:success
  Scenario Outline: Real lab pushes deliver tracked and proposed runs while request comments start nothing
    Given a live "<provider>" lab integration and stack with plan comments "disabled"
    When the live lab pushes a "TRACKED" commit
    Then the live signed push creates exactly one "TRACKED" run kept as "tracked"
    And the live native check for run "tracked" is pending before its worker reports
    And token "h" eventually reads the run "tracked" in the state "FINISHED" through A
    And the live native check for run "tracked" reaches success in its original resource
    When the live lab pushes a "PROPOSED" commit
    Then the live signed push creates exactly one "PROPOSED" run kept as "proposed"
    When the live lab opens its pull request without another run
    Then the live request has the current pushed head before planning completes
    And the live native check for run "proposed" is pending before its worker reports
    And token "h" eventually reads the run "proposed" in the state "FINISHED" through B
    And the live native check for run "proposed" reaches success in its original resource
    And an ordinary live pull request comment is stored and starts no run

    @version-control-provider:github @target:deployed
    Examples: github
      | provider |
      | github |

    @version-control-provider:gitlab @target:deployed
    Examples: gitlab
      | provider |
      | gitlab |

    @version-control-provider:bitbucket-cloud @target:deployed
    Examples: bitbucket-cloud
      | provider |
      | bitbucket-cloud |

    @version-control-provider:bitbucket-data-center @target:deployed
    Examples: bitbucket-data-center
      | provider |
      | bitbucket-data-center |

    @version-control-provider:azure-devops @target:deployed
    Examples: azure-devops
      | provider |
      | azure-devops |


@cross-cloud-workers @postgres @target:deployed
Feature: Private workers on every managed cloud under one deployed server
  A cloud run deploys the server on its hosting environment and attaches
  worker pools on Amazon EKS, Azure AKS and Google Cloud GKE: pools A and B in
  one EKS cluster under one worker controller, pool C on AKS and pool D on
  GKE, each pool one slot. These scenarios drive the deployed server's
  API: the worker pool API under the control plane; four private workers
  registering under the organization's grant of four, and a fifth
  refused; an organization at the Business tier's own limit of three
  refusing a fourth; the two EKS pools each running only their own
  space's stack; runs on all four pools in progress at one moment; a
  run on each cloud's pool planning and applying; and a cloud whose worker
  controller is stopped keeping its run unclaimed while another cloud's
  run finishes, then running it once the controller is back. A scenario names its
  worker pool cloud with @worker-pool-cloud:aws, :azure or :gcp, or :all
  when it attaches the pools of every cloud, and --worker-pool-cloud runs
  only those of the clouds it names.

  A pool is attached by its WorkerPool resource in the cluster, whose
  status records the pool's ID. Placement is what the pool's Worker
  resources were assigned, watched from attachment on, since a Worker
  holds its assignment only while the run is active; each run read is
  listed in placements.json among the run's evidence. An absent or
  foreign workers manifest fails the background rather than skipping.
  Every name a scenario creates carries its prefix, and the accountAdmin
  key is space-admin on the account's top space.
  ref: decision 0016

  Background:
    Given the attached worker pools belong to this run
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And the noRole key is exchanged through B for token "m"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"{prefix}Team","description":"","inheritEntities":true,"parentSpace":"{space}"}' through A
    And the answer's id is the space "team"
    And a certificate signing request for a P-256 key is kept as "csr"

  Scenario: The worker API creates and removes a pool under the control plane
    When token "h" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Managed cloud","space":"{team}","certificateSigningRequest":"{csr}"}' through A
    Then it answers 201
    And the answer's id names "pool"
    And the answer's pool token names the pool "pool" and certifies the key of "csr"
    When token "h" sends "DELETE /api/v1/worker-pools/{pool}" through B
    Then it answers 200
    And the answer's deleted is 'true'

  Scenario: The worker API denies pool creation to a space reader under the control plane
    Given token "h" sends "POST /api/v1/api-key-role-bindings" with '{"apiKeyID":"{noRole.key}","roleID":"space-reader","spaceID":"{team}"}' through A
    And it answers 201
    When token "m" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Denied","space":"{team}","certificateSigningRequest":"{csr}"}' through B
    Then it answers a 403 problem "forbidden"

  Scenario: The worker API refuses a malformed pool certificate request under the control plane
    When token "h" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Invalid","space":"{team}","certificateSigningRequest":"not-a-csr"}' through A
    Then it answers a 422 problem "validation-failed"

  @worker-pool-cloud:all
  Scenario: Four private workers register under a grant of four, and a fifth is refused
    Given the worker pool "a" is attached pool 1 on the worker pool cloud "aws"
    And the worker pool "b" is attached pool 2 on the worker pool cloud "aws"
    And the worker pool "c" is attached pool 1 on the worker pool cloud "azure"
    And the worker pool "d" is attached pool 1 on the worker pool cloud "gcp"
    And token "h" eventually reads 1 connected worker of the pool "a" through A
    And token "h" eventually reads 1 connected worker of the pool "b" through B
    And token "h" eventually reads 1 connected worker of the pool "c" through A
    And token "h" eventually reads 1 connected worker of the pool "d" through B
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Fifth","space":"{team}","certificateSigningRequest":"{csr}"}' through A
    And it answers 201
    And the answer's id names "fifth"
    And the answer's pool token names the pool "fifth" and certifies the key of "csr", kept as "fifth"
    And the owner "k5" binds the pool of the certificate "fifth" with the key of "csr" through A
    And it answers 204
    When the launcher "e0" registers as slot 0 of the owner "k5" with the key of "csr" and the certificate "fifth" through A
    Then it answers a 403 problem "limit-reached"
    And the problem names the limit "private-workers" of the organization at 4

  @worker-pool-cloud:all
  Scenario: An organization at the Business default admits three private workers and refuses a fourth
    Given the businessAdmin key is exchanged through A for token "biz"
    And a certificate signing request for a P-256 key is kept as "csr2"
    And token "biz" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}One","certificateSigningRequest":"{csr}"}' through A
    And it answers 201
    And the answer's id names "one"
    And the answer's pool token names the pool "one" and certifies the key of "csr", kept as "one"
    And token "biz" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Two","certificateSigningRequest":"{csr2}"}' through B
    And it answers 201
    And the answer's id names "two"
    And the answer's pool token names the pool "two" and certifies the key of "csr2", kept as "two"
    And the owner "k1" binds the pool of the certificate "one" with the key of "csr" through A
    And the owner "k2" binds the pool of the certificate "two" with the key of "csr2" through B
    When the launcher "a0" registers as slot 0 of the owner "k1" with the key of "csr" and the certificate "one" through A
    And the launcher "a1" registers as slot 1 of the owner "k1" with the key of "csr" and the certificate "one" through B
    And the launcher "b0" registers as slot 0 of the owner "k2" with the key of "csr2" and the certificate "two" through A
    Then it answers 200
    When the launcher "b1" registers as slot 1 of the owner "k2" with the key of "csr2" and the certificate "two" through B
    Then it answers a 403 problem "limit-reached"
    And the problem names the limit "private-workers" of the organization at 3

  @worker-pool-cloud:aws
  Scenario: Two pools in one cluster each run only their own space's stack
    Given the worker pool "a" is attached pool 1 on the worker pool cloud "aws"
    And the worker pool "b" is attached pool 2 on the worker pool cloud "aws"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"{prefix}One","description":"","inheritEntities":true,"parentSpace":"{space}"}' through A
    And the answer's id is the space "first"
    And token "h" sends "POST /api/v1/spaces" with '{"name":"{prefix}Two","description":"","inheritEntities":true,"parentSpace":"{space}"}' through B
    And the answer's id is the space "second"
    And a Git repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}one",{infra.source},"space":"{first}","workerPool":"{a}","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}two",{infra.source},"space":"{second}","workerPool":"{b}","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/{prefix}one/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "one"
    And token "h" sends "POST /api/v1/stacks/{prefix}two/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "two"
    Then token "h" eventually reads the run "one" in the state "FINISHED" through B
    And token "h" eventually reads the run "two" in the state "FINISHED" through A
    And the run "one" ran on a worker of the pool "a"
    And the run "two" ran on a worker of the pool "b"
    Given the otherAccount key is exchanged through A for token "o"
    When token "o" sends "POST /api/v1/stacks" with '{"input":{"provider":"GIT","name":"{prefix}foreign","repository":"infra","branch":"main","workerPool":"{a}"},"manageState":false}' through A
    Then it answers a 422 problem "validation-failed"
    And the problem refuses the field "/input/workerPool" as "not-found"

  @worker-pool-cloud:all
  Scenario: Runs on Amazon EKS, Azure AKS and Google Cloud GKE finish at the same time
    Given the worker pool "a" is attached pool 1 on the worker pool cloud "aws"
    And the worker pool "b" is attached pool 2 on the worker pool cloud "aws"
    And the worker pool "c" is attached pool 1 on the worker pool cloud "azure"
    And the worker pool "d" is attached pool 1 on the worker pool cloud "gcp"
    And a Git repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}a",{infra.source},"space":"{team}","workerPool":"{a}","autodeploy":true,"vendorConfig":{"opentofu":{}},"beforePlan":["sleep 60"]},"manageState":true}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}b",{infra.source},"space":"{team}","workerPool":"{b}","autodeploy":true,"vendorConfig":{"opentofu":{}},"beforePlan":["sleep 60"]},"manageState":true}' through B
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}c",{infra.source},"space":"{team}","workerPool":"{c}","autodeploy":true,"vendorConfig":{"opentofu":{}},"beforePlan":["sleep 60"]},"manageState":true}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}d",{infra.source},"space":"{team}","workerPool":"{d}","autodeploy":true,"vendorConfig":{"opentofu":{}},"beforePlan":["sleep 60"]},"manageState":true}' through B
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/{prefix}a/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "ra"
    And token "h" sends "POST /api/v1/stacks/{prefix}b/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "rb"
    And token "h" sends "POST /api/v1/stacks/{prefix}c/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "rc"
    And token "h" sends "POST /api/v1/stacks/{prefix}d/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "rd"
    Then the runs "ra", "rb", "rc" and "rd" were all running at one moment
    And token "h" eventually reads the run "ra" in the state "FINISHED" through A
    And token "h" eventually reads the run "rb" in the state "FINISHED" through B
    And token "h" eventually reads the run "rc" in the state "FINISHED" through A
    And token "h" eventually reads the run "rd" in the state "FINISHED" through B
    And the run "ra" ran on a worker of the pool "a"
    And the run "rb" ran on a worker of the pool "b"
    And the run "rc" ran on a worker of the pool "c"
    And the run "rd" ran on a worker of the pool "d"

  Scenario Outline: A run on the <cloud> pool plans and applies
    Given the worker pool "p" is attached pool 1 on the worker pool cloud "<cloud>"
    And a Git repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "<cloud>"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}<cloud>",{infra.source},"space":"{team}","workerPool":"{p}","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through A
    And it answers 201
    When token "h" sends "POST /api/v1/stacks/{prefix}<cloud>/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FINISHED" through A
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, PLANNING, APPLYING, FINISHED"
    And the run "run" ran on a worker of the pool "p"

    @worker-pool-cloud:aws
    Examples: Amazon EKS
      | cloud |
      | aws   |

    @worker-pool-cloud:azure
    Examples: Azure AKS
      | cloud |
      | azure |

    @worker-pool-cloud:gcp
    Examples: Google Cloud GKE
      | cloud |
      | gcp   |

  Scenario Outline: Work for a stopped <cloud> pool waits and is never rerouted, then finishes once the pool returns
    Given the worker pool "p" is attached pool 1 on the worker pool cloud "<cloud>"
    And the worker pool "q" is attached pool 1 on the worker pool cloud "<other>"
    And a Git repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "<cloud>"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}stopped",{infra.source},"space":"{team}","workerPool":"{p}","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through A
    And it answers 201
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"{prefix}running",{infra.source},"space":"{team}","workerPool":"{q}","autodeploy":true,"vendorConfig":{"opentofu":{}}},"manageState":true}' through B
    And it answers 201
    And the worker controller of the worker pool cloud "<cloud>" is stopped
    When token "h" sends "POST /api/v1/stacks/{prefix}stopped/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "rp"
    And token "h" sends "POST /api/v1/stacks/{prefix}running/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "rq"
    Then token "h" eventually reads the run "rq" in the state "FINISHED" through B
    And the run "rq" ran on a worker of the pool "q"
    And the run "rp" stays unclaimed with no worker for 120 seconds
    When the worker controller of the worker pool cloud "<cloud>" is started again
    Then token "h" eventually reads the run "rp" in the state "FINISHED" through A
    And the run "rp" ran on a worker of the pool "p"

    @worker-pool-cloud:all
    Examples: Amazon EKS stopped, Azure AKS running
      | cloud | other |
      | aws   | azure |

    @worker-pool-cloud:all
    Examples: Azure AKS stopped, Google Cloud GKE running
      | cloud | other |
      | azure | gcp   |

    @worker-pool-cloud:all
    Examples: Google Cloud GKE stopped, Amazon EKS running
      | cloud | other |
      | gcp   | aws   |

@postgres @objectstore @vcs @docker @tofu
Feature: Workflow command templates rendered by the runner
  A stack's repository replaces OpenTofu's built-in commands with
  .infraweave/workflow.yml, whose nine keys are text templates. The runner
  reads the file from the project root before initialization, checks
  every key before any command runs, and renders each phase's commands
  with the run's parameters when the phase runs, every value it embeds
  one shell word. A real launcher of a private pool runs each run in a
  container of {runner.opentofu} with the newest
  OpenTofu the version catalogue lists. The release indexes serve the
  recorded fixtures; the accountAdmin key is space-admin on the account's top
  space. Stack infra lives in legacy, keeps its state in its workspace and
  runs on the pool; its configuration has a terraform_data resource
  alone, so no provider is downloaded, but where a scenario needs one.
  ref: decision 0024
  ref: decision 0008

  Background:
    Given the release indexes serve the recorded fixtures
    And two infraweave servers, A and B, on one database
    And the accountAdmin key is exchanged through A for token "h"
    And token "h" eventually reads the OpenTofu versions through A as the fixture's stable releases newest first
    And a certificate signing request for a P-256 key is kept as "csr"
    And token "h" sends "POST /api/v1/worker-pools" with '{"name":"Builders","space":"legacy","certificateSigningRequest":"{csr}"}' through A
    And the answer's id names "pool"
    And token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A
    And token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B

  @op:runTrigger @case:success
  Scenario: A workspace name a shell would split into a command reaches the plan command as one word
    The workspace name x&touch$IFS@pwned, unquoted, would run touch @pwned
    in the background of the echo. The plan command echoes the name and
    plans only when no @pwned exists.
    Given a Git repository "infra" with the files:
      | main.tf                  | resource "terraform_data" "this" {\n  input = "one"\n}\n |
      | .infraweave/workflow.yml | init: tofu init -input=false -lock-timeout=${{ lockTimeout }}\nworkspaceSelect: tofu workspace select ${{ workspaceName }}\nworkspaceNew: tofu workspace new ${{ workspaceName }}\nplan: echo plan in workspace ${{ workspaceName }} && test ! -e @pwned && tofu plan -input=false -lock=${{ lock }} -out=${{ planFileName }}\nshowState: tofu show -json\nshowPlan: tofu show -json ${{ planFileName }}\ngetOutputs: tofu output -json\napply: tofu apply -input=false ${{ planFileName }}\ndestroy: tofu destroy -auto-approve -input=false\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{"workspace":"x&touch$IFS@pwned"}}},"manageState":false}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through A
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, PLANNING, UNCONFIRMED"
    And token "h" reads the run "run"'s PLANNING log through B, which holds "plan in workspace x&touch$IFS@pwned\n" and not "plan in workspace x\n"

  @op:runTrigger @case:failure
  Scenario: A workflow file whose template does not type-check fails the run in INITIALIZING, naming the key and its range
    Given a Git repository "infra" with the files:
      | main.tf                  | resource "terraform_data" "this" {\n  input = "one"\n}\n |
      | .infraweave/workflow.yml | init: tofu init -input=false -lock-timeout=${{ lockTimeout }}\nworkspaceSelect: tofu workspace select ${{ workspaceName }}\nworkspaceNew: tofu workspace new ${{ workspaceName }}\nplan: tofu plan -input=false -lock=${{ lock + 1 }} -out=${{ planFileName }}\nshowState: tofu show -json\nshowPlan: tofu show -json ${{ planFileName }}\ngetOutputs: tofu output -json\napply: tofu apply -input=false ${{ planFileName }}\ndestroy: tofu destroy -auto-approve -input=false\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{}}},"manageState":false}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "FAILED" through A
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, FAILED"
    And the answer's last state transition's note is "The workflow file .infraweave/workflow.yml cannot be used: a template does not check: plan (line 4): 1:39: found no matching overload for '_+_' applied to '(bool, int)'."

  @op:runTrigger @op:runConfirm @case:success
  Scenario Outline: An OpenTofu stack's concise setting decides whether its built-in apply prints per-resource progress
    With no workflow file the run renders the built-in templates. With
    concise on, the newest OpenTofu the catalogue lists takes -concise on
    plan and apply, so the apply prints its summary but no "Creating..."
    or "Creation complete" line per resource.
    Given a Git repository "infra" with the files:
      | main.tf | resource "terraform_data" "this" {\n  input = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{"concise":<concise>}}},"manageState":false}' through B
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "run"
    Then token "h" eventually reads the run "run" in the state "UNCONFIRMED" through A
    When token "h" sends "POST /api/v1/stacks/infra/runs/confirm" with '{"run":"{run}"}' through A
    Then it answers 200
    And token "h" eventually reads the run "run" in the state "FINISHED" through B
    And token "h" reads the run "run"'s APPLYING log through A, which holds "<holds>" and not "<lacks>"

    Examples:
      | concise | holds                                        | lacks                      |
      | true    | Apply complete!                              | terraform_data.this: Creat |
      | false   | terraform_data.this: Creation complete after | Error                      |

  @op:runTrigger @op:stack @case:failure
  Scenario: An OpenTofu stack's read-only lock file fails the init that would have to change it
    The repository locks no provider, so tofu init -lockfile=readonly
    refuses to record the one its configuration needs, where a plain init
    writes the lock file.
    Given a Git repository "infra" with the files:
      | main.tf | terraform {\n  required_providers {\n    local = {\n      source  = "hashicorp/local"\n      version = "2.9.1"\n    }\n  }\n}\n\nresource "local_file" "this" {\n  filename = "one"\n  content  = "one"\n}\n |
    And the head of "main" of "infra" is kept as "seed"
    And token "h" sends "POST /api/v1/stacks" with '{"input":{"name":"Infra","repository":"infra","branch":"main","provider":"GIT","repositoryURL":"{infra.url}","space":"legacy","workerPool":"{pool}","vendorConfig":{"opentofu":{"lockfileReadonly":true}}},"manageState":false}' through B
    And it answers 201
    And the answer's vendorConfig.lockfileReadonly is 'true'
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through B
    And the answer's id names "locked"
    Then token "h" eventually reads the run "locked" in the state "FAILED" through A
    And the answer's history is the states "QUEUED, READY, PREPARING, INITIALIZING, FAILED"
    And the answer's runtimeConfig.opentofu.lockfileReadonly is 'true'
    And token "h" reads the run "locked"'s INITIALIZING log through A, which holds "Provider dependency changes detected" and not "OpenTofu has been successfully initialized"
    When token "h" sends "PATCH /api/v1/stacks/infra" with '{"vendorConfig":{"opentofu":{"lockfileReadonly":false}}}' through B
    Then it answers 200
    And the answer's vendorConfig.lockfileReadonly is 'false'
    When token "h" sends "POST /api/v1/stacks/infra/runs" with '{"commitSha":"{seed}"}' through A
    And the answer's id names "open"
    Then token "h" eventually reads the run "open" in the state "UNCONFIRMED" through B
    And token "h" reads the run "open"'s INITIALIZING log through A, which holds "OpenTofu has been successfully initialized" and not "Provider dependency changes detected"

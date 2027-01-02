SHELL := /bin/bash
.DEFAULT_GOAL := help

# Built outside any parent go.work: local runs match CI.
export GOWORK := off

GO ?= go
# FIPS=1 is what the fips-only CI job runs: every binary, the test binaries
# and the one under acceptance, is built with the certified FIPS 140-3 Go
# Cryptographic Module, and every process, the go command's included, runs
# with fips140=only, so a call to MD5, SHA-1 or another refused algorithm
# fails where it is made.
# ref: decision 0016
ifeq ($(FIPS),1)
export GOFIPS140 := certified
export GODEBUG := fips140=only
endif
GOLANGCI_LINT ?= golangci-lint
MODULE := $(shell GOWORK=off $(GO) list -m)
COVER_DIR := cover
BIN_DIR := bin
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo devel)
COMMIT ?= $(shell git rev-parse HEAD 2>/dev/null)
BUILD_DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w -X $(MODULE)/internal/platform/buildinfo.version=$(VERSION) -X $(MODULE)/internal/platform/buildinfo.commit=$(COMMIT) -X $(MODULE)/internal/platform/buildinfo.buildDate=$(BUILD_DATE)
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64

## help: list targets
help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## //' | column -t -s ':'

## init: rename the module after creating a repository from the template (make init NAME=<repo>)
init:
	@test -n "$(NAME)" || { echo "usage: make init NAME=<repository name>"; exit 1; }
	@grep -rl --exclude-dir=.git infraweave . | xargs sed -i.bak 's/infraweave/$(NAME)/g'
	@find . -name '*.bak' -not -path './.git/*' -delete
	$(GO) mod tidy
	@echo "renamed to github.com/weaveplatform/$(NAME); review README.md and CODEOWNERS"

## mod-download: download every module the build, the tests and the go run tools need, retrying the module proxy (CI then builds from the module cache alone)
mod-download:
	$(GO) run ./tools/gomoddownload $(GO_RUN_TOOLS)

## fmt: apply the formatters configured in .golangci.yml
fmt:
	$(GOLANGCI_LINT) fmt --config .golangci.yml ./...

## lint: golangci-lint over the whole module, and sig-check
lint: sig-check
	$(GOLANGCI_LINT) run --config .golangci.yml --new=false --fix=false ./...

## actionlint: actionlint, with shellcheck over each run script, on every workflow in .github/workflows
actionlint:
	@command -v shellcheck >/dev/null || { echo "actionlint: shellcheck is not on PATH, and actionlint skips run scripts without it"; exit 1; }
	$(GO) run $(ACTIONLINT)

## sig-check: no Go function signature wrapped that fits on one line of golines' max-len (internal/devtools/sigcheck)
sig-check:
	$(GO) run ./tools/sigcheck .

## sig-join: join each Go function signature that fits on one line of golines' max-len
sig-join:
	$(GO) run ./tools/sigcheck -w .

# The compiler's internal/ rule stops type-checking, and golangci-lint then
# reports nothing else, so the package that breaks it is linted on its own.
DEPGUARD_FIXTURES := test/depguard
FIXTURE_LINT = $(GOLANGCI_LINT) run --config $(CURDIR)/.golangci.yml --fix=false --issues-exit-code=0 \
	--show-stats=false --output.text.path=stdout --output.text.colors=false \
	--output.text.print-issued-lines=false --output.sarif.path=/dev/null

## lint-fixtures: prove each depguard rule, the time.Sleep ban and the read ban fire, on the test/depguard module
lint-fixtures:
	@cd $(DEPGUARD_FIXTURES) && { \
		$(FIXTURE_LINT) $$($(GO) list -e ./... | grep -v '/leak$$' | sed 's|^$(MODULE)|.|'); \
		$(FIXTURE_LINT) ./internal/stacks/leak; \
	} 2>&1 | grep -v '^level=' | sed -E -f normalize.sed | sort | diff -u expected.txt - \
		&& echo "lint-fixtures: every rule fired as expected.txt says"

## vet: go vet
vet:
	$(GO) vet ./...

## test: every TestUnit test but the repository-wide ones of PACKAGES, by default ./..., one go test per package on Go's test cache, coverage to cover/unit (infraweave-lab unit); ALL=1 turns the cache off and shuffles, as make gate does
# Go's cache reruns only the packages whose test binary, opened files or
# read variables changed and replays the rest, coverage included, so only
# a full run, ALL=1 or make gate, adds -count=1 -shuffle=on.
# ref: docs/testing/go-unit-tests.md
PACKAGES ?= ./...
ALL ?=
test:
	@rm -rf $(COVER_DIR)/unit
	$(LAB) unit $(LAB_FIPS) --packages '$(PACKAGES)'$(if $(filter 1,$(ALL)), --all)

## cover: merge every coverage profile and GOCOVERDIR under cover/ and enforce .testcoverage.yml (>=95% total, >=90% per package)
# The unit and native runs write text profiles, coverage.out, and the
# acceptance runs GOCOVERDIRs, which covdata turns into one more. Every
# run's mode is atomic, so the profiles join under one mode line, and
# go-test-coverage merges the blocks several of them hold.
cover:
	@set -euo pipefail; \
	profiles=$$(find $(COVER_DIR) -mindepth 2 -name coverage.out ! -path '$(COVER_DIR)/.merged/*' | sort); \
	dirs=$$(find $(COVER_DIR) -mindepth 2 -name 'covmeta.*' ! -path '$(COVER_DIR)/.merged/*' -exec dirname {} \; | sort -u | paste -sd, -); \
	if [ -z "$$profiles$$dirs" ]; then echo "no coverage data; run make test first"; exit 1; fi; \
	rm -rf $(COVER_DIR)/.merged && mkdir -p $(COVER_DIR)/.merged; \
	if [ -n "$$dirs" ]; then \
		$(GO) tool covdata textfmt -i=$$dirs -o=$(COVER_DIR)/.merged/covdata.out; \
		profiles="$$profiles $(COVER_DIR)/.merged/covdata.out"; \
	fi; \
	for f in $$profiles; do \
		[ "$$(head -n 1 "$$f")" = "mode: atomic" ] || { echo "$$f is not of mode atomic"; exit 1; }; \
	done; \
	{ echo "mode: atomic"; for f in $$profiles; do sed 1d "$$f"; done; } > $(COVER_DIR)/coverage.out
	$(GO) tool go-test-coverage --config=.testcoverage.yml

## vuln: govulncheck (version pinned in go.mod's tool block, kept current with everything else)
vuln:
	$(GO) tool govulncheck ./...

## build: cross-compile every cmd/* binary for each release platform into bin/ (CGO disabled)
build:
	@mkdir -p $(BIN_DIR)
	@for d in $$(find cmd -mindepth 1 -maxdepth 1 -type d); do \
		name=$${d#cmd/}; \
		for p in $(PLATFORMS); do \
			os=$${p%/*}; arch=$${p#*/}; ext=; [ $$os = windows ] && ext=.exe; \
			echo "$$name $$os/$$arch"; \
			CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags "$(LDFLAGS)" \
				-o $(BIN_DIR)/$$name-$$os-$$arch$$ext ./$$d || exit 1; \
		done; \
	done

# infraweave-lab is the only entry point to the acceptance suites. It is
# built and run outside FIPS mode; with FIPS=1, --fips puts the go test it
# starts under the certified module.
# ref: decision 0016
LAB = $(if $(filter 1,$(FIPS)),env -u GOFIPS140 -u GODEBUG )$(GO) run ./tools/infraweave-lab
LAB_FIPS = $(if $(filter 1,$(FIPS)),--fips)

## accept: the acceptance suites through infraweave-lab run: make accept CAPABILITY_PROFILE=<name> runs one capability profile of test/lab/hosting-environments/local-machine (scim-protocol-compliance, policy-workflows on Terraform-owned Docker services, ...) in full, and make accept PARALLEL_JOB_PARTITION=<partition> one parallel job partition of product-feature-acceptance (core, identity, ...); with neither, the parallel job partitions infraweave-lab select-tests selects for the working tree against origin/main, each run whole, as a pull request's product-feature-acceptance jobs run them, each partition into cover/accept-<partition> with their cucumber.json joined in cover/accept, then go-acceptance-packages, on Go's test cache, into cover/go-acceptance-packages; ALL=1 runs every partition in full and go-acceptance-packages with the cache off and shuffled, as make gate does (INFRAWEAVE_ACCEPT_TAGS='@a or (@b and not @c)' narrows a run with Cucumber's or, and, not and parentheses, and fails when it selects no scenario)
# The test selection goes to cover/test-selection.json; infraweave-lab select-tests --format text
# prints its reasons for a reader. Without gh, or with no maps of main
# published, the test selection selects everything under rule maps, so a local run
# never runs less than a pull request's would.
# ref: docs/testing/README.md
accept:
	@rm -rf $(COVER_DIR)/accept $(COVER_DIR)/accept-* $(COVER_DIR)/test-selection.json
ifneq ($(strip $(CAPABILITY_PROFILE)),)
	$(LAB) run --hosting-environment local-machine --capability-profile $(CAPABILITY_PROFILE) $(LAB_FIPS)
else ifneq ($(strip $(PARALLEL_JOB_PARTITION)),)
	$(LAB) run --hosting-environment local-machine --capability-profile product-feature-acceptance \
		--parallel-job-partition $(PARALLEL_JOB_PARTITION) $(LAB_FIPS)
else
	@set -euo pipefail; \
	selection=; \
	if [ "$(ALL)" != 1 ]; then \
		mkdir -p $(COVER_DIR); \
		$(LAB) select-tests > $(COVER_DIR)/test-selection.json; \
		selection=$(COVER_DIR)/test-selection.json; \
		$(LAB) select-tests --read "$$selection" --format text; \
	fi; \
	for p in $$($(LAB) matrix parallel-job-partitions --names $${selection:+--test-selection "$$selection"}); do \
		$(LAB) run --hosting-environment local-machine --capability-profile product-feature-acceptance \
			--parallel-job-partition "$$p" $(LAB_FIPS) $${selection:+--test-selection "$$selection"}; \
		mv $(COVER_DIR)/accept $(COVER_DIR)/accept-$$p; \
	done; \
	mkdir -p $(COVER_DIR)/accept; \
	shopt -s nullglob; \
	reports=($(COVER_DIR)/accept-*/cucumber.json); \
	if [ $${#reports[@]} -eq 0 ]; then \
		echo '[]' > $(COVER_DIR)/accept/cucumber.json; \
	else \
		jq -s add "$${reports[@]}" > $(COVER_DIR)/accept/cucumber.json; \
	fi
	$(LAB) run --hosting-environment local-machine --capability-profile go-acceptance-packages $(LAB_FIPS)$(if $(filter 1,$(ALL)), --all)
endif

## accept-go-packages: every non-feature TestAcc, including captures and real PostgreSQL contracts, through infraweave-lab run --capability-profile go-acceptance-packages
accept-go-packages:
	$(LAB) run --hosting-environment local-machine --capability-profile go-acceptance-packages $(LAB_FIPS)

## accept-stress: make accept under the stress INFRAWEAVE_ACCEPT_STRESS names, by default a fifth of the signed uploads refused, 500ms on each object store request and half a CPU for each run container (make accept-stress PARALLEL_JOB_PARTITION=runs)
# The default applies only here: a variable this file sets is not exported,
# so make accept runs unstressed unless the environment names a stress.
# ref: decision 0016
INFRAWEAVE_ACCEPT_STRESS ?= refuse=0.2,latency=500ms,cpus=0.5
accept-stress:
	INFRAWEAVE_ACCEPT_STRESS='$(INFRAWEAVE_ACCEPT_STRESS)' $(MAKE) accept PARALLEL_JOB_PARTITION=$(PARALLEL_JOB_PARTITION)

# PRODUCTS are the Spacelift products with a reference; specref --product
# picks each one's reference directory, inventory outputs and parity
# baseline. Narrow it to run a target for one product (PRODUCTS=flows).
PRODUCTS := deploy flows
# PRODUCT is the one product scaffold copies from.
PRODUCT ?= deploy

## reference-fetch: refresh each product's snapshots and sources.lock.yaml (network; terraform for deploy; pins from the lock unless overridden by SPECREF_*)
reference-fetch:
	@for p in $(PRODUCTS); do $(GO) run ./tools/specref fetch --product $$p || exit 1; done

## vendors-fixtures: record the vendors' release indexes as the index readers' test fixtures (reaches the internet)
vendors-fixtures:
	$(GO) run ./tools/vendorsfixtures internal/vendors/adapters/index/testdata

## iac-fixtures: record Terraform's and OpenTofu's plans as the plan parser's test fixtures (runs Docker; reaches the releases' download sites on a cold cache)
iac-fixtures:
	$(GO) run ./tools/planfixtures internal/iac/plan/testdata

## scaffold: copy one reference tag into an API fragment and rebundle (make scaffold [PRODUCT=flows] TAG=Stacks FAMILY=stacks [FORCE=1])
scaffold:
	@test -n "$(TAG)" -a -n "$(FAMILY)" || { echo "usage: make scaffold [PRODUCT=<deploy|flows>] TAG=<reference tag> FAMILY=<fragment name>"; exit 1; }
	$(GO) run ./tools/specref scaffold --product $(PRODUCT) --tag "$(TAG)" --out api/src/api/paths-$(FAMILY).yaml $(if $(FORCE),--force)
	$(MAKE) bundle

## bundle: merge api/src/<service>/*.yaml fragments into api/<service>.openapi.yaml
bundle:
	$(GO) run ./tools/openapi-bundle --src api/src --out api

# Run from its own module graph rather than as a go.mod tool: built against
# ours, its dependencies would be upgraded past what it was released with.
# deps-refresh.yml moves it to the latest release.
OAPI_CODEGEN := github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0

# Run from its own module graph for the same reason as oapi-codegen;
# deps-refresh.yml moves it to the latest release.
ACTIONLINT := github.com/rhysd/actionlint/cmd/actionlint@v1.7.12

# Every package@version a target runs with go run. go.mod does not list
# their modules, so make mod-download fetches each one's graph by name.
GO_RUN_TOOLS := $(OAPI_CODEGEN) $(ACTIONLINT)

# One per api/src/<service>/; each needs api/oapi-{server,client}-<service>.yaml.
# registry is left out: its document describes hand-written routes, the
# registry protocol's, and generates no server or client.
SPECS := $(filter-out registry,$(patsubst api/src/%/info.yaml,%,$(wildcard api/src/*/info.yaml)))

DATA_VIEW := docs/implementation/tiers.md
CATALOGUE := internal/features/core/catalogue/catalogue.gen.go
ACTIONS := internal/access/api/actions.gen.go
AUDIT_ACTIONS := internal/platform/audit/actions.gen.go

## generate: bundle the specs, generate each strict chi server, Go client and 501 stubs, the action catalogue, the audit actions, the worker chart's pool schema, and render the docs/data view
generate: bundle
	@for s in $(SPECS); do \
		echo "generate $$s"; \
		$(GO) run $(OAPI_CODEGEN) -config api/oapi-server-$$s.yaml api/$$s.openapi.yaml || exit 1; \
		$(GO) run $(OAPI_CODEGEN) -config api/oapi-client-$$s.yaml api/$$s.openapi.yaml || exit 1; \
		$(GO) run ./tools/stubgen internal/platform/gen/$$s/server.gen.go api/$$s.openapi.yaml || exit 1; \
	done
	$(GO) run $(OAPI_CODEGEN) -config api/oapi-client-controller.yaml api/api.openapi.yaml
	$(GO) run ./tools/specref actions --generated $(ACTIONS)
	$(GO) run ./tools/specref audit-actions --generated $(AUDIT_ACTIONS)
	$(GO) run ./tools/dataview docs/data $(DATA_VIEW) $(CATALOGUE)
	$(GO) run ./tools/infraweave-image runner generate
	$(GO) run ./tools/workerchart

## verify-generate: fail if the committed bundles, generated code or docs/data view differ from what make generate writes
verify-generate: generate
	@git diff --exit-code -- api/*.openapi.yaml internal/platform/gen internal/agent/wire pkg/client $(DATA_VIEW) $(CATALOGUE) $(ACTIONS) $(AUDIT_ACTIONS) internal/platform/runnerimages deploy/helm/infraweave-workers/values.schema.json || \
		{ echo "generated files are stale; run make generate and commit the result"; exit 1; }

## reference: regenerate each product's OpenAPI reference and coverage report from its snapshots
reference:
	@for p in $(PRODUCTS); do $(GO) run ./tools/specref generate --product $$p || exit 1; done

## reference-inventory: regenerate each product's inventory: the GraphQL register and the data-model inventory report (deploy), the SDK register (flows)
reference-inventory:
	@for p in $(PRODUCTS); do $(GO) run ./tools/specref inventory --product $$p || exit 1; done

## verify-reference: fail if a committed reference, the data-model inventory report, an inventory register or the action catalogue is not what the snapshots generate
verify-reference:
	@for p in $(PRODUCTS); do \
		$(GO) run ./tools/specref check --product $$p && \
		$(GO) run ./tools/specref inventory --check --product $$p || exit 1; \
	done
	$(GO) run ./tools/specref actions --check --generated $(ACTIONS)

## parity: print, for each product, every reference operation's outcome (served, served with divergence, superseded, missing) and the infraweave-only ones by tag, each request field, response field and enum value they lack and each response field no code sets, and how they differ from api/parity-baseline.<product>.json
parity:
	@for p in $(PRODUCTS); do $(GO) run ./tools/specref parity --product $$p --list || exit 1; done

## verify-parity: fail when a served operation diverges unrecorded or is superseded, a baseline does not accept a missing operation, handler, field, enum value or field value, accepts one that is closed or for a reason that does not hold, or capabilities.json claims a state other than cover/accept/cucumber.json shows
verify-parity:
	@for p in $(PRODUCTS); do $(GO) run ./tools/specref parity --product $$p --states --check || exit 1; done

## parity-baseline: rewrite each api/parity-baseline.<product>.json without the gaps that are closed and with the new ones under an empty reason, which you must give
parity-baseline:
	@for p in $(PRODUCTS); do $(GO) run ./tools/specref parity --product $$p --write-baseline || exit 1; done

## terraform-validate-cloud-roots: terraform validate each cloud-platform lab root under test/terraform/cloud (the landing zones, object-storage-drivers, the KMS live tests, the managed cloud worker identities and each managed cloud worker stage)
## terraform-validate-hosted-vcs-providers: terraform validate each VCS lab root under test/terraform/hosted-vcs-providers (vcs-provider-integration.yml)
## terraform-test-deploy-modules: terraform validate and terraform test each product module under deploy/terraform/modules and each example under deploy/terraform/examples that has a tests/ directory, against mock providers
# Each root initializes without its backend and against its committed lock
# file, which init must not change, so a provider bump missing from a lock
# fails here. The roots share one plugin cache. Managed cloud worker roots
# nest a cluster/ and a deployment/ stage under each cloud. GitHub's release
# host refuses a provider download for a moment now and then, so init tries
# three times, 5 s then 15 s apart; validate does not retry, so a
# configuration error fails at once.
TERRAFORM_ROOTS_CLOUD = $(sort $(dir $(wildcard test/terraform/cloud/*/versions.tf test/terraform/cloud/*/*/versions.tf test/terraform/cloud/workers/*/*/versions.tf)))
TERRAFORM_ROOTS_HOSTED_VCS_PROVIDERS = $(sort $(dir $(wildcard test/terraform/hosted-vcs-providers/*/versions.tf)))
# The product modules whose terraform test files run against mock
# providers, so no cloud is reached. Each is initialized against its
# committed lock file, as the roots are.
TERRAFORM_TESTED_DEPLOY_MODULES = $(sort $(patsubst %tests/,%,$(dir $(wildcard deploy/terraform/modules/*/*/tests/*.tftest.hcl deploy/terraform/examples/*/*/tests/*.tftest.hcl))))
TF_PLUGIN_CACHE_DIR ?= $(CURDIR)/.terraform.d/plugin-cache
export TF_PLUGIN_CACHE_DIR
define terraform-validate-roots
	@mkdir -p $(TF_PLUGIN_CACHE_DIR)
	@for r in $(1); do \
		echo "terraform validate $$r"; \
		for wait in 5 15 0; do \
			terraform -chdir=$$r init -backend=false -input=false -lockfile=readonly > /dev/null && break; \
			[ $$wait -gt 0 ] || exit 1; \
			echo "terraform init $$r failed; retrying in $$wait s"; sleep $$wait; \
		done; \
		terraform -chdir=$$r validate -no-color > /dev/null || exit 1; \
	done
endef

terraform-validate-cloud-roots:
	$(call terraform-validate-roots,$(TERRAFORM_ROOTS_CLOUD))

terraform-validate-hosted-vcs-providers:
	$(call terraform-validate-roots,$(TERRAFORM_ROOTS_HOSTED_VCS_PROVIDERS))

terraform-test-deploy-modules:
	$(call terraform-validate-roots,$(TERRAFORM_TESTED_DEPLOY_MODULES))
	@for r in $(TERRAFORM_TESTED_DEPLOY_MODULES); do \
		echo "terraform test $$r"; \
		terraform -chdir=$$r test -no-color || exit 1; \
	done

## docs-check: the repository-wide tests, TestUnitRepository... of internal/devtools/docscheck: the documentation tree, the test names, the vocabulary and the Python allowlist
docs-check:
	$(GO) test -count=1 -run '^TestUnitRepository' ./internal/devtools/docscheck

## gate: everything CI runs, in order, as a full run: the cache off and the tests shuffled
gate: ALL := 1
gate: docs-check vet lint actionlint lint-fixtures terraform-validate-cloud-roots terraform-validate-hosted-vcs-providers terraform-test-deploy-modules test accept verify-parity verify-reference verify-generate cover vuln build

.PHONY: help init docs-check fmt lint actionlint sig-check sig-join lint-fixtures terraform-validate-cloud-roots terraform-validate-hosted-vcs-providers terraform-test-deploy-modules vet test accept accept-go-packages accept-stress reference-fetch scaffold vendors-fixtures iac-fixtures bundle generate verify-generate reference reference-inventory verify-reference parity verify-parity parity-baseline cover vuln build gate

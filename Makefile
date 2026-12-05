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
	bash .github/actions/go-mod-download/download.sh $(GO_RUN_TOOLS)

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

## test: every TestUnit test (race, shuffle) of PACKAGES, by default ./...; coverage to cover/unit; TEST_JSON=<file> also keeps go test -json there
# A pull request's unit jobs set PACKAGES to the plan's unit packages as
# directories (./internal/x), which keep a large selection under Windows'
# command-line limit. With TEST_JSON, go test prints JSON events, which tee
# keeps for the merge queue's miss report and jq turns back into output for
# the log. -json reports as -v does, so the log leaves out each test's
# start and pass lines; a line that is not an event passes through as it is.
PACKAGES ?= ./...
TEST_JSON ?=
TEST_JSON_TEXT := . as $$line | try (fromjson | select(.Action == "output" or .Action == "build-output") | .Output \
	| select(test("^ *(=== (RUN|PAUSE|CONT|NAME) |--- (PASS|SKIP): )") | not)) catch ($$line + "\n")
test:
	@rm -rf $(COVER_DIR)/unit && mkdir -p $(COVER_DIR)/unit
	$(if $(TEST_JSON),set -o pipefail; )$(GO) test -race -shuffle=on -count=1 -run '^TestUnit' -cover -coverpkg=$(MODULE)/... $(if $(TEST_JSON),-json) $(PACKAGES) -args -test.gocoverdir=$(CURDIR)/$(COVER_DIR)/unit$(if $(TEST_JSON), | tee $(TEST_JSON) | jq -R -j '$(TEST_JSON_TEXT)')

## cover: merge every cover/* directory and enforce .testcoverage.yml (>=95% total, >=90% per package)
cover:
	@dirs=$$(find $(COVER_DIR) -mindepth 1 -maxdepth 1 -type d ! -name '.merged' | paste -sd, -); \
	if [ -z "$$dirs" ]; then echo "no coverage data; run make test first"; exit 1; fi; \
	rm -rf $(COVER_DIR)/.merged && mkdir -p $(COVER_DIR)/.merged && \
	$(GO) tool covdata merge -i=$$dirs -o=$(COVER_DIR)/.merged && \
	$(GO) tool covdata textfmt -i=$(COVER_DIR)/.merged -o=$(COVER_DIR)/coverage.out && \
	$(GO) tool covdata percent -i=$(COVER_DIR)/.merged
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

## accept: every TestAcc test: the Gherkin features against the built binary, with Docker dependencies (make accept PARTITION=core|identity|terraform-plans|terraform-vcs|terraform|run-credentials|runs|integrations for one CI partition, vcs-lab for the labs', scim-compliance for the SCIM compliance job; INFRAWEAVE_ACCEPT_TAGS='@a or (@b and not @c)' narrows it with Cucumber's or, and, not and parentheses, or godog's , && ~, and fails when it selects no scenario); coverage and cucumber.json to cover/accept
# atomic matches the counter mode -race forces on the unit run; covdata
# refuses to merge profiles whose modes differ.
# Feature partitions run Gherkin alone; accept-native runs captures and the
# TestAcc suites beside the code. With no PARTITION, ordinary scenarios run;
# Terraform-provisioned labs require their explicit batches.
# Explicit partitions and native acceptance have independent sixty-minute
# package deadlines in CI, including certified FIPS, well above the longest
# partition, so a slow runner never times out a passing suite. The
# unpartitioned local convenience command runs every partition in one
# process, so its deadline is twice that.
# ref: decision 0016
ACCEPT_FEATURES_ONLY = $(strip $(PARTITION))
ACCEPT_TIMEOUT ?= $(if $(PARTITION),60m,120m)
accept:
	@rm -rf $(COVER_DIR)/accept && mkdir -p $(COVER_DIR)/accept
	INFRAWEAVE_ACCEPT_PARTITION=$(PARTITION) $(GO) test -count=1 -timeout $(ACCEPT_TIMEOUT) -run '$(if $(ACCEPT_FEATURES_ONLY),^TestAccFeatures$$,^TestAcc)' -covermode=atomic -cover -coverpkg=$(MODULE)/... $(if $(ACCEPT_FEATURES_ONLY),./test/acceptance,./...) -args -test.gocoverdir=$(CURDIR)/$(COVER_DIR)/accept

## accept-native: every non-feature TestAcc, including captures and real PostgreSQL contracts
accept-native:
	@rm -rf $(COVER_DIR)/native && mkdir -p $(COVER_DIR)/native
	INFRAWEAVE_ACCEPT_PARTITION= $(GO) test -count=1 -timeout 60m -run '^TestAcc' -skip '^TestAccFeatures$$' -covermode=atomic -cover -coverpkg=$(MODULE)/... ./... -args -test.gocoverdir=$(CURDIR)/$(COVER_DIR)/native

## accept-stress: make accept under the stress INFRAWEAVE_ACCEPT_STRESS names, by default a fifth of the signed uploads refused, 500ms on each object store request and half a CPU for each run container (make accept-stress PARTITION=runs)
# The default applies only here: a variable this file sets is not exported,
# so make accept runs unstressed unless the environment names a stress.
# ref: decision 0016
INFRAWEAVE_ACCEPT_STRESS ?= refuse=0.2,latency=500ms,cpus=0.5
accept-stress:
	INFRAWEAVE_ACCEPT_STRESS='$(INFRAWEAVE_ACCEPT_STRESS)' $(MAKE) accept PARTITION=$(PARTITION)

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
	$(GO) run ./tools/vendorsfixtures internal/vendors/internal/index/testdata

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
OAPI_CODEGEN := github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.8.2

# Run from its own module graph for the same reason as oapi-codegen;
# deps-refresh.yml moves it to the latest release.
ACTIONLINT := github.com/rhysd/actionlint/cmd/actionlint@v1.7.12

# Every package@version a target runs with go run. go.mod does not list
# their modules, so make mod-download fetches each one's graph by name.
GO_RUN_TOOLS := $(OAPI_CODEGEN) $(ACTIONLINT)

# One per api/src/<service>/; each needs api/oapi-{server,client}-<service>.yaml.
SPECS := $(patsubst api/src/%/info.yaml,%,$(wildcard api/src/*/info.yaml))

DATA_VIEW := docs/implementation/tiers.md
CATALOGUE := internal/features/catalogue.gen.go
ACTIONS := internal/access/api/actions.gen.go

## generate: bundle the specs, generate each strict chi server, Go client and 501 stubs, the action catalogue, the worker chart's pool schema, and render the docs/data view
generate: bundle
	@for s in $(SPECS); do \
		echo "generate $$s"; \
		$(GO) run $(OAPI_CODEGEN) -config api/oapi-server-$$s.yaml api/$$s.openapi.yaml || exit 1; \
		$(GO) run $(OAPI_CODEGEN) -config api/oapi-client-$$s.yaml api/$$s.openapi.yaml || exit 1; \
		$(GO) run ./tools/stubgen internal/platform/gen/$$s/server.gen.go api/$$s.openapi.yaml || exit 1; \
	done
	$(GO) run $(OAPI_CODEGEN) -config api/oapi-client-controller.yaml api/api.openapi.yaml
	$(GO) run ./tools/specref actions --generated $(ACTIONS)
	$(GO) run ./tools/dataview docs/data $(DATA_VIEW) $(CATALOGUE)
	python3 deploy/images/imagectl.py generate
	$(GO) run ./tools/workerchart

## verify-generate: fail if the committed bundles, generated code or docs/data view differ from what make generate writes
verify-generate: generate
	@git diff --exit-code -- api/*.openapi.yaml internal/platform/gen internal/agent/wire pkg/client $(DATA_VIEW) $(CATALOGUE) $(ACTIONS) internal/platform/runnerimages deploy/helm/infraweave-workers/values.schema.json || \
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

## parity: print, for each product, every reference operation's outcome (served, served with divergence, superseded, missing) and the infraweave-only ones by tag, and how they differ from api/parity-baseline.<product>.json
parity:
	@for p in $(PRODUCTS); do $(GO) run ./tools/specref parity --product $$p --list || exit 1; done

## verify-parity: fail when a served operation diverges unrecorded or is superseded, a baseline is stale, or capabilities.json claims a state other than cover/accept/cucumber.json shows
verify-parity:
	@for p in $(PRODUCTS); do $(GO) run ./tools/specref parity --product $$p --states --check || exit 1; done

## parity-baseline: rewrite each api/parity-baseline.<product>.json to accept the current parity report, keeping recorded reasons (review the diff)
parity-baseline:
	@for p in $(PRODUCTS); do $(GO) run ./tools/specref parity --product $$p --write-baseline || exit 1; done

## labs-cloud: terraform validate each cloud-platform lab root under test/terraform/platform (the landing zones, objectstore-cloud, the KMS live tests, the managed cloud worker identities and each managed cloud worker stage)
## labs-vcs: terraform validate each VCS lab root under test/terraform/vcs (vcs-lab)
# Each root initializes without its backend and against its committed lock
# file, which init must not change, so a provider bump missing from a lock
# fails here. The roots share one plugin cache. Managed cloud worker roots
# nest a cluster/ and a deployment/ stage under each cloud. GitHub's release
# host refuses a provider download for a moment now and then, so init tries
# three times, 5 s then 15 s apart; validate does not retry, so a
# configuration error fails at once.
LAB_ROOTS_CLOUD = $(sort $(dir $(wildcard test/terraform/platform/*/versions.tf test/terraform/platform/*/*/versions.tf test/terraform/platform/workers/*/*/versions.tf)))
LAB_ROOTS_VCS = $(sort $(dir $(wildcard test/terraform/vcs/*/versions.tf)))
TF_PLUGIN_CACHE_DIR ?= $(CURDIR)/.terraform.d/plugin-cache
export TF_PLUGIN_CACHE_DIR
define validate-labs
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

labs-cloud:
	$(call validate-labs,$(LAB_ROOTS_CLOUD))

labs-vcs:
	$(call validate-labs,$(LAB_ROOTS_VCS))

## docs-check: links, report headers and decision statuses under docs/ (internal/devtools/docscheck)
docs-check:
	$(GO) test -count=1 -run '^TestUnitDocs$$' ./internal/devtools/docscheck

## gate: everything CI runs, in order
gate: docs-check vet lint actionlint lint-fixtures labs-cloud labs-vcs test accept verify-parity verify-reference verify-generate cover vuln build

.PHONY: help init docs-check fmt lint actionlint sig-check sig-join lint-fixtures labs-cloud labs-vcs vet test accept accept-native accept-stress reference-fetch scaffold vendors-fixtures iac-fixtures bundle generate verify-generate reference reference-inventory verify-reference parity verify-parity parity-baseline cover vuln build gate

-- Registry: an account's modules.
-- ref: decisions 0004, 0005, 0014 and 0022

-- A module of an account, created from a repository. id is its ULID and
-- slug its immutable ID, terraform-<provider>-<name>, which names it in
-- the API and in its registry address. space_id, worker_pool_id and
-- vcs_integration_id have no foreign key because spaces, worker pools and
-- VCS integrations belong to other domains: a module holds its space and
-- its worker pool while it is written, and those domains ask the
-- registry's guards before a delete or a move. vcs_integration_id is an
-- integration the VCS domain found bindable when the module was written,
-- NULL for one that uses its provider's default; the VCS domain's delete
-- of an integration clears it and sets vcs_detached in the same
-- transaction. tracked_commit is the head commit of the tracked branch,
-- resolved when a create or a branch change writes the row, which the
-- commit search field reads by its first seven characters. version is
-- raised by every write of the row, and a module's ETag is derived from
-- it.
CREATE TABLE modules (
    account_id                  uuid        NOT NULL,
    id                          uuid        NOT NULL,
    slug                        text        NOT NULL,
    name                        text        NOT NULL,
    terraform_provider          text        NOT NULL,
    space_id                    uuid        NOT NULL,
    provider                    text        NOT NULL,
    namespace                   text        NOT NULL DEFAULT '',
    repository                  text        NOT NULL,
    repository_url              text,
    branch                      text        NOT NULL,
    project_root                text,
    sparse_checkout_paths       text[],
    labels                      text[]      NOT NULL DEFAULT '{}',
    description                 text,
    workflow_tool               text        NOT NULL,
    administrative              boolean     NOT NULL DEFAULT false,
    is_disabled                 boolean     NOT NULL DEFAULT false,
    local_preview_enabled       boolean     NOT NULL DEFAULT false,
    protect_from_deletion       boolean     NOT NULL DEFAULT false,
    skip_vendor_binary_download boolean     NOT NULL DEFAULT false,
    github_action_deploy        boolean     NOT NULL DEFAULT true,
    runner_image                text,
    public                      boolean     NOT NULL DEFAULT false,
    worker_pool_id              uuid,
    vcs_integration_id          uuid,
    vcs_detached                boolean     NOT NULL DEFAULT false,
    tracked_commit              text,
    version                     bigint      NOT NULL DEFAULT 1,
    created_at                  timestamptz NOT NULL DEFAULT now(),
    updated_at                  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, id),
    UNIQUE (account_id, slug),
    UNIQUE (account_id, name, terraform_provider)
);

-- A space's and a worker pool's guards ask for the modules that name them.
CREATE INDEX modules_space ON modules (account_id, space_id);
CREATE INDEX modules_worker_pool ON modules (account_id, worker_pool_id)
    WHERE worker_pool_id IS NOT NULL;

-- A caller's star on a module: the actor, a member or an API key, whose
-- own view and search answer the module starred.
CREATE TABLE module_stars (
    account_id uuid NOT NULL,
    module_id  uuid NOT NULL,
    actor_kind text NOT NULL,
    actor_id   uuid NOT NULL,
    PRIMARY KEY (account_id, module_id, actor_kind, actor_id),
    FOREIGN KEY (account_id, module_id) REFERENCES modules (account_id, id) ON DELETE CASCADE
);

-- A context's attachment to a module, which the configuration domain
-- decides and hands to the registry. context_id has no foreign key
-- because contexts belong to the configuration domain, which locks the
-- context's row while it writes one, and removes them through the
-- registry before the context is deleted. Contexts attached to a module
-- sort by priority, lowest first; auto marks one an autoattach label made.
CREATE TABLE module_context_attachments (
    account_id uuid        NOT NULL,
    id         uuid        NOT NULL,
    module_id  uuid        NOT NULL,
    context_id uuid        NOT NULL,
    priority   integer     NOT NULL DEFAULT 0,
    auto       boolean     NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, id),
    UNIQUE (account_id, module_id, context_id),
    FOREIGN KEY (account_id, module_id) REFERENCES modules (account_id, id) ON DELETE CASCADE
);

-- A context's delete, its guards and the orphan count read its modules.
CREATE INDEX module_context_attachments_context ON module_context_attachments (account_id, context_id);

-- A policy's attachment to a module, which the policies domain decides
-- and hands to the registry. policy_id has no foreign key because
-- policies belong to the policies domain, which locks the policy's row
-- while it writes one, and removes them through the registry before the
-- policy is deleted. auto marks one an autoattach label made.
CREATE TABLE module_policy_attachments (
    account_id uuid        NOT NULL,
    id         uuid        NOT NULL,
    module_id  uuid        NOT NULL,
    policy_id  uuid        NOT NULL,
    auto       boolean     NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, id),
    UNIQUE (account_id, module_id, policy_id),
    FOREIGN KEY (account_id, module_id) REFERENCES modules (account_id, id) ON DELETE CASCADE
);

-- A policy's delete, its guards and the orphan count read its modules.
CREATE INDEX module_policy_attachments_policy ON module_policy_attachments (account_id, policy_id);

-- An AWS integration's attachment to a module, which the cloud domain
-- decides and hands to the registry. integration_id has no foreign key
-- because integrations belong to the cloud domain, which holds the
-- integration's row while it writes one, and removes them through the
-- registry in the integration's delete.
CREATE TABLE module_aws_attachments (
    account_id     uuid        NOT NULL,
    id             uuid        NOT NULL,
    module_id      uuid        NOT NULL,
    integration_id uuid        NOT NULL,
    read           boolean     NOT NULL,
    write          boolean     NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, id),
    UNIQUE (account_id, module_id, integration_id),
    FOREIGN KEY (account_id, module_id) REFERENCES modules (account_id, id) ON DELETE CASCADE
);

-- An integration's delete, its views and the orphan count read its modules.
CREATE INDEX module_aws_attachments_integration ON module_aws_attachments (account_id, integration_id);

-- An Azure integration's attachment to a module, kept as
-- module_aws_attachments keeps an AWS one's; subscription_id is the
-- attachment's own subscription, NULL for the integration's default.
CREATE TABLE module_azure_attachments (
    account_id      uuid        NOT NULL,
    id              uuid        NOT NULL,
    module_id       uuid        NOT NULL,
    integration_id  uuid        NOT NULL,
    read            boolean     NOT NULL,
    write           boolean     NOT NULL,
    subscription_id text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, id),
    UNIQUE (account_id, module_id, integration_id),
    FOREIGN KEY (account_id, module_id) REFERENCES modules (account_id, id) ON DELETE CASCADE
);

-- An integration's delete, its views and the orphan count read its modules.
CREATE INDEX module_azure_attachments_integration ON module_azure_attachments (account_id, integration_id);

-- A module's own config element: an environment variable, or a file
-- mounted in the workspace when file_mount is set, named by name, the
-- variable's name or the file's path. value_sealed is its value, sealed
-- to its row, and checksum the SHA-256 of the value as saved, which a
-- write-only element answers in its place.
CREATE TABLE module_config_elements (
    account_id   uuid        NOT NULL,
    module_id    uuid        NOT NULL,
    name         text        NOT NULL,
    file_mount   boolean     NOT NULL,
    value_sealed bytea       NOT NULL,
    checksum     text        NOT NULL,
    write_only   boolean     NOT NULL,
    file_mode    text,
    description  text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, module_id, name),
    FOREIGN KEY (account_id, module_id) REFERENCES modules (account_id, id) ON DELETE CASCADE
);

-- A public GPG key an account registers to sign its provider versions.
-- id is its ULID and key_id its primary key's long key ID, 16 upper-case
-- hexadecimal characters, which names it in the API. ascii_armor is the
-- armour as registered, served byte for byte to the tools that verify a
-- provider's checksums; it is a public key, so it is not sealed.
-- signing_subkey_ids are the long key IDs of its subkeys that may sign,
-- which a version's signing key may name in its place. A key is never
-- deleted: revoked_at and revoked_by record its revocation. version is
-- raised by every write of the row, and a key's ETag is derived from it.
CREATE TABLE gpg_keys (
    account_id         uuid        NOT NULL,
    id                 uuid        NOT NULL,
    key_id             text        NOT NULL,
    name               text        NOT NULL,
    description        text,
    ascii_armor        text        NOT NULL,
    signing_subkey_ids text[]      NOT NULL DEFAULT '{}',
    version            bigint      NOT NULL DEFAULT 1,
    created_by         text        NOT NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    revoked_by         text,
    revoked_at         timestamptz,
    PRIMARY KEY (account_id, id),
    -- A revoked key keeps its row, so it is never registered again.
    CONSTRAINT gpg_keys_key_id UNIQUE (account_id, key_id),
    CONSTRAINT gpg_keys_name UNIQUE (account_id, name)
);

-- A Terraform provider of an account, published to its private registry.
-- type is its ID and its registry address's last segment, unique in the
-- account. space_id has no foreign key because spaces belong to the
-- access domain: a provider holds its space while it is written, and the
-- access domain asks the registry's guard before a delete or a move.
-- labels are stored de-duplicated and sorted. A provider starts private.
-- version is raised by every write of the row, and a provider's ETag is
-- derived from it.
CREATE TABLE terraform_providers (
    account_id  uuid        NOT NULL,
    type        text        NOT NULL CHECK (type ~ '^[a-z0-9]+$'),
    space_id    uuid        NOT NULL,
    description text,
    labels      text[]      NOT NULL DEFAULT '{}',
    public      boolean     NOT NULL DEFAULT false,
    version     bigint      NOT NULL DEFAULT 1,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, type)
);

-- A version of a module, released from a commit of its repository.
-- number is the normalized semantic version and number_order its bytes in
-- semantic version precedence, which the versions list orders by. A
-- number is held while a PENDING or ACTIVE version carries it: a FAILED
-- one frees it for a new record, and several versions may share a
-- commit. commit is the commit as the module's repository resolved it.
-- archive_key names the version's archive in the modules object store
-- once it is built, with its SHA-256 and size. last_pulled_at is when the
-- registry protocol last answered a download of it, moved at most once a
-- minute.
-- ref: decision 0014 § "Module versions", § "Module protocol"; Spacelift as observed, 2026-12-19
CREATE TABLE module_versions (
    account_id     uuid        NOT NULL,
    module_id      uuid        NOT NULL,
    id             uuid        NOT NULL,
    number         text        NOT NULL,
    number_order   bytea       NOT NULL,
    state          text        NOT NULL CHECK (state IN ('PENDING', 'ACTIVE', 'FAILED')),
    commit         jsonb       NOT NULL,
    triggered_by   text,
    archive_key    text,
    archive_sha256 text,
    archive_size   bigint,
    metadata       jsonb,
    -- The PARSE run that parses the version's metadata on a worker, for a
    -- module that names a runner image. It has no foreign key because
    -- runs belong to the runs domain; the orphan count finds one whose
    -- run is gone.
    parse_run_id   uuid,
    -- Whether the version is FAILED because its PARSE run did not finish;
    -- such a version keeps its number from a new release of it.
    parse_failed   boolean     NOT NULL DEFAULT false,
    notes          text,
    yanked_at      timestamptz,
    yanked_by      text,
    yank_note      text,
    created_at     timestamptz NOT NULL DEFAULT now(),
    -- When the version became ACTIVE, none before: a release's trigger
    -- policies are evaluated after it, and name the consumers of the
    -- version that was the highest until then.
    activated_at   timestamptz,
    -- The version's test cases as its configuration file named them,
    -- sealed to its row since a case's environment holds values; their
    -- number, which version_count repeats as the version shows it.
    test_cases_sealed bytea,
    test_count        integer NOT NULL DEFAULT 0,
    version_count     integer NOT NULL DEFAULT 0,
    last_pulled_at timestamptz,
    PRIMARY KEY (account_id, module_id, id),
    FOREIGN KEY (account_id, module_id) REFERENCES modules (account_id, id) ON DELETE CASCADE
);

-- A number is held by at most one PENDING or ACTIVE version of a module.
CREATE UNIQUE INDEX module_versions_held ON module_versions (account_id, module_id, number)
    WHERE state IN ('PENDING', 'ACTIVE');

-- The versions list pages by number, highest first.
CREATE INDEX module_versions_order ON module_versions (account_id, module_id, number_order DESC, created_at DESC);

-- A version a stack's tracked run resolved when it initialized, kept while
-- module_consumers points at the run. consumer_account_id is the stack's
-- account, which a shared or published module's own account is not. It,
-- stack_id and run_id have no foreign key because accounts, stacks and
-- runs belong to other domains: a record holds its stack, whose delete
-- removes its rows, and the purge of a deleted account removes the
-- account's.
-- ref: decision 0014 § "Module versions"; captures C380 and C381
CREATE TABLE module_version_consumers (
    account_id          uuid        NOT NULL,
    module_id           uuid        NOT NULL,
    version_id          uuid        NOT NULL,
    consumer_account_id uuid        NOT NULL,
    stack_id            uuid        NOT NULL,
    run_id              uuid        NOT NULL,
    recorded_at         timestamptz NOT NULL,
    PRIMARY KEY (account_id, module_id, version_id, stack_id, run_id),
    FOREIGN KEY (account_id, module_id, version_id) REFERENCES module_versions (account_id, module_id, id) ON DELETE CASCADE
);

-- A stack's view, its delete and its next record read the stack's rows.
CREATE INDEX module_version_consumers_stack ON module_version_consumers (consumer_account_id, stack_id);

-- The runs whose versions a stack uses and consumes: used_run, its latest
-- tracked run to initialize, whose versions the stack shows; finished_run,
-- the last such run to finish, null before one does; and consumer_run, the
-- one of the two whose versions count the stack, used_run until that run
-- ends unfinished and finished_run from then on. The runs are named here
-- rather than marked on the versions they resolved, because a run that
-- resolved none has no version to mark. No column has a foreign key, as
-- in module_version_consumers.
-- ref: decision 0014 § "Module versions"; capture C381
CREATE TABLE module_consumers (
    account_id   uuid NOT NULL,
    stack_id     uuid NOT NULL,
    used_run     uuid NOT NULL,
    finished_run uuid,
    consumer_run uuid,
    PRIMARY KEY (account_id, stack_id)
);

-- A proposed local workspace of a module: the upload its test runs test,
-- whose ID is the upload's, and the test cases its configuration file
-- names, sealed to the row as a version's are, with the commit its runs
-- carry, the module's branch head, and who proposed it. It creates no
-- version.
-- ref: report 15 § 5.2
CREATE TABLE module_workspaces (
    account_id        uuid        NOT NULL,
    module_id         uuid        NOT NULL,
    id                uuid        NOT NULL,
    commit            jsonb       NOT NULL,
    triggered_by      text        NOT NULL,
    test_cases_sealed bytea,
    created_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, module_id, id),
    FOREIGN KEY (account_id, module_id) REFERENCES modules (account_id, id) ON DELETE CASCADE
);

-- A proposed change of a module: a commit pushed to a branch, tested
-- without a version, with the test cases its configuration file names,
-- sealed to the row as a version's are. A branch's commit is tested once,
-- however often its push is delivered.
-- ref: report 15 § 5.1
CREATE TABLE module_changes (
    account_id        uuid        NOT NULL,
    module_id         uuid        NOT NULL,
    id                uuid        NOT NULL,
    branch            text        NOT NULL,
    commit_sha        text        NOT NULL,
    commit            jsonb       NOT NULL,
    test_cases_sealed bytea       NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, module_id, id),
    UNIQUE (account_id, module_id, branch, commit_sha),
    FOREIGN KEY (account_id, module_id) REFERENCES modules (account_id, id) ON DELETE CASCADE
);

-- A test run of a module version, of a proposed local workspace or of a
-- proposed change, whichever of version_id, workspace_id and change_id is
-- set: the run the runs domain created for the
-- test case at test_index, in its configuration file's order,
-- with the case's ID, empty when it names none, its name and whether it
-- is negative, and whether it passed, NULL until the run ends. A
-- change's case has a row per retry, a version's and a workspace's one. run_id is
-- the runs domain's, a plain column the orphan count reads.
-- ref: decision 0014 § "Module versions"; report 15 § 5.1
CREATE TABLE module_version_test_runs (
    account_id   uuid        NOT NULL,
    module_id    uuid        NOT NULL,
    version_id   uuid,
    workspace_id uuid,
    change_id    uuid,
    run_id       uuid        NOT NULL,
    test_index integer     NOT NULL,
    test_id    text        NOT NULL,
    name       text        NOT NULL,
    negative   boolean     NOT NULL,
    passed     boolean,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, run_id),
    UNIQUE (account_id, module_id, version_id, test_index),
    UNIQUE (account_id, module_id, workspace_id, test_index),
    CHECK (num_nonnulls(version_id, workspace_id, change_id) = 1),
    FOREIGN KEY (account_id, module_id, version_id) REFERENCES module_versions (account_id, module_id, id) ON DELETE CASCADE,
    FOREIGN KEY (account_id, module_id, workspace_id) REFERENCES module_workspaces (account_id, module_id, id) ON DELETE CASCADE,
    FOREIGN KEY (account_id, module_id, change_id) REFERENCES module_changes (account_id, module_id, id) ON DELETE CASCADE
);

-- A change's test runs are read by the change.
CREATE INDEX module_version_test_runs_change ON module_version_test_runs (account_id, module_id, change_id);

-- A share of a module: one target that may consume it beyond its own
-- space, a space of the module's account in target_space_id or another
-- account of its organization in target_account_id, never both. Neither
-- has a foreign key, since spaces and accounts belong to the access
-- domain: a share holds its target space while it is written, and the
-- registry's space guard refuses the space's deletion while a share names
-- it; the registry's purge of a deleted account deletes the shares to it.
-- A share goes with its module.
-- ref: decision 0014 § "Sharing", § "Storage"
CREATE TABLE module_shares (
    account_id        uuid        NOT NULL,
    id                uuid        NOT NULL,
    module_id         uuid        NOT NULL,
    target_space_id   uuid,
    target_account_id uuid,
    created_at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, id),
    UNIQUE (account_id, module_id, target_space_id),
    UNIQUE (account_id, module_id, target_account_id),
    CHECK ((target_space_id IS NULL) <> (target_account_id IS NULL)),
    FOREIGN KEY (account_id, module_id) REFERENCES modules (account_id, id) ON DELETE CASCADE
);

-- A space's guard asks for the shares that name it, and a consumer's
-- listing and the registry protocol for the shares to an account.
CREATE INDEX module_shares_space ON module_shares (account_id, target_space_id)
    WHERE target_space_id IS NOT NULL;
CREATE INDEX module_shares_account ON module_shares (target_account_id)
    WHERE target_account_id IS NOT NULL;

-- A version of a Terraform provider, a draft until it is published and
-- revoked after. id is its ULID, the ID the API names it by. number is
-- unique for its provider whatever the status, so a deleted draft frees
-- its number and a revoked version never does. gpg_key_id is the
-- registered key that signs its SHA256SUMS. sums_* and signature_* are
-- the SHA256SUMS file and its detached signature as the publisher
-- declared them, each kept in the modules object store under its key.
-- verified_at and verification_failure record the last verification.
-- version is raised by every write of the row, and a version's ETag is
-- derived from it.
-- ref: decision 0014 § "Provider versions", § "Storage"; report 28 § 12.7
CREATE TABLE provider_versions (
    account_id           uuid        NOT NULL,
    id                   uuid        NOT NULL,
    provider_type        text        NOT NULL,
    number               text        NOT NULL,
    status               text        NOT NULL CHECK (status IN ('DRAFT', 'PUBLISHED', 'REVOKED')),
    protocol_versions    text[]      NOT NULL DEFAULT '{}',
    gpg_key_id           uuid        NOT NULL,
    description          text,
    sums_key             text        NOT NULL,
    sums_sha256          text        NOT NULL,
    sums_size            bigint      NOT NULL,
    signature_key        text        NOT NULL,
    signature_sha256     text        NOT NULL,
    signature_size       bigint      NOT NULL,
    verified_at          timestamptz,
    verification_failure text,
    -- When the version was published; the provider's latest version is the
    -- PUBLISHED one published last.
    published_at         timestamptz,
    version              bigint      NOT NULL DEFAULT 1,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, id),
    CONSTRAINT provider_versions_number UNIQUE (account_id, provider_type, number),
    FOREIGN KEY (account_id, provider_type) REFERENCES terraform_providers (account_id, type),
    FOREIGN KEY (account_id, gpg_key_id) REFERENCES gpg_keys (account_id, id)
);
-- The versions each key signs, which the foreign key's checks read.
CREATE INDEX provider_versions_gpg_key ON provider_versions (account_id, gpg_key_id);

-- A platform a provider version is built for, once per OS and
-- architecture, with the zip archive declared for it, kept in the modules
-- object store under archive_key, and its binary's SHA-256. Neither the
-- OS nor the architecture is validated: Terraform validates them.
-- ref: decision 0014 § "Provider versions"
CREATE TABLE provider_version_platforms (
    account_id     uuid        NOT NULL,
    version_id     uuid        NOT NULL,
    os             text        NOT NULL,
    arch           text        NOT NULL,
    archive_key    text        NOT NULL,
    archive_sha256 text        NOT NULL,
    archive_size   bigint      NOT NULL,
    binary_sha256  text        NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, version_id, os, arch),
    FOREIGN KEY (account_id, version_id) REFERENCES provider_versions (account_id, id)
);

-- A documentation file of a provider version. key is its path in the
-- archive it was uploaded in, which the API names it by, filename its last
-- path element and type what its path makes it. Its content is an object
-- of the modules store under object_key, of size bytes. An upload replaces
-- every row of its version.
-- ref: decision 0014 § "Documentation", § "Storage"
CREATE TABLE provider_version_docs (
    account_id uuid   NOT NULL,
    version_id uuid   NOT NULL,
    key        text   NOT NULL,
    filename   text   NOT NULL,
    type       text   NOT NULL CHECK (type IN ('UNKNOWN', 'OVERVIEW', 'RESOURCE', 'DATA_SOURCE')),
    object_key text   NOT NULL,
    size       bigint NOT NULL,
    PRIMARY KEY (account_id, version_id, key),
    FOREIGN KEY (account_id, version_id) REFERENCES provider_versions (account_id, id)
);

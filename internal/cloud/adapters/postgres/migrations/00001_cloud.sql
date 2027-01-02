-- Cloud: each account's AWS and Azure integrations and the stacks they attach to.
-- ref: decisions 0004, 0006 and 0013

-- An integration lives in a space and names the role runs assume. space_id
-- has no foreign key because spaces belong to the access domain: an
-- integration holds its space while it is written, and deleting a space
-- asks whether an integration lives in it, which aws_integrations_space
-- answers. role_arn and external_id are plain text: neither grants
-- anything without the trust policy of the role. external_id is the
-- custom external ID a private worker assumes the role with, empty when
-- the generated one applies. worker_assume_with is the credential a
-- private worker assumes the role with: its own AWS identity, or the
-- run's OIDC federation token. legacy marks an integration bound to one
-- stack, which the stack's legacy AWS role made.
CREATE TABLE aws_integrations (
    account_id                     uuid        NOT NULL,
    id                             uuid        NOT NULL,
    space_id                       uuid        NOT NULL,
    name                           text        NOT NULL,
    role_arn                       text        NOT NULL,
    region                         text,
    duration_seconds               integer     NOT NULL,
    generate_credentials_in_worker boolean     NOT NULL DEFAULT false,
    worker_assume_with             text        NOT NULL DEFAULT 'WORKER_CREDENTIALS'
        CHECK (worker_assume_with IN ('WORKER_CREDENTIALS', 'RUN_TOKEN')),
    external_id                    text        NOT NULL DEFAULT '',
    labels                         text[]      NOT NULL DEFAULT '{}',
    autoattach_enabled             boolean     NOT NULL DEFAULT false,
    tag_assume_role                boolean     NOT NULL DEFAULT false,
    legacy                         boolean     NOT NULL DEFAULT false,
    created_at                     timestamptz NOT NULL DEFAULT now(),
    updated_at                     timestamptz NOT NULL DEFAULT now(),
    version                        bigint      NOT NULL DEFAULT 1,
    PRIMARY KEY (account_id, id),
    CONSTRAINT aws_integrations_name UNIQUE (account_id, name)
);

CREATE INDEX aws_integrations_space ON aws_integrations (account_id, space_id);

-- Auto-attachment finds an account's integrations by an autoattach label.
CREATE INDEX aws_integrations_labels ON aws_integrations USING gin (labels);

-- An attachment serves a stack's read phases, its write phases or both.
-- stack_id has no foreign key because stacks belong to the stacks domain:
-- an attachment holds its stack while it is written, and deleting the
-- stack deletes its attachments through the domain's StackGuard. The
-- partial unique indexes keep a stack at one read and one write
-- attachment, whichever integrations serve them.
CREATE TABLE aws_integration_attachments (
    account_id     uuid        NOT NULL,
    id             uuid        NOT NULL,
    integration_id uuid        NOT NULL,
    stack_id       uuid        NOT NULL,
    read           boolean     NOT NULL,
    write          boolean     NOT NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, id),
    CONSTRAINT aws_integration_attachments_pair UNIQUE (account_id, integration_id, stack_id),
    FOREIGN KEY (account_id, integration_id) REFERENCES aws_integrations (account_id, id)
        ON DELETE CASCADE,
    CHECK (read OR write)
);

CREATE UNIQUE INDEX aws_integration_attachments_read
    ON aws_integration_attachments (account_id, stack_id) WHERE read;
CREATE UNIQUE INDEX aws_integration_attachments_write
    ON aws_integration_attachments (account_id, stack_id) WHERE write;

-- An Azure integration lives in a space and names the multi-tenant Entra
-- application the installation created for a customer's tenant. space_id
-- has no foreign key, as for aws_integrations. tenant_id, application_id
-- and object_id are plain text: none grants anything without the
-- application's credential and the tenant's consent. tenant_id never
-- changes after creation. service_principal_object_id is NULL until the
-- application first gets credentials for the customer's tenant.
-- admin_consent_provided is an admin's statement, never checked against
-- Entra; consent_actor and consent_at are who made the latest statement,
-- or cleared it, and when. An integration with autoattach_enabled has a
-- default_subscription_id, which an automatic attachment uses.
--
-- credential_type is how the application authenticates runs. A
-- CLIENT_SECRET integration holds the application's current password in
-- client_secret_sealed, sealed to the row, with Graph's key ID and the
-- time it was stored; a rotation moves it to previous_client_secret_sealed,
-- resealed, and previous_client_secret_replaced_at is when its successor
-- was stored, which bounds how long a run may still hold it. A
-- FEDERATED_CREDENTIAL or WORKER_IDENTITY integration's application has
-- no password, and every secret column is NULL. rotation_failing_since is when the first
-- of the current run of failed rotations began, NULL while they succeed.
CREATE TABLE azure_integrations (
    account_id                         uuid        NOT NULL,
    id                                 uuid        NOT NULL,
    space_id                           uuid        NOT NULL,
    name                               text        NOT NULL,
    tenant_id                          text        NOT NULL,
    application_id                     text        NOT NULL,
    object_id                          text        NOT NULL,
    display_name                       text        NOT NULL,
    service_principal_object_id        text,
    default_subscription_id            text,
    labels                             text[]      NOT NULL DEFAULT '{}',
    autoattach_enabled                 boolean     NOT NULL DEFAULT false,
    admin_consent_provided             boolean     NOT NULL DEFAULT false,
    consent_actor                      text,
    consent_at                         timestamptz,
    credential_type                    text        NOT NULL DEFAULT 'CLIENT_SECRET'
        CHECK (credential_type IN ('CLIENT_SECRET', 'FEDERATED_CREDENTIAL', 'WORKER_IDENTITY')),
    client_secret_sealed               bytea,
    client_secret_key_id               text,
    client_secret_created_at           timestamptz,
    previous_client_secret_sealed      bytea,
    previous_client_secret_key_id      text,
    previous_client_secret_replaced_at timestamptz,
    rotation_failing_since             timestamptz,
    created_at                         timestamptz NOT NULL DEFAULT now(),
    updated_at                         timestamptz NOT NULL DEFAULT now(),
    version                            bigint      NOT NULL DEFAULT 1,
    PRIMARY KEY (account_id, id),
    CONSTRAINT azure_integrations_name UNIQUE (account_id, name),
    CHECK (NOT autoattach_enabled OR default_subscription_id IS NOT NULL),
    CHECK ((client_secret_sealed IS NULL) = (client_secret_key_id IS NULL)
        AND (client_secret_sealed IS NULL) = (client_secret_created_at IS NULL)),
    CHECK ((previous_client_secret_sealed IS NULL) = (previous_client_secret_key_id IS NULL)
        AND (previous_client_secret_sealed IS NULL) = (previous_client_secret_replaced_at IS NULL)),
    CHECK (credential_type = 'CLIENT_SECRET' OR (client_secret_sealed IS NULL
        AND previous_client_secret_sealed IS NULL))
);

CREATE INDEX azure_integrations_space ON azure_integrations (account_id, space_id);

-- The rotation task finds the integrations whose secret is due across
-- every account.
CREATE INDEX azure_integrations_rotation ON azure_integrations (client_secret_created_at)
    WHERE client_secret_created_at IS NOT NULL;

CREATE INDEX azure_integrations_labels ON azure_integrations USING gin (labels);

-- An Azure attachment serves a stack's read phases, its write phases or
-- both, with subscription_id overriding its integration's
-- default_subscription_id when set. stack_id has no foreign key, as for
-- aws_integration_attachments, and the partial unique indexes keep a
-- stack at one read and one write Azure attachment.
CREATE TABLE azure_integration_attachments (
    account_id      uuid        NOT NULL,
    id              uuid        NOT NULL,
    integration_id  uuid        NOT NULL,
    stack_id        uuid        NOT NULL,
    read            boolean     NOT NULL,
    write           boolean     NOT NULL,
    subscription_id text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, id),
    CONSTRAINT azure_integration_attachments_pair UNIQUE (account_id, integration_id, stack_id),
    FOREIGN KEY (account_id, integration_id) REFERENCES azure_integrations (account_id, id)
        ON DELETE CASCADE,
    CHECK (read OR write)
);

CREATE UNIQUE INDEX azure_integration_attachments_read
    ON azure_integration_attachments (account_id, stack_id) WHERE read;
CREATE UNIQUE INDEX azure_integration_attachments_write
    ON azure_integration_attachments (account_id, stack_id) WHERE write;

-- A stack's Google Cloud integration names the service account the
-- installation created for the stack in its own project, whose access
-- tokens, with token_scopes, the stack's runs receive. stack_id has no
-- foreign key, as for aws_integration_attachments: deleting the stack
-- deletes its integration through the domain's StackGuard. worker marks
-- an integration whose stack's private worker generates the token for
-- the customer's own service account through workload_identity_provider
-- instead, requesting an Azure managed identity's token for audience. No
-- column holds a token: the server mints one at each handover and keeps
-- it nowhere, and a worker's token never reaches the server.
-- ref: decision 0006 § "Google Cloud integration credentials"
CREATE TABLE gcp_integrations (
    account_id                 uuid        NOT NULL,
    stack_id                   uuid        NOT NULL,
    worker                     boolean     NOT NULL DEFAULT false,
    service_account_email      text        NOT NULL,
    service_account_unique_id  text,
    token_scopes               text[]      NOT NULL CHECK (cardinality(token_scopes) >= 1),
    workload_identity_provider text,
    audience                   text,
    created_at                 timestamptz NOT NULL DEFAULT now(),
    updated_at                 timestamptz NOT NULL DEFAULT now(),
    version                    bigint      NOT NULL DEFAULT 1,
    PRIMARY KEY (account_id, stack_id)
);

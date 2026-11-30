-- The SAML assertions an organization accepted, so none signs in twice.
-- ref: decision 0006 § "Human login"

-- Each accepted assertion's hash, the SHA-256 of its identity provider's
-- entity ID and its ID, until the assertion expires. The primary key
-- decides between two replicas given one assertion at once, and
-- authn.sessions.expire deletes a row once its assertion has expired, when
-- no identity provider's signature over it is current.
CREATE TABLE saml_assertions (
    organization_id uuid        NOT NULL REFERENCES organizations ON DELETE CASCADE,
    assertion_hash  bytea       NOT NULL CHECK (octet_length(assertion_hash) = 32),
    expires_at      timestamptz NOT NULL,
    PRIMARY KEY (organization_id, assertion_hash)
);
COMMENT ON TABLE saml_assertions IS
    'global: an assertion signs a person in at the organization, before any account admits the member';
-- authn.sessions.expire's scan for expired assertions.
CREATE INDEX saml_assertions_expires ON saml_assertions (expires_at);

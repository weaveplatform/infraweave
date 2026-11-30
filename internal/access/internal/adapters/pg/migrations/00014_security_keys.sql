-- Members' FIDO2 security keys, and the WebAuthn ceremonies that register
-- them and assert with them.
-- ref: decision 0006 § "Human login"

-- A member's security key: the credential's ID and its COSE public key, as
-- the authenticator answered them at registration, and the signature
-- counter its last assertion carried, which a later assertion must exceed
-- unless both are 0. backup_eligible is the credential's BE flag, which
-- never changes for one credential. A credential is registered once in an
-- organization.
CREATE TABLE security_keys (
    organization_id uuid        NOT NULL,
    member_id       uuid        NOT NULL,
    id              uuid        PRIMARY KEY,
    name            text        NOT NULL,
    credential_id   bytea       NOT NULL,
    public_key      bytea       NOT NULL,
    sign_count      bigint      NOT NULL DEFAULT 0 CHECK (sign_count BETWEEN 0 AND 4294967295),
    backup_eligible boolean     NOT NULL DEFAULT false,
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_used_at    timestamptz,
    UNIQUE (organization_id, credential_id),
    FOREIGN KEY (organization_id, member_id)
        REFERENCES members (organization_id, id) ON DELETE RESTRICT
);
COMMENT ON TABLE security_keys IS
    'global: a security key is its member''s, whichever accounts admit the member';
CREATE INDEX security_keys_member ON security_keys (organization_id, member_id);

-- A started registration or assertion, used once within five minutes:
-- its challenge, the member it is for, and what it is bound to, the
-- member's browser session or a held sign-in, which its finish must come
-- from too. authn.sessions.expire deletes it once it has ended.
CREATE TABLE security_key_challenges (
    id              uuid        PRIMARY KEY,
    organization_id uuid        NOT NULL,
    member_id       uuid        NOT NULL,
    session_id      uuid        REFERENCES sessions ON DELETE CASCADE,
    sso_request_id  uuid        REFERENCES sso_requests ON DELETE CASCADE,
    purpose         text        NOT NULL CHECK (purpose IN ('registration', 'assertion')),
    challenge       text        NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    expires_at      timestamptz NOT NULL,
    consumed_at     timestamptz,
    FOREIGN KEY (organization_id, member_id)
        REFERENCES members (organization_id, id) ON DELETE CASCADE,
    CHECK ((session_id IS NULL) <> (sso_request_id IS NULL))
);
COMMENT ON TABLE security_key_challenges IS
    'global: a ceremony proves a member of the organization, before or after any account admits it';
-- authn.sessions.expire's scan for ended challenges.
CREATE INDEX security_key_challenges_expires ON security_key_challenges (expires_at);
CREATE INDEX security_key_challenges_member ON security_key_challenges (organization_id, member_id);
CREATE INDEX security_key_challenges_session ON security_key_challenges (session_id);
CREATE INDEX security_key_challenges_sso_request ON security_key_challenges (sso_request_id);

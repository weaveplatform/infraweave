-- Terraform's login protocol: the codes its authorization endpoint
-- issues to a member's browser session, which the CLI redeems for a
-- token of a TERRAFORM_CLI session.
-- ref: decision 0014 § "Routes and packages"

-- An issued code, by its SHA-256: the member and the account of the
-- browser session it was issued from, with that session's original
-- authentication facts, the redirect URI and the S256 challenge the
-- request named, and its end. Redeeming it records the session it
-- issued, which a code presented again ends. authn.sessions.expire
-- deletes a code a day after its end.
CREATE TABLE terraform_login_codes (
    code_hash            bytea       PRIMARY KEY CHECK (octet_length(code_hash) = 32),
    organization_id      uuid        NOT NULL,
    account_id           uuid        NOT NULL,
    member_id            uuid        NOT NULL,
    redirect_uri         text        NOT NULL,
    code_challenge       text        NOT NULL,
    original_member      boolean,
    original_teams_known boolean     NOT NULL DEFAULT false,
    original_teams       text[]      CHECK (original_teams_known OR original_teams IS NULL),
    identity_provider_id uuid,
    idp_subject          text,
    created_at           timestamptz NOT NULL DEFAULT now(),
    expires_at           timestamptz NOT NULL,
    redeemed_at          timestamptz,
    session_id           uuid        REFERENCES sessions ON DELETE SET NULL,
    CHECK (session_id IS NULL OR redeemed_at IS NOT NULL)
);

CREATE INDEX terraform_login_codes_expires ON terraform_login_codes (expires_at);
CREATE INDEX terraform_login_codes_session ON terraform_login_codes (session_id)
    WHERE session_id IS NOT NULL;
CREATE INDEX terraform_login_codes_account ON terraform_login_codes (account_id);

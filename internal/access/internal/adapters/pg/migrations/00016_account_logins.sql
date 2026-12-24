-- What the views of a person show: the picture their identity provider
-- names, whether they own the organization, and their first login to each
-- account.
-- ref: decision 0006 § "Human login"

-- The https URL of the member's picture, as the identity provider of
-- their latest sign-in named it; empty when it named none.
ALTER TABLE members ADD COLUMN avatar_url text NOT NULL DEFAULT '';

-- Whether the identity's latest sign-in administered the organization: with
-- its provider's admin login, or as the admin the provider asserted. The
-- user list reads it without the session, which ends.
ALTER TABLE member_identities ADD COLUMN organization_admin boolean NOT NULL DEFAULT false;

-- The identities that signed in before the column: their latest session
-- says so, else the login they are recorded with.
UPDATE member_identities mi SET organization_admin = coalesce(
    (SELECT ss.idp_admin OR coalesce(p.admin_login = ss.login, false) FROM sessions ss
        WHERE ss.organization_id = mi.organization_id AND ss.identity_provider_id = p.id
            AND ss.member_id = mi.member_id AND ss.idp_subject = mi.subject
        ORDER BY ss.created_at DESC, ss.id DESC LIMIT 1),
    p.admin_login = mi.login, false)
FROM identity_providers p
WHERE p.organization_id = mi.organization_id AND p.id = mi.identity_provider_id;

-- The first time each member entered each account. It outlives the
-- member's admission and sessions, so a member removed and admitted again
-- keeps their first login, and the account's first user stays known.
CREATE TABLE account_logins (
    account_id      uuid        NOT NULL,
    organization_id uuid        NOT NULL,
    member_id       uuid        NOT NULL,
    first_login_at  timestamptz NOT NULL,
    PRIMARY KEY (account_id, member_id),
    FOREIGN KEY (organization_id, account_id)
        REFERENCES accounts (organization_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (organization_id, member_id)
        REFERENCES members (organization_id, id) ON DELETE RESTRICT
);
CREATE INDEX account_logins_account ON account_logins (organization_id, account_id);
CREATE INDEX account_logins_member ON account_logins (organization_id, member_id);

-- The logins that predate the table: a member's oldest session of the
-- account, and the last sign-in of an admitted member whose sessions are
-- gone, the earliest time either is known to have logged in.
INSERT INTO account_logins (account_id, organization_id, member_id, first_login_at)
SELECT account_id, organization_id, member_id, min(at) FROM (
    SELECT account_id, organization_id, member_id, created_at AS at FROM sessions
        WHERE actor_kind = 'user' AND account_id IS NOT NULL AND member_id IS NOT NULL
    UNION ALL
    SELECT u.account_id, u.organization_id, u.member_id, m.last_seen_at FROM account_users u
        JOIN members m ON m.organization_id = u.organization_id AND m.id = u.member_id
        WHERE m.last_seen_at IS NOT NULL
) known
GROUP BY account_id, organization_id, member_id;

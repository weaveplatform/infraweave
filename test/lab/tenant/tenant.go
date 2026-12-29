package tenant

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// Seed is one account of an organization and its first API key. The three
// IDs are UUIDs.
type Seed struct {
	Organization, OrganizationSlug string
	Account, AccountSlug           string
	Key                            string
	// Secret is the key's secret, of which the statements hold only the
	// digest.
	Secret string
	// Creator is who the records say made them, and the key's name and team.
	Creator string
	// Unbound leaves the key without a role on the account.
	Unbound bool
}

// SQL is the statements that insert the organization, with the Enterprise
// entitlement creating an organization gives it while billing is off, its
// account with the top space, legacy and system roles that creating an
// account gives it, and its key as space-admin of the top space, or leave
// them as they are.
func (s Seed) SQL() string {
	digest := sha256.Sum256([]byte(s.Secret))
	out := fmt.Sprintf(`
		INSERT INTO organizations (id, slug, name) VALUES ('%[1]s', '%[2]s', '%[2]s')
			ON CONFLICT DO NOTHING;
		INSERT INTO organization_entitlements (organization_id, tier) VALUES ('%[1]s', 'Enterprise')
			ON CONFLICT DO NOTHING;
		INSERT INTO accounts (organization_id, id, slug, name)
			VALUES ('%[1]s', '%[3]s', '%[4]s', '%[4]s') ON CONFLICT DO NOTHING;
		INSERT INTO spaces (account_id, id, slug, name, parent_id)
			VALUES ('%[3]s', '%[3]s', '%[4]s', '%[4]s', NULL),
				('%[3]s', gen_random_uuid(), 'legacy', 'legacy', '%[3]s')
			ON CONFLICT DO NOTHING;
		INSERT INTO space_closure (account_id, ancestor_id, descendant_id, depth)
			SELECT account_id, id, id, 0 FROM spaces WHERE account_id = '%[3]s'
			UNION ALL SELECT account_id, parent_id, id, 1 FROM spaces
				WHERE account_id = '%[3]s' AND parent_id IS NOT NULL
			ON CONFLICT DO NOTHING;
		INSERT INTO roles (account_id, id, slug, name, description, is_system)
			SELECT '%[3]s', gen_random_uuid(), slug, name, '', true FROM (VALUES
				('space-reader', 'Space reader'), ('space-writer', 'Space writer'),
				('space-admin', 'Space admin'), ('worker-pool-controller', 'Worker pool controller'),
				('drift-detection-manager', 'Drift detection manager')) AS r (slug, name)
			ON CONFLICT DO NOTHING;
		INSERT INTO api_keys (account_id, id, name, type, secret_hash, teams, creator)
			VALUES ('%[3]s', '%[5]s', '%[7]s', 'SECRET', '\x%[6]s', '{%[7]s}', '%[7]s')
			ON CONFLICT DO NOTHING;`,
		s.Organization, s.OrganizationSlug, s.Account, s.AccountSlug, s.Key,
		hex.EncodeToString(digest[:]), s.Creator)
	if s.Unbound {
		return out
	}
	return out + fmt.Sprintf(`
		INSERT INTO role_bindings (account_id, id, actor_kind, actor_id, role_id, space_id, origin,
				created_by)
			SELECT '%[1]s', gen_random_uuid(), 'api_key', '%[2]s', id, '%[1]s', 'binding', '%[3]s'
			FROM roles WHERE account_id = '%[1]s' AND slug = 'space-admin'
			ON CONFLICT DO NOTHING;`, s.Account, s.Key, s.Creator)
}

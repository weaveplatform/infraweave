package pg

import (
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
)

// organizationColumns are what an orgRow reads of the organization o, in
// its order: the session limits as whole seconds, 0 for the
// installation's.
const organizationColumns = `o.id, o.slug, o.name, o.created_at, o.mfa_enforced,
	coalesce(extract(epoch FROM o.session_max_age), 0)::bigint,
	coalesce(extract(epoch FROM o.session_idle_timeout), 0)::bigint`

// orgRow is an organization as organizationColumns read it.
type orgRow struct {
	o           organization.Organization
	maxAge, idl int64
}

// fields are the destinations of organizationColumns.
func (r *orgRow) fields() []any {
	return []any{&r.o.ID, &r.o.Slug, &r.o.Name, &r.o.CreatedAt, &r.o.MFAEnforced, &r.maxAge, &r.idl}
}

// value is the organization read.
func (r *orgRow) value() organization.Organization {
	r.o.SessionMaxAge = time.Duration(r.maxAge) * time.Second
	r.o.SessionIdleTimeout = time.Duration(r.idl) * time.Second
	return r.o
}

// scanOrgRow reads organizationColumns.
func scanOrgRow(r pgx.Row) (organization.Organization, error) {
	var o orgRow
	err := r.Scan(o.fields()...)
	return o.value(), err //nolint:wrapcheck // read names it
}

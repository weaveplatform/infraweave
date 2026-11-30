package scimserver

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/elimity-com/scim"
	"github.com/elimity-com/scim/filter"
	"github.com/elimity-com/scim/optional"
	parser "github.com/scim2/filter-parser/v2"

	core "github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
)

// The attributes each resource type filters on.
var (
	userFilters  = []string{core.FilterUserName, core.FilterExternalID, core.FilterDisplayName, core.FilterID}
	groupFilters = []string{core.FilterDisplayName, core.FilterExternalID, core.FilterID, core.FilterMember}
)

// The schema URIs a root query answers each resource with.
const (
	schemaUser  = "urn:ietf:params:scim:schemas:core:2.0:User"
	schemaGroup = "urn:ietf:params:scim:schemas:core:2.0:Group"
)

// users is the User resource type's handler.
type users struct {
	p   Provisioner
	log *slog.Logger
}

func (h users) Create(r *http.Request, attrs scim.ResourceAttributes) (scim.Resource, error) {
	u, err := h.p.CreateUser(r.Context(), scopeOf(r), attrs)
	return h.answer(r, u, err)
}

func (h users) Get(r *http.Request, id string) (scim.Resource, error) {
	u, err := h.p.User(r.Context(), scopeOf(r), id)
	return h.answer(r, u, err)
}

func (h users) GetAll(r *http.Request, params scim.ListRequestParams) (scim.Page, error) {
	return h.page(r, params.FilterValidator, params.StartIndex, params.Count)
}

func (h users) Search(r *http.Request, params scim.SearchParams) (scim.Page, error) {
	return h.page(r, params.FilterValidator, params.StartIndex, params.Count)
}

func (h users) page(r *http.Request, v *filter.Validator, start, count int) (scim.Page, error) {
	f, err := filterOf(v, userFilters)
	if err != nil {
		return scim.Page{}, scimError(r, h.log, err)
	}
	us, total, err := h.p.Users(r.Context(), scopeOf(r), f, start, min(count, MaxResults))
	if err != nil {
		return scim.Page{}, scimError(r, h.log, err)
	}
	out := scim.Page{TotalResults: total, Resources: make([]scim.Resource, 0, len(us))}
	for _, u := range us {
		out.Resources = append(out.Resources, userResource(u))
	}
	return out, nil
}

func (h users) Replace(r *http.Request, id string, attrs scim.ResourceAttributes) (scim.Resource, error) {
	u, err := h.p.ReplaceUser(r.Context(), scopeOf(r), id, attrs)
	return h.answer(r, u, err)
}

func (h users) Patch(r *http.Request, id string, ops []scim.PatchOperation) (scim.Resource, error) {
	cops, err := operations(ops)
	if err != nil {
		return scim.Resource{}, scimError(r, h.log, err)
	}
	u, err := h.p.PatchUser(r.Context(), scopeOf(r), id, cops)
	return h.answer(r, u, err)
}

func (h users) Delete(r *http.Request, id string) error {
	if err := h.p.DeleteUser(r.Context(), scopeOf(r), id); err != nil {
		return scimError(r, h.log, err)
	}
	return nil
}

func (h users) answer(r *http.Request, u core.User, err error) (scim.Resource, error) {
	if err != nil {
		return scim.Resource{}, scimError(r, h.log, err)
	}
	return userResource(u), nil
}

func userResource(u core.User) scim.Resource {
	return resource(u.ID.String(), u.ExternalID, u.Attributes(), u.ProvisionedAt, u.UpdatedAt)
}

// groups is the Group resource type's handler.
type groups struct {
	p   Provisioner
	log *slog.Logger
}

func (h groups) Create(r *http.Request, attrs scim.ResourceAttributes) (scim.Resource, error) {
	g, err := h.p.CreateGroup(r.Context(), scopeOf(r), attrs)
	return h.answer(r, g, err)
}

func (h groups) Get(r *http.Request, id string) (scim.Resource, error) {
	g, err := h.p.Group(r.Context(), scopeOf(r), id)
	return h.answer(r, g, err)
}

func (h groups) GetAll(r *http.Request, params scim.ListRequestParams) (scim.Page, error) {
	return h.page(r, params.FilterValidator, params.StartIndex, params.Count)
}

func (h groups) Search(r *http.Request, params scim.SearchParams) (scim.Page, error) {
	return h.page(r, params.FilterValidator, params.StartIndex, params.Count)
}

func (h groups) page(r *http.Request, v *filter.Validator, start, count int) (scim.Page, error) {
	f, err := filterOf(v, groupFilters)
	if err != nil {
		return scim.Page{}, scimError(r, h.log, err)
	}
	gs, total, err := h.p.Groups(r.Context(), scopeOf(r), f, start, min(count, MaxResults))
	if err != nil {
		return scim.Page{}, scimError(r, h.log, err)
	}
	out := scim.Page{TotalResults: total, Resources: make([]scim.Resource, 0, len(gs))}
	for _, g := range gs {
		out.Resources = append(out.Resources, groupResource(g))
	}
	return out, nil
}

func (h groups) Replace(r *http.Request, id string, attrs scim.ResourceAttributes) (scim.Resource, error) {
	g, err := h.p.ReplaceGroup(r.Context(), scopeOf(r), id, attrs)
	return h.answer(r, g, err)
}

func (h groups) Patch(r *http.Request, id string, ops []scim.PatchOperation) (scim.Resource, error) {
	cops, err := operations(ops)
	if err != nil {
		return scim.Resource{}, scimError(r, h.log, err)
	}
	g, err := h.p.PatchGroup(r.Context(), scopeOf(r), id, cops)
	return h.answer(r, g, err)
}

func (h groups) Delete(r *http.Request, id string) error {
	if err := h.p.DeleteGroup(r.Context(), scopeOf(r), id); err != nil {
		return scimError(r, h.log, err)
	}
	return nil
}

func (h groups) answer(r *http.Request, g core.Group, err error) (scim.Resource, error) {
	if err != nil {
		return scim.Resource{}, scimError(r, h.log, err)
	}
	return groupResource(g), nil
}

func groupResource(g core.Group) scim.Resource {
	return resource(g.ID.String(), g.ExternalID, g.Attributes(), g.CreatedAt, g.UpdatedAt)
}

// resource is a SCIM resource of attrs. It carries no meta.version, as
// the server serves no ETags.
func resource(id, externalID string, attrs map[string]any, created, modified time.Time) scim.Resource {
	out := scim.Resource{
		ID: id, Attributes: attrs,
		Meta: scim.Meta{Created: &created, LastModified: &modified},
	}
	if externalID != "" {
		out.ExternalID = optional.NewString(externalID)
	}
	return out
}

// root answers the queries of the server's root, GET / and POST /.search,
// across users and groups: the users first, then the groups.
type root struct {
	p       Provisioner
	log     *slog.Logger
	types   []scim.ResourceType
	baseURL string
}

func (h root) GetAll(r *http.Request, params scim.ListRequestParams) (scim.Page, error) {
	return h.page(r, r.URL.Query().Get("filter"), params.StartIndex, params.Count)
}

func (h root) Search(r *http.Request, params scim.SearchParams) (scim.Page, error) {
	return h.page(r, params.Filter, params.StartIndex, params.Count)
}

// page is the page of the users and groups raw selects, from start, of
// count. A filter selects the resource types it is valid for and can be
// read on; one none can read is invalidFilter.
func (h root) page(r *http.Request, raw string, start, count int) (scim.Page, error) {
	start, count = max(start, 1), min(max(count, 0), MaxResults)
	var uf, gf *core.Filter
	withUsers, withGroups := true, true
	if strings.TrimSpace(raw) != "" {
		withUsers, withGroups = false, false
		for _, rt := range scim.ValidateFilterForResourceTypes(raw, h.types) {
			switch rt.ResourceType.Name {
			case "User":
				f, err := filterOf(&rt.Validator, userFilters)
				uf, withUsers = f, err == nil
			case "Group":
				f, err := filterOf(&rt.Validator, groupFilters)
				gf, withGroups = f, err == nil
			}
		}
		if !withUsers && !withGroups {
			return scim.Page{}, scimError(r, h.log, fmt.Errorf("%w: %s", core.ErrInvalidFilter, raw))
		}
	}
	ctx, sc := r.Context(), scopeOf(r)
	out := scim.Page{Resources: []scim.Resource{}}
	users := 0
	if withUsers {
		us, total, err := h.p.Users(ctx, sc, uf, start, count)
		if err != nil {
			return scim.Page{}, scimError(r, h.log, err)
		}
		users, out.TotalResults = total, total
		for _, u := range us {
			out.Resources = append(out.Resources, h.rooted(userResource(u), "User", "/Users", schemaUser))
		}
	}
	if withGroups {
		gs, total, err := h.p.Groups(ctx, sc, gf, max(start-users, 1), count-len(out.Resources))
		if err != nil {
			return scim.Page{}, scimError(r, h.log, err)
		}
		out.TotalResults += total
		for _, g := range gs {
			out.Resources = append(out.Resources, h.rooted(groupResource(g), "Group", "/Groups", schemaGroup))
		}
	}
	return out, nil
}

// rooted is res with the schemas, meta.resourceType and meta.location a
// root query's answer carries, which the library adds to a resource
// type's own.
func (h root) rooted(res scim.Resource, typ, endpoint, schemaURI string) scim.Resource {
	attrs := map[string]any{}
	for k, v := range res.Attributes {
		attrs[k] = v
	}
	attrs["schemas"] = []string{schemaURI}
	attrs["meta"] = map[string]any{"resourceType": typ, "location": h.baseURL + endpoint + "/" + res.ID}
	res.Attributes = attrs
	return res
}

// filterOf reads the validated filter v as a core.Filter on one of
// allowed: attr eq "value", or, for members, members[value eq "value"].
// Anything else is core.ErrInvalidFilter; no filter is nil.
func filterOf(v *filter.Validator, allowed []string) (*core.Filter, error) {
	if v == nil {
		return nil, nil //nolint:nilnil // no filter matches every resource
	}
	switch e := v.GetFilter().(type) {
	case *parser.AttributeExpression:
		value, ok := equals(e)
		if !ok || e.AttributePath.SubAttribute != nil {
			break
		}
		f, err := core.FilterOf(e.AttributePath.AttributeName, value, allowed...)
		if err != nil || f.Attr == core.FilterMember {
			break
		}
		return &f, nil
	case *parser.ValuePath:
		inner, ok := e.ValueFilter.(*parser.AttributeExpression)
		if !ok || !strings.EqualFold(inner.AttributePath.AttributeName, "value") {
			break
		}
		value, ok := equals(inner)
		if !ok {
			break
		}
		f, err := core.FilterOf(e.AttributePath.AttributeName, value, allowed...)
		if err != nil || f.Attr != core.FilterMember {
			break
		}
		return &f, nil
	}
	return nil, fmt.Errorf("%w: the filter is not attr eq \"value\" on %s", core.ErrInvalidFilter,
		strings.Join(allowed, ", "))
}

// equals is e's string value when e compares with eq.
func equals(e *parser.AttributeExpression) (string, bool) {
	s, ok := e.CompareValue.(string)
	return s, ok && e.Operator == parser.EQ
}

// operations are ops as the core reads them.
func operations(ops []scim.PatchOperation) ([]core.Operation, error) {
	out := make([]core.Operation, 0, len(ops))
	for _, op := range ops {
		p, err := pathOf(op.Path)
		if err != nil {
			return nil, err
		}
		out = append(out, core.Operation{Op: lowered(op.Op), Path: p, Value: op.Value})
	}
	return out, nil
}

// pathOf is p as the core reads it. An extension's attribute keeps its
// schema URI, so no core attribute matches it; a value filter is attr eq
// "value" alone.
func pathOf(p *parser.Path) (core.Path, error) {
	if p == nil {
		return core.Path{}, nil
	}
	ap := p.AttributePath
	out := core.Path{Attr: ap.AttributeName}
	if ap.URIPrefix != nil && *ap.URIPrefix != schemaUser && *ap.URIPrefix != schemaGroup {
		out.Attr = *ap.URIPrefix + ":" + ap.AttributeName
	}
	if ap.SubAttribute != nil {
		out.Sub = *ap.SubAttribute
	}
	if p.SubAttribute != nil {
		out.Sub = *p.SubAttribute
	}
	if p.ValueExpression != nil {
		e, ok := p.ValueExpression.(*parser.AttributeExpression)
		if !ok {
			return core.Path{}, fmt.Errorf("%w: a path's filter is attr eq \"value\"", core.ErrInvalidFilter)
		}
		value, ok := equals(e)
		if !ok {
			return core.Path{}, fmt.Errorf("%w: a path's filter is attr eq \"value\"", core.ErrInvalidFilter)
		}
		out.Where = &core.Filter{Attr: e.AttributePath.AttributeName, Value: value}
	}
	return out, nil
}

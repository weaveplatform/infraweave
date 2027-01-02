package scim

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

var (
	// ErrInvalidValue refuses a value the resource cannot hold, such as a
	// user without a userName (scimType invalidValue).
	ErrInvalidValue = errors.New("invalid value")
	// ErrInvalidFilter refuses a filter other than the ones Filter holds
	// (scimType invalidFilter).
	ErrInvalidFilter = errors.New("invalid filter")
	// ErrUniqueness refuses a userName, subject or group name another
	// resource of the provider holds (scimType uniqueness).
	ErrUniqueness = errors.New("not unique")
	// ErrMutability refuses a change of what never changes, such as the
	// id (scimType mutability).
	ErrMutability = errors.New("immutable")
	// ErrConflict reports a write that lost a race with another write of
	// the same resource; Provisioner retries it.
	ErrConflict = errors.New("changed meanwhile")
)

// Name is a user's name.
type Name struct {
	Given, Family, Formatted string
}

// User is a SCIM user: a member with an identity at the client's
// provider whose subject is Subject.
type User struct {
	ID            kernel.ULID
	MemberID      kernel.MemberID
	Subject       string
	ExternalID    string
	UserName      string
	Name          Name
	DisplayName   string
	Email         string
	Active        bool
	ProvisionedAt time.Time
	UpdatedAt     time.Time
	Version       int64
}

// MemberName is the member's display name: the displayName, else the
// formatted name, else the given and family names, else the userName.
func (u User) MemberName() string {
	switch {
	case u.DisplayName != "":
		return u.DisplayName
	case u.Name.Formatted != "":
		return u.Name.Formatted
	}
	if n := strings.TrimSpace(u.Name.Given + " " + u.Name.Family); n != "" {
		return n
	}
	return u.UserName
}

// GroupMember is a SCIM group's member: Value is its user's id.
type GroupMember struct {
	Value   string
	Display string
}

// Group is a SCIM group.
type Group struct {
	ID          kernel.ULID
	DisplayName string
	ExternalID  string
	Members     []GroupMember
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Version     int64
}

// The attributes a Filter compares.
const (
	FilterUserName    = "userName"
	FilterExternalID  = "externalId"
	FilterDisplayName = "displayName"
	FilterID          = "id"
	FilterMember      = "members"
)

// Filter is the one filter the service serves: Attr eq Value, where Attr
// is userName, externalId, displayName or id, or members[value eq Value],
// a group holding the user Value. userName compares ignoring case, as
// RFC 7643 makes it caseExact false; the others compare exactly.
type Filter struct {
	Attr  string
	Value string
}

// Path is a PATCH operation's path: Attr and Sub, its attribute and
// sub-attribute, and Where, its value filter's attribute and value, all
// as the request spells them. An empty Attr is the resource itself.
type Path struct {
	Attr, Sub string
	Where     *Filter
}

// The PATCH operations, as Normalise spells them.
const (
	OpAdd     = "add"
	OpReplace = "replace"
	OpRemove  = "remove"
)

// Operation is one PATCH operation.
type Operation struct {
	Op    string
	Path  Path
	Value any
}

// key is s as a lower-case attribute name, which SCIM compares ignoring
// case.
func key(s string) string { return strings.ToLower(s) }

// str reads v as a string; a number or boolean is refused.
func str(attr string, v any) (string, error) {
	switch t := v.(type) {
	case nil:
		return "", nil
	case string:
		return t, nil
	}
	return "", fmt.Errorf("%w: %s is not a string", ErrInvalidValue, attr)
}

// boolean reads v as a boolean, taking the strings Entra ID sends for one,
// "True" and "False" in any case.
func boolean(attr string, v any) (bool, error) {
	switch t := v.(type) {
	case bool:
		return t, nil
	case string:
		if b, err := strconv.ParseBool(strings.ToLower(t)); err == nil {
			return b, nil
		}
	}
	return false, fmt.Errorf("%w: %s is not a boolean", ErrInvalidValue, attr)
}

// fields is v as a JSON object whose keys are lower-cased.
func fields(attr string, v any) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: %s is not an object", ErrInvalidValue, attr)
	}
	out := make(map[string]any, len(m))
	for k, x := range m {
		out[key(k)] = x
	}
	return out, nil
}

// UserFromAttributes is the user a POST or PUT body's attributes describe:
// userName, externalId, name, displayName, the primary e-mail or else the
// first, and active, true when absent. Attributes it does not keep, such
// as phoneNumbers or an extension's, are ignored.
func UserFromAttributes(attrs map[string]any) (User, error) {
	u := User{Active: true}
	for k, v := range attrs {
		if err := u.set(Path{Attr: k}, v); err != nil {
			return User{}, err
		}
	}
	if strings.TrimSpace(u.UserName) == "" {
		return User{}, fmt.Errorf("%w: userName is required", ErrInvalidValue)
	}
	return u, nil
}

// set sets the attribute at p, which names no value filter but emails',
// to v. An attribute the user does not keep is ignored.
func (u *User) set(p Path, v any) error {
	var err error
	switch key(p.Attr) {
	case "username":
		u.UserName, err = str("userName", v)
	case "externalid":
		u.ExternalID, err = str("externalId", v)
	case "displayname":
		u.DisplayName, err = str("displayName", v)
	case "active":
		u.Active, err = boolean("active", v)
	case "name":
		return u.setName(p.Sub, v)
	case "emails":
		return u.setEmail(p, v)
	case "id":
		return fmt.Errorf("%w: id", ErrMutability)
	}
	return err
}

// setName sets the name, or its sub-attribute sub, to v.
func (u *User) setName(sub string, v any) error {
	if sub == "" {
		if v == nil {
			u.Name = Name{}
			return nil
		}
		m, err := fields("name", v)
		if err != nil {
			return err
		}
		n := Name{}
		for k, x := range m {
			if err := n.set(k, x); err != nil {
				return err
			}
		}
		u.Name = n
		return nil
	}
	return u.Name.set(key(sub), v)
}

func (n *Name) set(sub string, v any) error {
	var err error
	switch sub {
	case "givenname":
		n.Given, err = str("name.givenName", v)
	case "familyname":
		n.Family, err = str("name.familyName", v)
	case "formatted":
		n.Formatted, err = str("name.formatted", v)
	}
	return err
}

// setEmail sets the e-mail from emails: a list's primary value or its
// first, one e-mail object's value, or, under a value filter or with the
// sub-attribute value, the string itself.
func (u *User) setEmail(p Path, v any) error {
	if p.Where != nil || key(p.Sub) == "value" {
		s, err := str("emails.value", v)
		u.Email = s
		return err
	}
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	email := ""
	for _, item := range list {
		if item == nil {
			continue
		}
		m, err := fields("emails", item)
		if err != nil {
			return err
		}
		value, err := str("emails.value", m["value"])
		if err != nil {
			return err
		}
		primary, _ := m["primary"].(bool)
		if email == "" || primary {
			email = value
		}
		if primary {
			break
		}
	}
	u.Email = email
	return nil
}

// Patch applies ops to u in order. add and replace set their path's
// attribute, or with no path each attribute of their value, an object; a
// key of that object may name a sub-attribute after a dot, as Entra ID
// sends name.givenName. remove clears its path's attribute; removing
// userName, which is required, is ErrMutability, as RFC 7644 § 3.5.2.2
// has it, and removing active is ErrInvalidValue. An attribute the user
// does not keep is ignored.
//
// ref: RFC 7644 § 3.5.2
func (u User) Patch(ops []Operation) (User, error) {
	for _, op := range ops {
		if err := u.apply(op); err != nil {
			return User{}, err
		}
	}
	if strings.TrimSpace(u.UserName) == "" {
		return User{}, fmt.Errorf("%w: userName is required", ErrInvalidValue)
	}
	return u, nil
}

func (u *User) apply(op Operation) error {
	switch op.Op {
	case OpAdd, OpReplace:
		if op.Path.Attr != "" {
			return u.set(op.Path, op.Value)
		}
		m, ok := op.Value.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: a PATCH without a path takes an object", ErrInvalidValue)
		}
		for k, v := range m {
			attr, sub, _ := strings.Cut(k, ".")
			if err := u.set(Path{Attr: attr, Sub: sub}, v); err != nil {
				return err
			}
		}
		return nil
	case OpRemove:
		switch {
		case key(op.Path.Attr) == "active":
			return fmt.Errorf("%w: active cannot be removed", ErrInvalidValue)
		case key(op.Path.Attr) == "username" && op.Path.Sub == "":
			return fmt.Errorf("%w: userName is required and cannot be removed", ErrMutability)
		}
		return u.set(op.Path, nil)
	}
	return fmt.Errorf("%w: no PATCH operation %q", ErrInvalidValue, op.Op)
}

// Attributes are u's attributes as a SCIM User answers them, but id,
// externalId, schemas and meta, which the library adds.
func (u User) Attributes() map[string]any {
	out := map[string]any{"userName": u.UserName, "active": u.Active}
	name := map[string]any{}
	for k, v := range map[string]string{
		"givenName": u.Name.Given, "familyName": u.Name.Family, "formatted": u.Name.Formatted,
	} {
		if v != "" {
			name[k] = v
		}
	}
	if len(name) > 0 {
		out["name"] = name
	}
	if u.DisplayName != "" {
		out["displayName"] = u.DisplayName
	}
	if u.Email != "" {
		out["emails"] = []any{map[string]any{"value": u.Email, "type": "work", "primary": true}}
	}
	return out
}

// GroupFromAttributes is the group a POST or PUT body's attributes
// describe: displayName, externalId and members.
func GroupFromAttributes(attrs map[string]any) (Group, error) {
	g := Group{}
	for k, v := range attrs {
		if err := g.set(Path{Attr: k}, v); err != nil {
			return Group{}, err
		}
	}
	if strings.TrimSpace(g.DisplayName) == "" {
		return Group{}, fmt.Errorf("%w: displayName is required", ErrInvalidValue)
	}
	return g, nil
}

func (g *Group) set(p Path, v any) error {
	var err error
	switch key(p.Attr) {
	case "displayname":
		g.DisplayName, err = str("displayName", v)
	case "externalid":
		g.ExternalID, err = str("externalId", v)
	case "members":
		g.Members, err = members(v)
	case "id":
		return fmt.Errorf("%w: id", ErrMutability)
	}
	return err
}

// members reads a members value: a list of member objects, or one.
func members(v any) ([]GroupMember, error) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	out := make([]GroupMember, 0, len(list))
	for _, item := range list {
		m, err := fields("members", item)
		if err != nil {
			return nil, err
		}
		value, err := str("members.value", m["value"])
		if err != nil {
			return nil, err
		}
		if value == "" {
			return nil, fmt.Errorf("%w: members.value is required", ErrInvalidValue)
		}
		display, _ := m["display"].(string)
		out = append(out, GroupMember{Value: value, Display: display})
	}
	return out, nil
}

// Patch applies ops to g in order: add and replace set displayName or
// externalId; add adds members, and replace replaces them; remove removes
// the members its value lists or its path's filter names, or every member
// with neither, and clears externalId. Removing displayName, which is
// required, is ErrMutability, as RFC 7644 § 3.5.2.2 has it.
//
// ref: RFC 7644 § 3.5.2
func (g Group) Patch(ops []Operation) (Group, error) {
	for _, op := range ops {
		if err := g.apply(op); err != nil {
			return Group{}, err
		}
	}
	if strings.TrimSpace(g.DisplayName) == "" {
		return Group{}, fmt.Errorf("%w: displayName is required", ErrInvalidValue)
	}
	return g, nil
}

func (g *Group) apply(op Operation) error {
	if op.Path.Attr == "" && op.Op != OpRemove {
		m, ok := op.Value.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: a PATCH without a path takes an object", ErrInvalidValue)
		}
		for k, v := range m {
			if err := g.apply(Operation{Op: op.Op, Path: Path{Attr: k}, Value: v}); err != nil {
				return err
			}
		}
		return nil
	}
	if key(op.Path.Attr) != "members" {
		switch op.Op {
		case OpAdd, OpReplace:
			return g.set(op.Path, op.Value)
		case OpRemove:
			if key(op.Path.Attr) == "displayname" {
				return fmt.Errorf("%w: displayName is required and cannot be removed", ErrMutability)
			}
			return g.set(op.Path, nil)
		}
		return fmt.Errorf("%w: no PATCH operation %q", ErrInvalidValue, op.Op)
	}
	switch op.Op {
	case OpAdd:
		add, err := members(op.Value)
		if err != nil {
			return err
		}
		for _, m := range add {
			if !g.has(m.Value) {
				g.Members = append(g.Members, m)
			}
		}
		return nil
	case OpReplace:
		ms, err := members(op.Value)
		g.Members = ms
		return err
	case OpRemove:
		return g.remove(op)
	}
	return fmt.Errorf("%w: no PATCH operation %q", ErrInvalidValue, op.Op)
}

func (g *Group) has(value string) bool {
	for _, m := range g.Members {
		if m.Value == value {
			return true
		}
	}
	return false
}

// remove removes the members op names.
func (g *Group) remove(op Operation) error {
	var gone []GroupMember
	switch {
	case op.Path.Where != nil:
		if key(op.Path.Where.Attr) != "value" {
			return fmt.Errorf("%w: members are filtered by value alone", ErrInvalidFilter)
		}
		gone = []GroupMember{{Value: op.Path.Where.Value}}
	case op.Value != nil:
		var err error
		if gone, err = members(op.Value); err != nil {
			return err
		}
	default:
		g.Members = nil
		return nil
	}
	kept := g.Members[:0:0]
	for _, m := range g.Members {
		drop := false
		for _, x := range gone {
			drop = drop || x.Value == m.Value
		}
		if !drop {
			kept = append(kept, m)
		}
	}
	g.Members = kept
	return nil
}

// Attributes are g's attributes as a SCIM Group answers them, but id,
// externalId, schemas and meta.
func (g Group) Attributes() map[string]any {
	ms := make([]any, 0, len(g.Members))
	for _, m := range g.Members {
		ms = append(ms, map[string]any{"value": m.Value, "display": m.Display})
	}
	return map[string]any{"displayName": g.DisplayName, "members": ms}
}

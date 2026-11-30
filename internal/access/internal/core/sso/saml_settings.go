package sso

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/orgadmin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// MetadataReader reads a SAML provider's identity provider metadata;
// SAMLParty is one.
type MetadataReader interface {
	IdentityProvider(ctx context.Context, s Settings, id kernel.ULID) (string, error)
}

// SAMLInput is the SSO tag's new default SAML provider: its identity
// provider's metadata XML, or with Dynamic its https URL, its NameID
// format, nil for the default, and the claim mapping, nil for none.
type SAMLInput struct {
	Metadata     string
	Dynamic      bool
	NameIDFormat *string
	ClaimMapping []ClaimMappingEntry
}

// samlFields name the SSO tag's body fields for the settings: both kinds
// of metadata are its metadata.
var samlFields = map[string]string{
	fieldMetadata: "metadata", fieldMetadataURL: "metadata",
}

// SAMLSettings is the default SAML provider of the caller's organization;
// an organization without one is port.ErrNotFound.
//
// ref: decision 0006 § "Members and identity providers"
func (s *Service) SAMLSettings(ctx context.Context, by orgadmin.Actor) (Provider, error) {
	if err := s.d.Admins.Admit(ctx, by); err != nil {
		return Provider{}, err //nolint:wrapcheck // orgadmin.ErrForbidden, answered as it is
	}
	return s.defaultOf(ctx, by, SAML)
}

// CreateSAML creates the caller's organization's default SAML provider,
// disabled, with a new signing key, named after its identity provider's
// entity ID. Invalid input is a FieldError naming the SSO tag's field, as
// is metadata that is not metadata, names several identity providers or
// offers only SHA-1; an organization with a default SAML provider is
// ErrDefaultExists; a metadata URL that cannot be fetched is ErrProvider.
// The metadata is read after every other check, so a refused request
// reaches no identity provider.
func (s *Service) CreateSAML(ctx context.Context, by orgadmin.Actor, in SAMLInput) (Provider, error) {
	if err := s.d.Admins.Admit(ctx, by); err != nil {
		return Provider{}, err //nolint:wrapcheck // as above
	}
	si := SettingsInput{NameIDFormat: in.NameIDFormat, ClaimMapping: &in.ClaimMapping}
	if in.Dynamic {
		si.IDPMetadataURL = &in.Metadata
	} else {
		si.IDPMetadata = &in.Metadata
	}
	settings, err := NewSettings(SAML, si)
	if err != nil {
		return Provider{}, tagFields(err, samlFields)
	}
	switch _, err := s.defaultOf(ctx, by, SAML); {
	case err == nil:
		return Provider{}, fmt.Errorf("%w: a SAML provider; delete it to create another", ErrDefaultExists)
	case !errors.Is(err, port.ErrNotFound):
		return Provider{}, err
	}
	id := kernel.NewULID()
	entity, err := s.d.SAML.IdentityProvider(ctx, settings, id)
	switch {
	case errors.Is(err, ErrMetadata):
		return Provider{}, &organization.FieldError{Field: "metadata", Reason: err.Error()}
	case err != nil:
		return Provider{}, err //nolint:wrapcheck // ErrProvider, answered as it is
	}
	key, err := NewSigningKey()
	if err != nil {
		return Provider{}, err
	}
	now := s.d.Now()
	p := Provider{
		OrganizationID: by.Principal.OrganizationID, ID: id, Kind: SAML,
		Name: entityName(entity), Settings: settings, CreatedAt: now, UpdatedAt: now,
	}
	//nolint:wrapcheck // the store names the write
	return s.d.Store.CreateDefaultProvider(ctx, p, key, entry(by, ActionCreate, "CREATE", p.ID,
		body(map[string]any{"kind": SAML, "name": p.Name, "settings": settings}), now))
}

// UpdateSAML replaces the claim mapping of the caller's organization's
// default SAML provider with mapping, nil restoring every target's
// default, and leaves whether it is enabled as it was. An invalid entry,
// or a mapping without the subject a transient or e-mail NameID needs, is
// a FieldError naming the SSO tag's field.
func (s *Service) UpdateSAML(ctx context.Context, by orgadmin.Actor, mapping []ClaimMappingEntry) (Provider, error) {
	p, err := s.SAMLSettings(ctx, by)
	if err != nil {
		return Provider{}, err
	}
	settings, err := p.Settings.Change(SAML, SettingsInput{ClaimMapping: &mapping})
	if err != nil {
		return Provider{}, tagFields(err, samlFields)
	}
	now := s.d.Now()
	p.Settings, p.UpdatedAt = settings, now
	//nolint:wrapcheck // the store names the write
	return s.d.Store.UpdateProvider(ctx, p, nil, entry(by, ActionUpdate, "UPDATE", p.ID,
		body(map[string]any{"settings": settings}), now))
}

// DeleteSAML deletes the caller's organization's default SAML provider as
// Delete does, unlinking single sign-on through it: its identities go and
// its sessions end, and the oldest remaining SAML provider becomes the
// default.
//
// ref: decision 0006 § "Sessions"
func (s *Service) DeleteSAML(ctx context.Context, by orgadmin.Actor) (Provider, error) {
	p, err := s.SAMLSettings(ctx, by)
	if err != nil {
		return Provider{}, err
	}
	return s.delete(ctx, by, p.ID)
}

// entityName is a display name for the identity provider entity: an
// entity ID's host when it is a URL, else the entity ID, cut to a display
// name's length.
func entityName(entity string) string {
	name := entity
	if u, err := url.Parse(entity); err == nil && u.Host != "" {
		name = u.Host
	}
	r := []rune(name)
	return string(r[:min(len(r), organization.MaxName)])
}

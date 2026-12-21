package http

import (
	"context"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/gpg"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// WithKeys is s serving the account's GPG keys through keys.
func (s Server) WithKeys(keys *gpg.Service) Server {
	s.keys = keys
	return s
}

// GpgKeys lists the GPG keys of the caller's account, newest first,
// revoked keys among them.
func (s Server) GpgKeys(ctx context.Context, req api.GpgKeysRequestObject) (api.GpgKeysResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var from port.KeyPosition
	if req.Params.Cursor != nil {
		if from, err = keyPosition(*req.Params.Cursor); err != nil {
			return nil, err
		}
	}
	limit := int(kernel.PageLimit(req.Params.Limit))
	// One more than the page shows whether another follows.
	keys, err := s.keys.List(ctx, p.AccountID, from, limit+1)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store marks an unreachable database
	}
	body := api.GPGKeyPage{Items: make([]api.GPGKey, 0, min(len(keys), limit))}
	for _, k := range keys[:min(len(keys), limit)] {
		body.Items = append(body.Items, keyView(k))
	}
	if len(keys) > limit {
		last := keys[limit-1]
		next, err := page.Encode(gpgKeysList, kernel.Cursor[time.Time]{Key: last.CreatedAt, ID: last.ID.String()})
		if err != nil {
			return nil, err //nolint:wrapcheck // encoding a time cannot fail
		}
		body.NextCursor = &next
	}
	return api.GpgKeys200JSONResponse{Body: body}, nil
}

// gpgKeysList names the GPG key list's cursors.
const gpgKeysList = "gpg-keys"

// keyPosition is the position cursor holds in the GPG key list; a
// *problem.Error of type invalid-cursor for one the list did not issue.
func keyPosition(cursor string) (port.KeyPosition, error) {
	c, err := page.Decode[time.Time](gpgKeysList, cursor)
	if err != nil {
		return port.KeyPosition{}, err //nolint:wrapcheck // a problem, answered as it is
	}
	id, err := kernel.ParseULID(c.ID)
	if err != nil || c.Key.IsZero() {
		//nolint:wrapcheck // a problem, answered as it is
		return port.KeyPosition{}, problem.InvalidCursor.Error("The cursor's position is not a GPG key.")
	}
	return port.KeyPosition{CreatedAt: c.Key, ID: id}, nil
}

// GpgKeyCreate registers a public GPG key in the caller's account.
func (s Server) GpgKeyCreate(ctx context.Context, req api.GpgKeyCreateRequestObject) (api.GpgKeyCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	k, err := s.keys.Create(ctx, p, gpg.CreateInput{
		Name: req.Body.Name, Description: req.Body.Description, Armor: req.Body.AsciiArmor,
	})
	if err != nil {
		return nil, keyError(err)
	}
	return api.GpgKeyCreate201JSONResponse{Body: keyView(k)}, nil
}

// GpgKeyUpdate replaces the description of a key of the caller's
// account: a body without one clears it.
func (s Server) GpgKeyUpdate(ctx context.Context, req api.GpgKeyUpdateRequestObject) (api.GpgKeyUpdateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var description *string
	if req.Body != nil {
		description = req.Body.Description
	}
	k, err := s.keys.Describe(ctx, p.AccountID, req.GpgKeyId, strict.IfMatch(req.Params.IfMatch), description)
	if err != nil {
		return nil, keyError(err)
	}
	return api.GpgKeyUpdate200JSONResponse{
		Body: keyView(k), Headers: api.GpgKeyUpdate200ResponseHeaders{ETag: new(strict.ETag(k.Version))},
	}, nil
}

// GpgKeyPatch changes the description when its merge patch names it and
// keeps it otherwise, writing the result as GpgKeyUpdate writes its body.
func (s Server) GpgKeyPatch(ctx context.Context, req api.GpgKeyPatchRequestObject) (api.GpgKeyPatchResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var patch map[string]any
	if req.Body != nil {
		patch = *req.Body
	}
	read := func() (api.GpgKeyUpdateRequest, int64, error) {
		k, err := s.keys.Key(ctx, p.AccountID, req.GpgKeyId)
		return api.GpgKeyUpdateRequest{Description: k.Description}, k.Version, err //nolint:wrapcheck // answered by keyError
	}
	write := func(in api.GpgKeyUpdateRequest, expect kernel.Expect) (port.GPGKey, error) {
		return s.keys.Describe(ctx, p.AccountID, req.GpgKeyId, expect, in.Description) //nolint:wrapcheck // as above
	}
	k, err := strict.Apply(strict.IfMatch(req.Params.IfMatch), patch, read, write)
	if err != nil {
		return nil, keyError(err)
	}
	return api.GpgKeyPatch200JSONResponse{
		Body: keyView(k), Headers: api.GpgKeyPatch200ResponseHeaders{ETag: new(strict.ETag(k.Version))},
	}, nil
}

// GpgKeyRevoke revokes a key of the caller's account, which stays
// listed and describable.
func (s Server) GpgKeyRevoke(ctx context.Context, req api.GpgKeyRevokeRequestObject) (api.GpgKeyRevokeResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	k, err := s.keys.Revoke(ctx, p, req.GpgKeyId)
	if err != nil {
		return nil, keyError(err)
	}
	return api.GpgKeyRevoke200JSONResponse{Body: keyView(k)}, nil
}

// keyError answers the GPG key service's refusals. Armour that is no
// public key is refused at /asciiArmor without echoing the body, so no
// secret key material reaches a response or a log; a *kernel.Invalid is
// answered as it is.
func keyError(err error) error {
	switch {
	case errors.Is(err, gpg.ErrPrivateKey):
		return armorInvalid("The armour holds a private key.", gpg.ErrPrivateKey.Error())
	case errors.Is(err, gpg.ErrNotAKey):
		return armorInvalid("The armour holds no public key.", err.Error())
	case errors.As(err, new(*gpg.Missing)):
		//nolint:wrapcheck // a problem, answered as it is
		return problem.NotFound.Error("not found")
	case errors.As(err, new(*gpg.Revoked)):
		return problem.InvalidState.Error(err.Error()) //nolint:wrapcheck // a problem, answered as it is
	case errors.Is(err, port.ErrKeyInUse):
		return problem.AlreadyExists.Error("this key is already in use") //nolint:wrapcheck // a problem, answered as it is
	case errors.Is(err, port.ErrNameInUse):
		//nolint:wrapcheck // a problem, answered as it is
		return problem.AlreadyExists.Error("key with this name already exists in this account")
	}
	return err
}

func armorInvalid(detail, message string) error {
	return &kernel.Invalid{Detail: detail, Errors: []kernel.FieldError{{
		Pointer: "/asciiArmor", Reason: kernel.ReasonRule, Message: message,
	}}}
}

// keyView is k in the reference's GPGKey shape, named by its long key ID.
func keyView(k port.GPGKey) api.GPGKey {
	v := api.GPGKey{
		Id: k.KeyID, Name: k.Name, Description: k.Description, CreatedBy: k.CreatedBy,
		CreatedAt: unix(k.CreatedAt.Unix()), UpdatedAt: unix(k.UpdatedAt.Unix()),
		RevokedBy: k.RevokedBy,
	}
	if k.RevokedAt != nil {
		v.RevokedAt = new(unix(k.RevokedAt.Unix()))
	}
	return v
}

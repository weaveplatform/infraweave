package connecting

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Known is an app of a chat system: the name its inbound address has, and
// the ID the chat system knows it by.
type Known interface {
	Names() (address, client string)
}

// Names implements Known.
func (a App) Names() (address, client string) { return a.ID, a.ClientID }

// OwnStore keeps the apps A that accounts enter for one chat system, by their
// credentials C. Its writes join the caller's transaction.
type OwnStore[A Known, C any] interface {
	// AppID is the ID of account's own app, which it keeps from then on. It
	// is fresh for an account that had none.
	AppID(ctx context.Context, account kernel.AccountID, fresh kernel.ULID) (kernel.ULID, error)
	// OwnApp is account's own app, false when it has entered none.
	OwnApp(ctx context.Context, account kernel.AccountID) (A, bool, error)
	// AppByID is the app an inbound address names, false when it has no
	// credentials.
	AppByID(ctx context.Context, id kernel.ULID) (A, bool, error)
	// SetApp sets the credentials of the app AppID answered.
	SetApp(ctx context.Context, account kernel.AccountID, c C) error
	// ClearApp forgets the credentials and keeps the ID.
	ClearApp(ctx context.Context, account kernel.AccountID) error
	// DisconnectOwn forgets what account connected with app.
	DisconnectOwn(ctx context.Context, account kernel.AccountID, app string) error
	Audit(ctx context.Context, e kernel.AuditEntry) error
}

// Own manages the apps accounts enter for one chat system. SetAction and
// DeleteAction are its audit actions, and Missing is the refusal to delete one that is not
// there.
type Own[A Known, C any] struct {
	Store        OwnStore[A, C]
	Atomic       func(context.Context, func(context.Context) error) error
	SetAction    string
	DeleteAction string
	Missing      error
}

// ID is the name of account's own app in its inbound address. The account
// has it from the first call on, because an app is made from the address
// before it has credentials.
func (o Own[A, C]) ID(ctx context.Context, account kernel.AccountID) (kernel.ULID, error) {
	var id kernel.ULID
	err := o.Atomic(ctx, func(ctx context.Context) error {
		var err error
		id, err = o.Store.AppID(ctx, account, kernel.NewULID())
		return err //nolint:wrapcheck // the store names the write
	})
	return id, err
}

// Set enters account p's own app, which the chat system knows as client.
// What was connected with another app than that is forgotten: the new
// credentials check nothing that the old app sends.
func (o Own[A, C]) Set(ctx context.Context, p kernel.Principal, client string, c C) error {
	return o.Atomic(ctx, func(ctx context.Context) error {
		id, err := o.Store.AppID(ctx, p.AccountID, kernel.NewULID())
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		before, had, err := o.Store.OwnApp(ctx, p.AccountID)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		if address, known := before.Names(); had && known != client {
			if err := o.Store.DisconnectOwn(ctx, p.AccountID, address); err != nil {
				return err //nolint:wrapcheck // as above
			}
		}
		if err := o.Store.SetApp(ctx, p.AccountID, c); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return o.Store.Audit(ctx, Entry(p, o.SetAction, "UPDATE", id.String(), client)) //nolint:wrapcheck // as above
	})
}

// Delete forgets account p's own app and what was connected with it.
func (o Own[A, C]) Delete(ctx context.Context, p kernel.Principal) error {
	return o.Atomic(ctx, func(ctx context.Context) error {
		own, ok, err := o.Store.OwnApp(ctx, p.AccountID)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if !ok {
			return o.Missing
		}
		address, client := own.Names()
		if err := o.Store.DisconnectOwn(ctx, p.AccountID, address); err != nil {
			return err //nolint:wrapcheck // as above
		}
		if err := o.Store.ClearApp(ctx, p.AccountID); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return o.Store.Audit(ctx, Entry(p, o.DeleteAction, "DELETE", address, client)) //nolint:wrapcheck // as above
	})
}

// Inbound is the account's app that the inbound address id names, false for
// one that no request can come from.
func (o Own[A, C]) Inbound(ctx context.Context, id string) (A, bool, error) {
	parsed, err := kernel.ParseULID(id)
	if err != nil {
		var none A
		return none, false, nil //nolint:nilerr // an address nobody was given
	}
	return o.Store.AppByID(ctx, parsed) //nolint:wrapcheck // the store names the read
}

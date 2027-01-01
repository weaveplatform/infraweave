package api

import (
	"context"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// AccountLogin is a user's last login.
type AccountLogin struct {
	Username string
	At       time.Time
}

// AccountSeats reads who uses an account.
type AccountSeats interface {
	// SeatsInUse counts acct's seats as the seats limit does.
	SeatsInUse(ctx context.Context, org kernel.OrganizationID, acct kernel.AccountID) (int64, error)
	// LoginsSince are the members who logged in to acct and last logged in
	// at or after since, by username.
	LoginsSince(ctx context.Context, acct kernel.AccountID, since time.Time) ([]AccountLogin, error)
}

// AccountFigures is what an account used over the 30 UTC days before today:
// the minutes its runs executed on public and on private workers, and the
// most private workers registered in any one minute.
type AccountFigures struct {
	PublicMinutes, PrivateMinutes float64
	PrivateWorkers                int64
}

// UsageFigures is the back edge the runs domain implements, which the
// organization's usage reads each account's figures through.
type UsageFigures interface {
	Figures(ctx context.Context, acct kernel.AccountID) (AccountFigures, error)
}

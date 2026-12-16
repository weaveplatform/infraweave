package reap

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// Sweeper finds and deletes what a run owns outside the clouds: a
// repository named for the run, which carries no label, so its name is the
// owner marker.
type Sweeper interface {
	// Name names the sweeper in the report.
	Name() string
	// Leftovers lists everything the sweeper finds that names an owner. A
	// failed listing is an error, never an empty list.
	Leftovers(ctx context.Context) ([]Leftover, error)
	// Delete removes l, which names exactly the owner being reaped; what is
	// already gone is not an error.
	Delete(ctx context.Context, l Leftover) error
	// Present reports whether l still exists. Anything it cannot read is an
	// error, never absent.
	Present(ctx context.Context, l Leftover) (bool, error)
}

// Leftover is one thing a Sweeper found, with the owner its marker names.
type Leftover struct {
	Kind, ID, Owner string
	CreatedAt       time.Time
}

// SweeperReport is what Reap found through one sweeper: how many
// leftovers it listed, or why it could not list them.
type SweeperReport struct {
	Name      string `json:"name"`
	Leftovers int    `json:"leftovers"`
	Error     string `json:"error,omitempty"`
}

// swept is a leftover and the sweeper that found it.
type swept struct {
	sweeper Sweeper
	Leftover
}

func (s swept) resource(outcome string) Resource {
	return Resource{Cloud: s.sweeper.Name(), Kind: s.Kind, ID: s.ID, Outcome: outcome}
}

// errNoTTLLimit is returned when the capability profile file package names
// no largest ttlMinutes, which an owner known only from a leftover is
// dated by.
var errNoTTLLimit = errors.New("the capability profiles' limits name no ttlMinutes")

// MaxTTL is the longest a run may live, the largest ttlMinutes the
// capability profile file package's Limits allow.
func MaxTTL() (time.Duration, error) {
	for _, l := range capabilityprofile.Limits {
		if l.Bound == "ttlMinutes" {
			return time.Duration(l.High) * time.Minute, nil
		}
	}
	return 0, errNoTTLLimit
}

// leftoverExpiry is the expiry of an owner known only from its leftovers:
// the latest creation plus MaxTTL, which a run started outside a workflow
// has no journal to name.
func leftoverExpiry(leftovers []swept) (time.Time, error) {
	ttl, err := MaxTTL()
	if err != nil {
		return time.Time{}, err
	}
	var latest time.Time
	for _, l := range leftovers {
		if l.CreatedAt.After(latest) {
			latest = l.CreatedAt
		}
	}
	if latest.IsZero() {
		return time.Time{}, fmt.Errorf("a leftover has no creation time; %w", errUntouched)
	}
	return latest.Add(ttl).UTC(), nil
}

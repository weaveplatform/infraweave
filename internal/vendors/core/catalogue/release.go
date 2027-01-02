package catalogue

import (
	"context"
	"time"

	"github.com/weaveplatform/infraweave/internal/iac/version"
)

// Release is a stable release an index lists.
type Release struct {
	Version version.Version
	// Published is when the vendor published it, or zero when the index
	// does not say.
	Published time.Time
}

// Reader reads a vendor's release index.
type Reader interface {
	// Releases are the index's stable releases, newest first: no
	// prerelease and none the vendor withdrew.
	Releases(ctx context.Context) ([]Release, error)
}

// Resolve is the newest of rs, newest first, that cs allows, and false
// when none does.
func Resolve(rs []Release, cs version.Constraints) (Release, bool) {
	for _, r := range rs {
		if cs.Allows(r.Version) {
			return r, true
		}
	}
	return Release{}, false
}

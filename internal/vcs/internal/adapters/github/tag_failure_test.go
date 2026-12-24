package github

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// TestUnitTagFailure checks that a GraphQL refusal on a 200 is the error a
// REST one is, and keeps GitHub's words.
func TestUnitTagFailure(t *testing.T) {
	for kind, want := range map[string]error{
		"NOT_FOUND": port.ErrNotFound, "FORBIDDEN": ErrCredential, "INTERNAL": kernel.ErrUnavailable,
	} {
		err := tagFailure(time.Time{}, []graphQLFailure{{Type: kind, Message: "GitHub said so"}, {Message: "twice"}})
		if !errors.Is(err, want) || !strings.Contains(err.Error(), "GitHub said so; twice") {
			t.Errorf("%s = %v", kind, err)
		}
	}
	at := time.Unix(1800000000, 0)
	for _, reset := range []time.Time{at, {}} {
		limited, ok := errors.AsType[*port.RateLimited](tagFailure(reset, []graphQLFailure{{Type: "RATE_LIMITED"}}))
		if !ok || (!reset.IsZero() && !limited.Reset.Equal(at)) || limited.Reset.IsZero() {
			t.Errorf("a rate limit lifting at %v = %+v", reset, limited)
		}
	}
}

// TestUnitTagReadReachesGraphQLAlone checks that the tag query's client may
// write nothing else.
func TestUnitTagReadReachesGraphQLAlone(t *testing.T) {
	if AllowedFor(TagRead, "POST", "/repos/acme/infra/check-runs") || !AllowedFor(TagRead, "GET", "/repos/acme/infra") {
		t.Error("the tag client's routes are not the reads")
	}
}

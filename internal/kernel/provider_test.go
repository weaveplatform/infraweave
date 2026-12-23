package kernel

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestUnitAProviderFailureSaysWhatTheProviderAnswered(t *testing.T) {
	token := "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJhIn0.c2ln"
	for _, c := range []struct {
		failure   *ProviderFailure
		detail    string
		transient bool
	}{
		{&ProviderFailure{Provider: "Azure DevOps", Status: 503, Message: "TF400898: An Internal Error Occurred."}, "Azure DevOps answered 503: TF400898: An Internal Error Occurred", true},
		{&ProviderFailure{Provider: "GitHub", Status: 502}, "GitHub answered 502 Bad Gateway", true},
		{&ProviderFailure{Provider: "GitHub", Status: 599}, "GitHub answered 599", false},
		{&ProviderFailure{Provider: "GitLab", Status: 401, Message: "bad " + token}, "GitLab answered 401: bad [token]", false},
		{NoAnswer("GitLab", errors.New("dial tcp 10.0.0.7:443: connection refused")), "GitLab did not answer", true},
		{NoAnswer("GitLab", fmt.Errorf("get: %w", context.DeadlineExceeded)), "GitLab did not answer in time", false},
	} {
		if c.failure.Detail() != c.detail || c.failure.Error() != c.detail || c.failure.Transient() != c.transient {
			t.Errorf("%+v: %q, transient %v", c.failure, c.failure.Detail(), c.failure.Transient())
		}
	}
}

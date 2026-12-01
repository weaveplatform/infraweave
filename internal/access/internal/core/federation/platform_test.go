package federation_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/federation"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestUnitNewAssertion(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	a, err := federation.NewAssertion("https://infraweave.example.com", "api://AzureADTokenExchange", "jti", now)
	if err != nil {
		t.Fatal(err)
	}
	if a.Issuer != "https://infraweave.example.com" || a.Subject != federation.PlatformSubject ||
		a.Audience != "api://AzureADTokenExchange" || a.ID != "jti" || a.IssuedAt != now.Unix() ||
		a.NotBefore != now.Unix() || !a.Expires().Equal(now.Add(federation.PlatformTTL)) {
		t.Fatalf("assertion = %+v", a)
	}
	for _, c := range [][3]string{
		{"", "aud", "jti"}, {"https://i", "", "jti"}, {"https://i", "aud", ""}, {"https://i", "a b", "jti"},
	} {
		if _, err := federation.NewAssertion(c[0], c[1], c[2], now); !errors.Is(err, federation.ErrNoToken) {
			t.Errorf("NewAssertion(%q) = %v", c, err)
		}
	}
}

// TestUnitPlatformSubjectNoRunSubject checks that no template renders the
// platform's subject: a template holding its "." is refused, and every
// placeholder rendered from a caller of slugs, a ULID, a run type and a
// scope holds none.
func TestUnitPlatformSubjectNoRunSubject(t *testing.T) {
	if !strings.Contains(federation.PlatformSubject, ".") {
		t.Fatalf("PlatformSubject %q holds no '.'", federation.PlatformSubject)
	}
	if err := federation.CheckSubjectTemplate(federation.PlatformSubject); !errors.Is(err, federation.ErrInvalid) {
		t.Fatalf("CheckSubjectTemplate(%q) = %v", federation.PlatformSubject, err)
	}
	all := "{spaceId}{spacePath}{callerType}{callerId}{runId}{runType}{scope}"
	sub, err := federation.RenderSubject(all, federation.Caller{
		SpaceID: string(kernel.SlugFrom("Legacy.Space")), SpacePath: federation.SpacePath([]string{"acme", "legacy-space"}),
		Type: "module", ID: string(kernel.SlugFrom("terraform.aws.vpc")), RunID: kernel.NewULID().String(),
		RunType: string(kernel.RunTypeTracked), Scope: federation.ScopeWrite,
	})
	if err != nil || strings.Contains(sub, ".") {
		t.Fatalf("RenderSubject = %q, %v", sub, err)
	}
}

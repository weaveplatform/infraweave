package tenant_test

import (
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/lab/tenant"
)

func TestUnitSeedHoldsTheDigestOfTheSecretAndNotTheSecret(t *testing.T) {
	seed := tenant.Seed{Organization: "o", OrganizationSlug: "org", Account: "a", AccountSlug: "acc", Key: "k", Secret: "abc", Creator: "lab"}
	sql := seed.SQL()
	// SHA-256 of "abc", from FIPS 180-4's examples.
	if !strings.Contains(sql, `\xba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad`) || strings.Contains(sql, "abc") {
		t.Errorf("the statements are %s", sql)
	}
	if !strings.Contains(sql, "INSERT INTO role_bindings") {
		t.Error("the key administers nothing")
	}
	seed.Unbound = true
	if strings.Contains(seed.SQL(), "INSERT INTO role_bindings") {
		t.Error("an unbound key has a role")
	}
}

package provider_test

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

// TestUnitProviderType accepts lowercase letters and digits, a leading
// digit among them, and refuses upper case, a hyphen, an underscore and
// the empty type, as the reference answers them.
func TestUnitProviderType(t *testing.T) {
	for typ, want := range map[string]bool{
		"widgets": true, "widgets2": true, "2widgets": true,
		"Widgets": false, "my-widgets": false, "my_widgets": false, "": false, "wïdgets": false,
	} {
		if got := provider.ValidType(typ); got != want {
			t.Errorf("ValidType(%q) = %v, want %v", typ, got, want)
		}
	}
}

package port_test

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// TestUnitSlugTakenNamesTheID checks that a taken ID names the ID in its
// message, which a log of the failed create shows.
func TestUnitSlugTakenNamesTheID(t *testing.T) {
	t.Parallel()
	err := &port.SlugTaken{Slug: "terraform-aws-vpc"}
	if got, want := err.Error(), `registry: module ID "terraform-aws-vpc" is taken`; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

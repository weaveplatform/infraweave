package assembly

import (
	"testing"
)

// TestUnitRegistryHostOfThePublicURL checks the host a run's credentials
// block names: the public URL's, its port kept unless it is 443, and none
// for a URL that does not parse.
func TestUnitRegistryHostOfThePublicURL(t *testing.T) {
	for u, want := range map[string]string{
		"https://infraweave.example.test":          "infraweave.example.test",
		"https://infraweave.example.test:443/":     "infraweave.example.test",
		"https://infraweave.example.test:8443/api": "infraweave.example.test:8443",
		"://": "",
	} {
		if got := Host(u); got != want {
			t.Errorf("Host(%q) = %q, want %q", u, got, want)
		}
	}
}

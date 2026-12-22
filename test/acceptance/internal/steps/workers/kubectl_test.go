package workers

import (
	"strings"
	"testing"
)

// kubectl starts outside FIPS 140-3 mode, whatever the test binary runs
// in: a kubectl built with a toolchain whose FIPS mode needs a FIPS
// OpenSSL panics at start under fips140=only. Every other GODEBUG
// setting and variable passes through.
func TestUnitKubectlStartsWithoutTheTestsFIPSSettings(t *testing.T) {
	got := kubectlEnviron([]string{
		"PATH=/bin", "GOFIPS140=v1.0.0", "GODEBUG=fips140=only,http2client=0", "KUBECONFIG=/k",
	})
	want := []string{"PATH=/bin", "GODEBUG=http2client=0", "KUBECONFIG=/k"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("kubectl's environment = %q, want %q", got, want)
	}
	if got := kubectlEnviron([]string{"GODEBUG=fips140=only", "HOME=/h"}); strings.Join(got, " ") != "HOME=/h" {
		t.Errorf("kubectl's environment = %q, want no GODEBUG once fips140 was its only setting", got)
	}
}

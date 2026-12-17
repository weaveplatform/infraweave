package stages

import (
	"slices"
	"testing"
)

func TestUnitAStageEnvironmentKeepsNoFIPSSetting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ in, want []string }{
		{[]string{"PATH=/bin", "GOFIPS140=certified", "GODEBUG=fips140=only"}, []string{"PATH=/bin"}},
		{[]string{"GODEBUG=http2debug=1,fips140=on,x509sha1=1"}, []string{"GODEBUG=http2debug=1,x509sha1=1"}},
		{[]string{"GODEBUG=", "HOME=/home/user"}, []string{"HOME=/home/user"}},
		{[]string{"GOFIPS140X=1", "MY_GODEBUG=fips140=only"}, []string{"GOFIPS140X=1", "MY_GODEBUG=fips140=only"}},
	} {
		if got := WithoutFIPS(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("WithoutFIPS(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

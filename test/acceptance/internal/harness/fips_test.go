package harness

import (
	"crypto/fips140"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

func TestUnitTheTestBinaryRecordsItsFIPSModeAndModule(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "evidence")
	if err := WriteTestBinaryFIPS(dir); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(dir, deployment.TestBinaryFIPSFile))
	if err != nil {
		t.Fatal(err)
	}
	var got deployment.TestBinaryFIPS
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := map[bool]string{true: "on", false: "off"}[fips140.Enabled()]
	if fips140.Enforced() {
		want = "only"
	}
	if got.Mode != want || got.Module != fips140.Version() || got.Module == "" {
		t.Errorf("recorded %+v, want mode %s and module %s", got, want, fips140.Version())
	}
}

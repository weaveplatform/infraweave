package statetest

import (
	"path/filepath"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// The state files an import takes and refuses.
const (
	PlainState     = `{"version":4,"terraform_version":"1.15.0","serial":3,"lineage":"l-1","outputs":{}}`
	EncryptedState = `{"meta":{"key_provider.pbkdf2.k":"e30="},"encrypted_data":"AAEC","encryption_version":"v0"}`
)

// RecordedEncryptedState is the envelope OpenTofu wrote with state
// encryption, including the serial and lineage it leaves in the clear.
func RecordedEncryptedState(t testing.TB) string {
	t.Helper()
	b, err := repofiles.Read(t, filepath.Join("test/fixtures/vendor-documents/opentofu", "state-encrypted.json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

package password

import (
	"bytes"
	"strings"
	"testing"

	accessassembly "github.com/weaveplatform/infraweave/internal/access/assembly"
)

func TestUnitPBKDF2HashVerifiesThroughTheBreakGlassVerifier(t *testing.T) {
	var out bytes.Buffer
	if err := Hash(PBKDF2, strings.NewReader(" correct horse \n"), &out); err != nil {
		t.Fatal(err)
	}
	hash := strings.TrimSuffix(out.String(), "\n")
	if !accessassembly.VerifyPassword(hash, " correct horse ") || accessassembly.VerifyPassword(hash, "correct horse") {
		t.Errorf("the access domain does not verify %q as the password it hashes", hash)
	}
}

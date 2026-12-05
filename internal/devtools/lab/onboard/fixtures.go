package onboard

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"strings"

	oklogulid "github.com/oklog/ulid/v2"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
)

// NewFixtureSecrets generates the credentials shared by the runner's Dex
// and its deployed test platform.
func NewFixtureSecrets() (Secrets, error) {
	s := Secrets{
		OperatorID: oklogulid.Make().String(), OperatorSecret: rand.Text(),
		BreakGlassPassword: rand.Text(), ClientID: "infraweave", ClientSecret: rand.Text(),
		UserEmail: "lab@example.invalid", UserPassword: rand.Text(),
	}
	var hash bytes.Buffer
	if err := password.Hash(password.PBKDF2, strings.NewReader(s.BreakGlassPassword), &hash); err != nil {
		return Secrets{}, fmt.Errorf("hash the break-glass password: %w", err)
	}
	s.BreakGlassHash = strings.TrimSpace(hash.String())
	return s, nil
}

package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/weaveplatform/infraweave/internal/app"
)

func TestUnitHashPassword(t *testing.T) {
	var out bytes.Buffer
	if err := hashPassword("break-glass", strings.NewReader("correct horse\n"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "$pbkdf2-sha256$") {
		t.Errorf("break-glass hash = %q", out.String())
	}

	out.Reset()
	if err := hashPassword("dex", strings.NewReader("correct horse\r\n"), &out); err != nil {
		t.Fatal(err)
	}
	hash := strings.TrimSuffix(out.String(), "\n")
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("correct horse")); err != nil {
		t.Errorf("dex hash does not verify: %v", err)
	}
	if cost, err := bcrypt.Cost([]byte(hash)); err != nil || cost != dexCost {
		t.Errorf("dex cost = %d, %v", cost, err)
	}

	for _, tc := range []struct {
		scheme, in string
		want       error
	}{
		{"dex", "", app.ErrNoPassword},
		{"dex", "\n", app.ErrNoPassword},
		{"break-glass", "", app.ErrNoPassword},
		{"md5", "secret\n", errScheme},
		{"", "secret\n", errScheme},
	} {
		if err := hashPassword(tc.scheme, strings.NewReader(tc.in), &bytes.Buffer{}); !errors.Is(err, tc.want) {
			t.Errorf("hashPassword(%q, %q) = %v, want %v", tc.scheme, tc.in, err, tc.want)
		}
	}
}

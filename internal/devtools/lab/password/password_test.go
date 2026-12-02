package password

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"golang.org/x/crypto/bcrypt"

	"github.com/weaveplatform/infraweave/internal/app"
)

func TestUnitHash(t *testing.T) {
	var out bytes.Buffer
	if err := Hash(PBKDF2, strings.NewReader("correct horse\n"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "$pbkdf2-sha256$") {
		t.Errorf("pbkdf2 hash = %q", out.String())
	}

	out.Reset()
	if err := Hash(Bcrypt, strings.NewReader("correct horse\r\n"), &out); err != nil {
		t.Fatal(err)
	}
	hash := strings.TrimSuffix(out.String(), "\n")
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("correct horse")); err != nil {
		t.Errorf("bcrypt hash does not verify: %v", err)
	}
	if cost, err := bcrypt.Cost([]byte(hash)); err != nil || cost != BcryptCost {
		t.Errorf("bcrypt cost = %d, %v", cost, err)
	}

	for _, tc := range []struct {
		scheme, in string
		want       error
	}{
		{Bcrypt, "", app.ErrNoPassword},
		{Bcrypt, "\n", app.ErrNoPassword},
		{PBKDF2, "", app.ErrNoPassword},
		{"md5", "secret\n", ErrScheme},
		{"break-glass", "secret\n", ErrScheme},
		{"", "secret\n", ErrScheme},
	} {
		if err := Hash(tc.scheme, strings.NewReader(tc.in), &bytes.Buffer{}); !errors.Is(err, tc.want) {
			t.Errorf("Hash(%q, %q) = %v, want %v", tc.scheme, tc.in, err, tc.want)
		}
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("closed") }

func TestUnitHashReportsAnUnreadableInput(t *testing.T) {
	for _, scheme := range []string{PBKDF2, Bcrypt} {
		if err := Hash(scheme, failingReader{}, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "read the password") {
			t.Errorf("Hash(%s) of an unreadable input = %v", scheme, err)
		}
	}
	long := strings.Repeat("x", 73) + "\n"
	if err := Hash(Bcrypt, strings.NewReader(long), &bytes.Buffer{}); err == nil || strings.Contains(err.Error(), "xxxx") {
		t.Errorf("Hash(bcrypt) of a password bcrypt refuses = %v", err)
	}
}

func command(t *testing.T, scheme, stdin string) (string, string, error) {
	t.Helper()
	cmd := NewCommand(func(c *cobra.Command) (Settings, error) {
		s, err := c.Flags().GetString("scheme")
		return Settings{Scheme: s}, err
	})
	var out, errOut bytes.Buffer
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"hash", "--scheme", scheme})
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func TestUnitHashCommandPrintsOneLineAndNothingElse(t *testing.T) {
	const pw = "s3cret pass"
	for _, scheme := range []string{PBKDF2, Bcrypt} {
		out, errOut, err := command(t, scheme, pw+"\n")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") || strings.Contains(out, pw) || errOut != "" {
			t.Errorf("%s printed %q and %q", scheme, out, errOut)
		}
	}
	if _, _, err := command(t, "dex", "s3cret\n"); !errors.Is(err, ErrScheme) || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("an unknown scheme = %v", err)
	}
}

func TestUnitHashCommandLoadFailureStopsIt(t *testing.T) {
	want := errors.New("config")
	cmd := NewCommand(func(*cobra.Command) (Settings, error) { return Settings{}, want })
	cmd.SetArgs([]string{"hash"})
	cmd.SetOut(&bytes.Buffer{})
	if err := cmd.Execute(); !errors.Is(err, want) {
		t.Errorf("Execute = %v", err)
	}
	cmd.SetArgs(nil)
	if err := cmd.Execute(); err != nil {
		t.Errorf("password alone = %v", err)
	}
}

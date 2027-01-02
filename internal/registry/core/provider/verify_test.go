package provider_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/internal/registry/core/provider"
)

// verifyFixture is a file of testdata/verify, made once with GnuPG and
// shasum -a 256: signer.asc's key detach-signed SHA256SUMS into
// SHA256SUMS.sig, and with --digest-algo SHA1 into SHA256SUMS.sha1.sig;
// other.asc is a key that signed nothing.
func verifyFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := repofiles.Read(t, "internal/registry/core/provider/testdata/verify/"+name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestUnitVerifyProviderVersion checks each clause of what verification
// does, "Verify the GPG signature of the SHA256SUMS file, confirm the
// file contains entries for all registered platform archives and verify
// their checksums", answering the first failure. A signature made with
// SHA-1 fails on every server, with or without FIPS 140-3 enforcement.
//
// ref: Spacelift's request docs, "Verify Version"; decision 0014 § "Provider versions"; C376
func TestUnitVerifyProviderVersion(t *testing.T) {
	signer, other := string(verifyFixture(t, "signer.asc")), string(verifyFixture(t, "other.asc"))
	sums, sig := verifyFixture(t, "SHA256SUMS"), verifyFixture(t, "SHA256SUMS.sig")
	sha1Sig := verifyFixture(t, "SHA256SUMS.sha1.sig")
	linux := provider.Archive{
		Name:   provider.ArchiveName("widgets", "1.2.0", "linux", "amd64"),
		SHA256: "26125bebecb062140af4270066c8cc669ca7748af2ad679fda71a05ee9ba44c0",
	}
	darwin := provider.Archive{
		Name:   provider.ArchiveName("widgets", "1.2.0", "darwin", "arm64"),
		SHA256: "83df8eacb430e8358e090ea0bd56611bc6c9557d52bcb52d6094101d5d98467d",
	}
	windows := provider.Archive{
		Name:   provider.ArchiveName("widgets", "1.2.0", "windows", "amd64"),
		SHA256: strings.Repeat("0", 64),
	}
	tampered := append([]byte{}, sums...)
	tampered[0] ^= 1
	changed := linux
	changed.SHA256 = strings.Repeat("1", 64)

	for _, c := range []struct {
		name     string
		armor    string
		sums     []byte
		sig      []byte
		archives []provider.Archive
		want     error
		names    string
	}{
		{"signed and listed", signer, sums, sig, []provider.Archive{linux, darwin}, nil, ""},
		{"no archive registered", signer, sums, sig, nil, nil, ""},
		{"one byte of the sums changed", signer, tampered, sig, []provider.Archive{linux, darwin}, provider.ErrSignature, ""},
		{"another key", other, sums, sig, []provider.Archive{linux, darwin}, provider.ErrSignature, ""},
		{"no signature", signer, sums, []byte("not a signature"), nil, provider.ErrSignature, ""},
		{
			"an archive the sums do not list", signer, sums, sig,
			[]provider.Archive{linux, darwin, windows},
			provider.ErrArchiveNotListed, "terraform-provider-widgets_1.2.0_windows_amd64.zip",
		},
		{
			"another checksum", signer, sums, sig,
			[]provider.Archive{changed, darwin},
			provider.ErrArchiveChecksum, "terraform-provider-widgets_1.2.0_linux_amd64.zip",
		},
		{"a bad signature and an unlisted archive", other, sums, sig, []provider.Archive{windows}, provider.ErrSignature, ""},
		{"a signature made with SHA-1", signer, sums, sha1Sig, []provider.Archive{linux}, provider.ErrSignature, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := provider.Verify(c.armor, c.sums, c.sig, c.archives)
			switch {
			case c.want == nil && err != nil:
				t.Errorf("Verify = %v, want nil", err)
			case c.want != nil && !errors.Is(err, c.want):
				t.Errorf("Verify = %v, want %v", err, c.want)
			case c.names != "" && !strings.Contains(err.Error(), c.names):
				t.Errorf("Verify = %v, want it to name %s", err, c.names)
			}
		})
	}
}

// TestUnitArchiveName names an archive as GoReleaser's configuration for
// a provider does and spacectl requires.
//
// ref: report 15 § 10.3
func TestUnitArchiveName(t *testing.T) {
	if got := provider.ArchiveName("widgets", "1.3.0-rc.1", "plan9", "mips"); got != "terraform-provider-widgets_1.3.0-rc.1_plan9_mips.zip" {
		t.Errorf("ArchiveName = %s", got)
	}
}

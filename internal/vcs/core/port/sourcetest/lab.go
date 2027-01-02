package sourcetest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/internal/vcs/adapters/labrepo"
	"github.com/weaveplatform/infraweave/internal/vcs/core/port"
)

// LabEnv returns the lab the vcs suite names, failing t, naming each
// variable, unless every one of need, which are labrepo's Env names, is
// set. A TestE2E test runs only inside the vcs suite, which sets them, so
// an unset one is a missing prerequisite, never a reason to skip.
func LabEnv(t testing.TB, need ...string) labrepo.Lab {
	t.Helper()
	lab, err := labrepo.FromEnv(need...)
	if err != nil {
		t.Fatalf("%v: infraweave-lab run --hosting-environment local-machine --capability-profile vcs-provider-integration "+
			"--version-control-provider <provider> sets them", err)
	}
	return lab
}

// LabRoots returns the certificates in the PEM file caFile, the lab
// container's own, and a client that trusts them alone, failing t when
// the file holds none.
func LabRoots(t *testing.T, caFile string) (*x509.CertPool, *http.Client) {
	t.Helper()
	roots, err := labRoots(t, caFile)
	if err != nil {
		t.Fatal(err)
	}
	return roots, &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
	}}
}

// ErrNoCertificate reports a CA file that holds no PEM certificate.
var ErrNoCertificate = errors.New("sourcetest: no certificate")

func labRoots(tb testing.TB, caFile string) (*x509.CertPool, error) {
	tb.Helper()
	pem, err := repofiles.Read(tb, caFile)
	if err != nil {
		return nil, fmt.Errorf("sourcetest: lab CA: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%w in %s", ErrNoCertificate, caFile)
	}
	return roots, nil
}

// Lab is what a Source must find in repo, a repository holding the
// fixed history, whose host lacks missing.
func Lab(repo, missing port.Repository) Repository {
	return Repository{
		Repo: repo, Missing: missing,
		Branch: labrepo.Branch, Tag: labrepo.Tag, TagObject: labrepo.TagObject, Tagged: labrepo.Tagged,
		Base: labrepo.Base, Head: labrepo.Head,
		File: labrepo.File, Content: []byte(labrepo.Content), Changed: labrepo.Changed(),
	}
}

// ErrHost reports a host that answers a fetch with a server error.
var ErrHost = errors.New("sourcetest: the host failed the fetch")

// advertisement is the content type of a smart-HTTP ref advertisement
// for a fetch.
const advertisement = "application/x-git-upload-pack-advertisement"

// Reads reports whether git, signing in as c's username and token, may
// fetch the repository at cloneURL: whether its smart-HTTP ref
// advertisement answers, the first request of every clone. Any other
// answer below 500 is a refusal, as hosts refuse a repository by 401,
// 403, 404 or a sign-in page; a server error or no answer is an error.
func Reads(ctx context.Context, client *http.Client, cloneURL string, c port.Credential) (bool, error) {
	u := strings.TrimSuffix(cloneURL, "/") + "/info/refs?service=git-upload-pack"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, fmt.Errorf("sourcetest: %w", err)
	}
	req.SetBasicAuth(c.Username, string(c.Token))
	req.Header.Set("Git-Protocol", "version=2")
	resp, err := client.Do(req)
	if err != nil {
		return false, fmt.Errorf("sourcetest: fetch %s: %w", cloneURL, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= http.StatusInternalServerError {
		return false, fmt.Errorf("%w: %s: %s", ErrHost, cloneURL, resp.Status)
	}
	return resp.StatusCode == http.StatusOK &&
		resp.Header.Get("Content-Type") == advertisement, nil
}

// Scope fails t unless c reads the repository at own, and reads the one
// at other exactly when c is wide: a GitHub installation token narrowed
// to a repository reaches it alone, and an integration's own token
// reaches every repository the integration does.
func Scope(t *testing.T, client *http.Client, c port.Credential, own, other string, wide bool) {
	t.Helper()
	for _, r := range []struct {
		url  string
		want bool
	}{{own, true}, {other, wide}} {
		got, err := Reads(t.Context(), client, r.url, c)
		if err != nil || got != r.want {
			t.Errorf("the credential reads %s = %t, %v; want %t", r.url, got, err, r.want)
		}
	}
}

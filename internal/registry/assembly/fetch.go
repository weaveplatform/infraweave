package assembly

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"

	"github.com/weaveplatform/infraweave/internal/platform/httpkit/client"
)

// FetchClient is the client a pushed version's tarball is fetched
// through: the system's roots and those of s's CAFile, whose redirects
// are followed to https URLs alone. A CAFile that cannot be read or holds
// no certificate fails it, naming registry.modules.ca_file.
//
// ref: decision 0014 § "Constraints"
func FetchClient(s Settings) (*http.Client, error) {
	transport, _ := http.DefaultTransport.(*http.Transport)
	transport = transport.Clone()
	if f := s.Modules.CAFile; f != "" {
		pem, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("%w: registry.modules.ca_file: %w", ErrConfig, err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil {
			return nil, fmt.Errorf("%w: system roots: %w", ErrConfig, err)
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%w: registry.modules.ca_file %s holds no PEM certificate", ErrConfig, f)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Transport: client.Transport{Dependency: client.RegistrySource, Next: transport}, CheckRedirect: httpsRedirects}, nil
}

// errRedirectLoop refuses a tarball whose redirects do not end.
var errRedirectLoop = errors.New("registry: the tarball URL redirects more than ten times")

// errInsecureRedirect refuses a tarball's redirect to a URL that is not
// https.
var errInsecureRedirect = errors.New("registry: the tarball URL redirects to a URL that is not https")

// httpsRedirects follows a redirect to an https URL, at most ten.
func httpsRedirects(req *http.Request, via []*http.Request) error {
	if req.URL.Scheme != "https" {
		return fmt.Errorf("%w: %s", errInsecureRedirect, req.URL.Redacted())
	}
	if len(via) >= 10 {
		return errRedirectLoop
	}
	return nil
}

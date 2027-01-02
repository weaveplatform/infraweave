package gcp

import (
	"crypto/x509"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
)

// Google's endpoints, which Settings' empty fields mean.
const (
	DefaultIAMEndpoint            = "https://iam.googleapis.com"
	DefaultIAMCredentialsEndpoint = "https://iamcredentials.googleapis.com" //nolint:gosec // an endpoint, not a credential
	DefaultSTSEndpoint            = "https://sts.googleapis.com"
)

// Settings are cloud.gcp: the installation's Google Cloud project, where
// each stack's Google Cloud integration's service account is created, the
// identity the server acts in it as, and Google's endpoints. That identity
// holds roles/iam.serviceAccountAdmin and
// roles/iam.serviceAccountTokenCreator in the project. No key file is
// read.
//
// ref: decision 0006 § "Google Cloud integration credentials"
// ref: decision 0006 § "The server's identity across clouds"
type Settings struct {
	// Project is the installation's integration project's ID. It must be
	// a project of its own, holding only the iw- service accounts the server
	// creates: Service Account Admin authorizes account creation on the
	// project, and with Token Creator reaches every account in it, so the
	// server's own accounts, the installation service account and the
	// workload identity pool live in other projects. Without it the
	// installation serves no Google Cloud integration.
	Project string `mapstructure:"project"`
	// Identity is how the server obtains its Google Cloud token: IdentityDefault,
	// also what empty means, the service account of its Google Cloud host
	// from the metadata server; or IdentityAWS or IdentityAzure, its
	// host's identity token, exchanged at Google's Security Token Service
	// through WorkloadIdentityProvider for a federated token, which
	// impersonates ServiceAccount.
	Identity string `mapstructure:"identity"`
	// WorkloadIdentityProvider is the full resource name of the workload
	// identity pool provider that trusts the host's identity,
	// projects/<number>/locations/global/workloadIdentityPools/<pool>/providers/<provider>.
	WorkloadIdentityProvider string `mapstructure:"workload_identity_provider"`
	// ServiceAccount is the email of the installation's own service
	// account, which the federated token impersonates.
	ServiceAccount string `mapstructure:"service_account"`
	// Audience is the application the Azure host's managed identity token
	// is asked for, which Entra ID issues it for and the provider allows.
	Audience string `mapstructure:"audience"`
	// IAMEndpoint, IAMCredentialsEndpoint and STSEndpoint are the base URLs
	// of IAM, IAM Credentials and the Security Token Service, Google's
	// when empty.
	IAMEndpoint            string `mapstructure:"iam_endpoint"`
	IAMCredentialsEndpoint string `mapstructure:"iamcredentials_endpoint"`
	STSEndpoint            string `mapstructure:"sts_endpoint"`
	// CAFile is a PEM bundle trusted beside the system's roots for
	// Google's endpoints, such as a proxy's or a test's.
	CAFile string `mapstructure:"ca_file"`
}

// The identities Settings.Identity names.
const (
	IdentityDefault = "default"
	IdentityAWS     = "aws"
	IdentityAzure   = "azure"
)

// Configured reports whether the installation has a project to create
// stacks' service accounts in; an identity alone names none.
func (s Settings) Configured() bool { return s.Project != "" }

// ErrSettings reports a cloud.gcp setting the server cannot start with.
var ErrSettings = errors.New("invalid cloud.gcp setting")

// The forms of a project ID, a provider's resource name and a service
// account's email, as Google Cloud accepts them.
var (
	projectID = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	provider  = regexp.MustCompile(`^projects/\d+/locations/global/workloadIdentityPools/[a-z0-9-]+/providers/[a-z0-9-]+$`)
	email     = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// Validate refuses an identity it does not know; and, with a project, a
// project ID Google Cloud would refuse, a provider and a service account that
// the identity needs and lacks or does not use, an audience outside the
// Azure identity, an endpoint that is not an https URL and a CA file that
// does not read as PEM.
func (s Settings) Validate() error {
	var errs []error
	refuse := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s", ErrSettings, fmt.Sprintf(format, args...)))
	}
	switch s.Identity {
	case "", IdentityDefault, IdentityAWS, IdentityAzure:
	default:
		refuse("cloud.gcp.identity %q is none of %s, %s and %s", s.Identity, IdentityDefault, IdentityAWS, IdentityAzure)
	}
	if !s.Configured() {
		return errors.Join(errs...)
	}
	if !projectID.MatchString(s.Project) {
		refuse("cloud.gcp.project %q is not a Google Cloud project ID", s.Project)
	}
	federated := s.Identity == IdentityAWS || s.Identity == IdentityAzure
	switch {
	case federated && !provider.MatchString(s.WorkloadIdentityProvider):
		refuse("cloud.gcp.workload_identity_provider %q is not a workload identity pool provider's resource name, "+
			"which cloud.gcp.identity %s needs", s.WorkloadIdentityProvider, s.Identity)
	case !federated && s.WorkloadIdentityProvider != "":
		refuse("cloud.gcp.workload_identity_provider applies only with cloud.gcp.identity aws or azure")
	}
	switch {
	case federated && !email.MatchString(s.ServiceAccount):
		refuse("cloud.gcp.service_account %q is not a service account's email, which cloud.gcp.identity %s needs",
			s.ServiceAccount, s.Identity)
	case !federated && s.ServiceAccount != "":
		refuse("cloud.gcp.service_account applies only with cloud.gcp.identity aws or azure")
	}
	switch {
	case s.Identity == IdentityAzure && s.Audience == "":
		refuse("cloud.gcp.audience is required with cloud.gcp.identity azure")
	case s.Identity != IdentityAzure && s.Audience != "":
		refuse("cloud.gcp.audience applies only with cloud.gcp.identity azure")
	}
	for name, v := range map[string]string{
		"iam_endpoint": s.IAMEndpoint, "iamcredentials_endpoint": s.IAMCredentialsEndpoint, "sts_endpoint": s.STSEndpoint,
	} {
		if u, err := url.Parse(v); v != "" && (err != nil || u.Scheme != "https" || u.Host == "") {
			refuse("cloud.gcp.%s %q is not an https URL", name, v)
		}
	}
	if s.CAFile != "" {
		if _, err := roots(s.CAFile); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// roots are the system's roots with the PEM certificates of file added.
func roots(file string) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	b, err := os.ReadFile(file) //nolint:gosec // the operator's own setting names it
	if err != nil {
		return nil, fmt.Errorf("%w: cloud.gcp.ca_file: %w", ErrSettings, err)
	}
	if !pool.AppendCertsFromPEM(b) {
		return nil, fmt.Errorf("%w: cloud.gcp.ca_file %s holds no PEM certificate", ErrSettings, file)
	}
	return pool, nil
}

// or is v, or fallback when v is empty, with no trailing slash.
func or(v, fallback string) string {
	if v == "" {
		v = fallback
	}
	for len(v) > 0 && v[len(v)-1] == '/' {
		v = v[:len(v)-1]
	}
	return v
}

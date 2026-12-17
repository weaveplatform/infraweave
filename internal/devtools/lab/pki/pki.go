package pki

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/test/deps"
)

// The files Issue writes: the run's CA, Gitea's server certificate it
// signs for localhost, gitea, 127.0.0.1 and ::1, and Gitea's key.
const (
	CA          = "gitea-ca.pem"
	Certificate = "gitea-cert.pem"
	Key         = "gitea-key.pem"
)

// The other services Issue signs a certificate for: Dex at its network
// alias, and the TLS front of a deployed server on loopback.
const (
	Dex    = "dex"
	Server = "server"
)

// CertificateOf and KeyOf are the files of the certificate and key Issue
// writes for service.
func CertificateOf(service string) string { return service + "-cert.pem" }

// KeyOf is the file of service's key; see CertificateOf.
func KeyOf(service string) string { return service + "-key.pem" }

// ErrTLS is returned when the fixture cannot be issued.
var ErrTLS = errors.New("tls issue")

// Issue creates directory, readable by its owner alone, and writes the
// fixture's CA, Gitea's certificate and key, and a certificate and key the
// same CA signs for each of services, in it. An existing directory is
// refused, so a fixture is never replaced.
func Issue(directory string, services ...string) error {
	if directory == "" {
		return fmt.Errorf("%w: --directory is required", ErrTLS)
	}
	if err := os.Mkdir(directory, 0o700); err != nil {
		return fmt.Errorf("%w: create the fixture directory: %w", ErrTLS, err)
	}
	if err := deps.WriteFixturePKI(directory, services...); err != nil {
		return fmt.Errorf("%w: %w", ErrTLS, err)
	}
	return nil
}

// Settings are the tls commands' settings, the tls section of
// infraweave-lab's configuration.
type Settings struct {
	// Directory is the new directory tls issue writes the fixture to.
	Directory string `mapstructure:"directory"`
}

// NewCommand returns the tls command and its issue subcommand; load reads
// their settings.
func NewCommand(load func(*cobra.Command) (Settings, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tls",
		Short: "Issue a local deployment's TLS fixture",
		Long: "tls issues the TLS fixture a local deployment's Gitea serves: a CA and a server\n" +
			"certificate it signs for localhost, 127.0.0.1 and ::1, with FIPS-compatible keys.\n" +
			"The local-docker-services infrastructure issues its own during up; tls issue writes one for\n" +
			"a deployment made another way.",
		Example: "  infraweave-lab tls issue --directory /tmp/infraweave-lab-pki",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	issue := &cobra.Command{
		Use:   "issue",
		Short: "Write a new FIPS-compatible CA and localhost server certificate to a new private directory",
		Long: "issue creates --directory, readable by its owner alone, and writes " + CA + ",\n" +
			Certificate + " and " + Key + " in it. It refuses an existing directory, so a fixture\n" +
			"is never replaced.",
		Example: "  infraweave-lab tls issue --directory /tmp/infraweave-lab-pki",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			return Issue(s.Directory)
		},
	}
	issue.Flags().String("directory", "", "New directory to write the fixture to, readable by its owner alone.\n"+
		"Values: a path that does not exist yet; an existing directory is refused.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	cmd.AddCommand(issue)
	return cmd
}

package pki

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/test/deps"
)

// The files Issue writes: the CA, the server certificate it signs for
// localhost, 127.0.0.1 and ::1, and the server's key.
const (
	CA          = "gitea-ca.pem"
	Certificate = "gitea-cert.pem"
	Key         = "gitea-key.pem"
	// DexCA and DexKey name the issuer's trust and private key files.
	DexCA  = "dex-ca.pem"
	DexKey = "dex-key.pem"
	// ServerCA, ServerCertificate and ServerKey name the ingress TLS files.
	ServerCA          = "server-ca.pem"
	ServerCertificate = "server-cert.pem"
	ServerKey         = "server-key.pem"
)

// ErrTLS is returned when the fixture cannot be issued.
var ErrTLS = errors.New("tls issue")

// Issue creates directory, readable by its owner alone, and writes the
// fixture's CA, certificate and key in it. An existing directory is
// refused, so a fixture is never replaced.
func Issue(directory string) error {
	return issue(directory, deps.WriteFixturePKI)
}

// IssueDeployed adds HTTPS fixtures for Dex and the server ingress. Dex
// and Gitea answer at their Docker aliases as well as their mapped ports.
func IssueDeployed(directory, dexHost string) error {
	return issue(directory, func(dir string) error { return deps.WriteDeployedFixturePKI(dir, dexHost) })
}

func issue(directory string, write func(string) error) error {
	if directory == "" {
		return fmt.Errorf("%w: --directory is required", ErrTLS)
	}
	if err := os.Mkdir(directory, 0o700); err != nil {
		return fmt.Errorf("%w: create the fixture directory: %w", ErrTLS, err)
	}
	if err := write(directory); err != nil {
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
		Short: "Issue the lab's TLS fixture",
		Long: "tls issues the TLS fixture a lab deployment's Gitea serves: a CA and a server\n" +
			"certificate it signs for localhost, 127.0.0.1 and ::1, with FIPS-compatible keys.\n" +
			"The dockerservices platform issues its own during up; tls issue writes one for\n" +
			"a deployment made another way.",
		Example: "  infraweave-lab tls issue --directory /tmp/lab-pki",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	issue := &cobra.Command{
		Use:   "issue",
		Short: "Write a new FIPS-compatible CA and localhost server certificate to a new private directory",
		Long: "issue creates --directory, readable by its owner alone, and writes " + CA + ",\n" +
			Certificate + " and " + Key + " in it. It refuses an existing directory, so a fixture\n" +
			"is never replaced.",
		Example: "  infraweave-lab tls issue --directory /tmp/lab-pki",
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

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
)

// ErrTLS is returned when the fixture cannot be issued.
var ErrTLS = errors.New("tls issue")

// Issue creates directory, readable by its owner alone, and writes the
// fixture's CA, certificate and key in it. An existing directory is
// refused, so a fixture is never replaced.
func Issue(directory string) error {
	if directory == "" {
		return fmt.Errorf("%w: --directory is required", ErrTLS)
	}
	if err := os.Mkdir(directory, 0o700); err != nil {
		return fmt.Errorf("%w: create the fixture directory: %w", ErrTLS, err)
	}
	if err := deps.WriteFixturePKI(directory); err != nil {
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
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	issue := &cobra.Command{
		Use:   "issue",
		Short: "Write a new FIPS-compatible CA and localhost server certificate to a new private directory",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			return Issue(s.Directory)
		},
	}
	issue.Flags().String("directory", "", "new private directory for the fixture")
	cmd.AddCommand(issue)
	return cmd
}

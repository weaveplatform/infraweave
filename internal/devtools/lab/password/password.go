package password

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/crypto/bcrypt"

	"github.com/weaveplatform/infraweave/internal/app"
)

// The schemes Hash knows.
const (
	// PBKDF2 is the break-glass hash infraweave auth hash-password prints.
	PBKDF2 = "pbkdf2"
	// Bcrypt is the hash of a Dex static password.
	Bcrypt = "bcrypt"
)

// ErrScheme reports a --scheme Hash does not know.
var ErrScheme = errors.New("password hash: --scheme must be " + PBKDF2 + " or " + Bcrypt)

// BcryptCost is bcrypt's work factor for Dex's static password. Dex refuses
// a cost below 10 and pays the cost on every sign-in, and infraweave-lab
// signs in a handful of times per run.
const BcryptCost = 12

// Settings are the password command's settings, the password section of
// infraweave-lab's configuration.
type Settings struct {
	// Scheme is pbkdf2 or bcrypt.
	Scheme string `mapstructure:"scheme"`
}

// NewCommand returns the password command and its hash subcommand; load
// reads their settings.
func NewCommand(load func(*cobra.Command) (Settings, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "password",
		Short: "Hash the passwords infraweave-lab's deployments sign in with",
		Long: "password hashes a password read on standard input, for a local deployment's\n" +
			"configuration: an organization's break-glass credential or Dex's static user.\n" +
			"The password is never a flag or a setting, so it never appears in a process\n" +
			"list or a file.",
		Example: "  printf '%s\\n' \"$password\" | infraweave-lab password hash --scheme bcrypt",
		Args:    cobra.NoArgs,
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	hash := &cobra.Command{
		Use:   "hash",
		Short: "Print the pbkdf2 or bcrypt hash of the password read on standard input",
		Long: "hash reads the password as the first line of standard input, so it never\n" +
			"appears in a process list, and prints its hash: pbkdf2 is the break-glass hash\n" +
			"infraweave auth hash-password prints, bcrypt the hash of a Dex static password.\n" +
			"Spaces are part of the password; only the line's end is trimmed. An empty\n" +
			"password fails.",
		Example: "  printf '%s\\n' \"$password\" | infraweave-lab password hash --scheme pbkdf2",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			return Hash(s.Scheme, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	hash.Flags().String("scheme", "", "Hash scheme.\n"+
		"Values: "+PBKDF2+" is the break-glass hash infraweave auth hash-password prints;\n"+
		Bcrypt+", at cost "+strconv.Itoa(BcryptCost)+", is the hash of a Dex static password.\n"+
		"Default: none; it is required.\n"+
		"When: "+PBKDF2+" for an organization's break-glass credential, "+Bcrypt+" for the static user\n"+
		"of a deployment's Dex.")
	cmd.AddCommand(hash)
	return cmd
}

// Hash writes the scheme hash of the password on the first line of in, and
// a newline, to out. Only the line's end is trimmed: spaces are part of the
// password.
func Hash(scheme string, in io.Reader, out io.Writer) error {
	switch scheme {
	case PBKDF2:
		return app.HashPassword(in, out) //nolint:wrapcheck // names itself
	case Bcrypt:
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("password hash: read the password: %w", err)
		}
		password := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if password == "" {
			return app.ErrNoPassword
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), BcryptCost)
		if err != nil {
			return fmt.Errorf("password hash: %w", err)
		}
		_, err = fmt.Fprintln(out, string(hash))
		return err //nolint:wrapcheck // a write to the caller's writer
	default:
		return ErrScheme
	}
}

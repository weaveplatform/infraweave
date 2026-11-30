package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/crypto/bcrypt"

	"github.com/weaveplatform/infraweave/internal/app"
)

// errScheme reports a --scheme hash-password does not know.
var errScheme = errors.New("hash-password: --scheme must be break-glass or dex")

// dexCost is bcrypt's work factor for Dex's static password. Dex refuses a
// cost below 10 and pays the cost on every sign-in, and the lab signs in a
// handful of times per batch.
const dexCost = 12

// hashPasswordCommand prints the hash of the password on standard input in
// the format its consumer verifies. The password is read from standard
// input so it never appears in a process list.
func hashPasswordCommand() *cobra.Command {
	var scheme string
	cmd := &cobra.Command{
		Use:   "hash-password",
		Short: "Print the break-glass or Dex hash of the password read on standard input",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return hashPassword(scheme, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&scheme, "scheme", "", "break-glass, the hash infraweave auth hash-password prints, or dex, bcrypt for a Dex static password")
	return cmd
}

func hashPassword(scheme string, in io.Reader, out io.Writer) error {
	switch scheme {
	case "break-glass":
		return app.HashPassword(in, out) //nolint:wrapcheck // names itself
	case "dex":
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("hash-password: read the password: %w", err)
		}
		password := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if password == "" {
			return app.ErrNoPassword
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), dexCost)
		if err != nil {
			return fmt.Errorf("hash-password: %w", err)
		}
		_, err = fmt.Fprintln(out, string(hash))
		return err //nolint:wrapcheck // a write to the caller's writer
	default:
		return errScheme
	}
}

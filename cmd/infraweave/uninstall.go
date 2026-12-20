package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/app"
	"github.com/weaveplatform/infraweave/internal/app/config"
)

// errNoOperatorSecret reports standard input that holds no operator key
// secret.
var errNoOperatorSecret = errors.New("no operator key secret on standard input")

func uninstallCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "uninstall --operator-key <id> [--delete]",
		Short: "Delete, organization by organization, everything this installation created, through its API",
		Long: "Signs in to the operator API at server.public_url with the operator key --operator-key names, " +
			"whose secret is the first line of standard input, so it never appears in a process list or shell " +
			"history. Without --delete it lists every organization's stacks and cloud integrations, and the " +
			"organization, as \"<organization> <kind> <ID> <name>\", and deletes nothing. With --delete it " +
			"deletes them through the API, each read back as a 404, then the Entra applications and iw- service " +
			"accounts the cloud settings still find, and exits non-zero naming anything that remains. Run it " +
			"while serve and scheduler run, before the modules are destroyed.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := config.Load(cmd.Flags())
			if err != nil {
				return err
			}
			id, _ := cmd.Flags().GetString("operator-key")
			secret, err := firstLine(cmd.InOrStdin())
			if err != nil {
				return err
			}
			del, _ := cmd.Flags().GetBool("delete")
			return app.Uninstall(cmd.Context(), *c, app.OperatorKey{ID: id, Secret: secret}, cmd.OutOrStdout(), del)
		},
	}
	config.FileFlag(cmd.Flags())
	// Neither flag is a setting, so config.Load never binds them.
	cmd.Flags().String("operator-key", "", "ULID of an operator key in auth.operator.keys")
	_ = cmd.MarkFlagRequired("operator-key") // the flag is defined on the line above
	cmd.Flags().Bool("delete", false, "delete what the listing names, rather than only list it")
	return cmd
}

// firstLine is the first line of in, its end trimmed.
func firstLine(in io.Reader) (string, error) {
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read the operator key secret: %w", err)
	}
	s := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
	if s == "" {
		return "", errNoOperatorSecret
	}
	return s, nil
}

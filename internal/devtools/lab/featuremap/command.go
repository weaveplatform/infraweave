package featuremap

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
)

// Settings are the maps commands' settings, the maps section of
// infraweave-lab's configuration.
type Settings struct {
	// Output is the file the joined map is written to.
	Output string `mapstructure:"output"`
}

// ErrNoOutput is returned when maps features names no file to write.
var ErrNoOutput = errors.New("maps features: --output names no file")

// NewCommand returns the maps command and its features subcommand; load
// reads their settings.
func NewCommand(load func(*cobra.Command) (Settings, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "maps",
		Short: "Build the selection maps the plan reads",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	features := &cobra.Command{
		Use:   "features -o " + selection.FeaturesFile + " <fragment>...",
		Short: "Join the partitions' recorded feature maps into one",
		Long: "features joins the " + selection.FeaturesFile + " that each partition's run --record-features\n" +
			"wrote: every feature covers the union of the packages and steps the maps record\n" +
			"for it. Maps of different commits, and a feature that covers no package, are\n" +
			"refused.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Output == "" {
				return ErrNoOutput
			}
			parts := make([]*selection.Features, 0, len(args))
			for _, file := range args {
				m, err := Read(file)
				if err != nil {
					return err
				}
				parts = append(parts, m)
			}
			joined, err := Join(parts...)
			if err != nil {
				return err
			}
			if err := Write(s.Output, joined); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "joined %d maps: %d features at %s in %s\n",
				len(parts), len(joined.Features), joined.Commit, s.Output)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	features.Flags().StringP("output", "o", "", "file to write the joined "+selection.FeaturesFile+" to")
	cmd.AddCommand(features)
	return cmd
}

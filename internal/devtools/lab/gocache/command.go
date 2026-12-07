package gocache

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"
)

// Settings are gocache's settings, the gocache section of infraweave-lab's
// configuration.
type Settings struct {
	// Directory is Go's build and test cache, go env GOCACHE.
	Directory string `mapstructure:"directory"`
	// Since is the time gocache age set, which gocache pack packs after.
	Since string `mapstructure:"since"`
	// Output is the archive gocache pack writes.
	Output string `mapstructure:"output"`
}

// ErrSettings is returned when a gocache subcommand lacks a setting it
// needs.
var ErrSettings = errors.New("gocache")

// NewCommand returns gocache with its age, pack and unpack subcommands;
// load reads their settings and now is the time.
func NewCommand(load func(*cobra.Command) (Settings, error), now func() time.Time) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "gocache",
		Short: "Pack what a job used of Go's build and test cache, for main to publish",
		Long: "gocache carries Go's build and test cache from a pull request's run to main. A\n" +
			"pull request's cache is its own: main cannot restore it. So each job that builds\n" +
			"and tests on the cache restored from main ages every entry after the restore,\n" +
			"packs the entries it used or wrote into an artifact at its end, and the push to\n" +
			"main unpacks the landed run's artifacts on each system and saves them as main's\n" +
			"cache. Go marks an entry used only when its time is more than an hour old, which\n" +
			"age makes every entry's.",
		Example: "  # After restoring main's cache\n" +
			"  echo \"INFRAWEAVE_LAB_GOCACHE_SINCE=$(infraweave-lab gocache age --directory \"$(go env GOCACHE)\")\" >> \"$GITHUB_ENV\"\n" +
			"  # At the job's end\n" +
			"  infraweave-lab gocache pack --directory \"$(go env GOCACHE)\" -o go-cache.tar.zst",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newAge(load, now), newPack(load), newUnpack(load, now))
	return cmd
}

func directoryFlag(cmd *cobra.Command) {
	cmd.Flags().String("directory", "", "Go's build and test cache.\n"+
		"Values: a directory, as go env GOCACHE prints it.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
}

func directory(load func(*cobra.Command) (Settings, error), cmd *cobra.Command) (Settings, error) {
	s, err := load(cmd)
	if err != nil {
		return s, err
	}
	if s.Directory == "" {
		return s, fmt.Errorf("%w: --directory names no cache", ErrSettings)
	}
	return s, nil
}

func newAge(load func(*cobra.Command) (Settings, error), now func() time.Time) *cobra.Command {
	age := &cobra.Command{
		Use:   "age --directory <cache>",
		Short: "Set every cache entry's time two hours back, so Go marks each one it uses",
		Long: "age sets the time of every entry of the cache to two hours ago and prints that\n" +
			"time, in RFC 3339, for gocache pack's --since. Go then sets the time of each\n" +
			"entry it uses to the time of use, as it does for any entry more than an hour\n" +
			"old; an entry restored minutes after main saved it would otherwise keep its time\n" +
			"and be left out of the job's pack.",
		Example: "  infraweave-lab gocache age --directory \"$(go env GOCACHE)\"",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := directory(load, cmd)
			if err != nil {
				return err
			}
			since, _, err := Aged(s.Directory, now())
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), since.UTC().Format(time.RFC3339))
			return err //nolint:wrapcheck // a write to standard output
		},
	}
	directoryFlag(age)
	return age
}

func newPack(load func(*cobra.Command) (Settings, error)) *cobra.Command {
	pack := &cobra.Command{
		Use:   "pack --directory <cache> --since <time> -o <archive>",
		Short: "Archive the cache entries a job used or wrote since gocache age",
		Long: "pack writes the cache entries whose time is after --since, those the job used or\n" +
			"wrote since gocache age, with the output each such index entry names, to a\n" +
			"zstd-compressed tar, and prints how many of the cache's entries it packed and the\n" +
			"archive's size as one Markdown line for the job summary. Go keeps the time of an\n" +
			"output it writes again with the same content, so a job's new index entry can\n" +
			"name an output the job never marked.",
		Example: "  infraweave-lab gocache pack --directory \"$(go env GOCACHE)\" -o \"$RUNNER_TEMP/go-cache.tar.zst\"",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := directory(load, cmd)
			if err != nil {
				return err
			}
			if s.Output == "" {
				return fmt.Errorf("%w: --output names no archive", ErrSettings)
			}
			since, err := time.Parse(time.RFC3339, s.Since)
			if err != nil {
				return fmt.Errorf("%w: --since %q: %w", ErrSettings, s.Since, err)
			}
			r, err := Pack(s.Directory, s.Output, since)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Go cache: packed %d of %d entries, used or written since %s, into %.1f MB.\n",
				r.Packed, r.Entries, since.UTC().Format(time.RFC3339), float64(r.Bytes)/1e6)
			return err //nolint:wrapcheck // a write to standard output
		},
	}
	directoryFlag(pack)
	pack.Flags().String("since", "", "Time gocache age printed; entries whose time is after it are packed.\n"+
		"Values: an RFC 3339 time.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; the go-cache action sets INFRAWEAVE_LAB_GOCACHE_SINCE.")
	pack.Flags().StringP("output", "o", "", "Archive to write.\n"+
		"Values: a file path; an existing file is replaced.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
	return pack
}

func newUnpack(load func(*cobra.Command) (Settings, error), now func() time.Time) *cobra.Command {
	unpack := &cobra.Command{
		Use:   "unpack --directory <cache> <archive>...",
		Short: "Write packed cache entries into a cache",
		Long: "unpack writes the entries of each archive gocache pack wrote into the cache, each\n" +
			"with the current time, refusing a name that is no cache entry. An entry two\n" +
			"archives hold is the same file, as Go names an entry by its content's hash.",
		Example: "  infraweave-lab gocache unpack --directory \"$(go env GOCACHE)\" packs/*/go-cache.tar.zst",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := directory(load, cmd)
			if err != nil {
				return err
			}
			n, err := Unpack(s.Directory, args, now())
			if err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Go cache: unpacked %d entries from %d archives.\n", n, len(args))
			return err //nolint:wrapcheck // a write to standard output
		},
	}
	directoryFlag(unpack)
	return unpack
}

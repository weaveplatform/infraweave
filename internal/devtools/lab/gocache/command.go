package gocache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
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
	// Commit is the main commit whose publish run gocache wait waits for.
	Commit string `mapstructure:"commit"`
	// Systems is the JSON list of runner systems whose go cache gocache
	// wait waits for, as the test selection's unit-systems output prints it.
	Systems string `mapstructure:"systems"`
}

// ErrSettings is returned when a gocache subcommand lacks a setting it
// needs.
var ErrSettings = errors.New("gocache")

// Tools are what the gocache commands read besides their settings: the
// time, the pause between two reads of a publish run, and the environment,
// which holds wait's GitHub token, repository and API URL.
type Tools struct {
	Now    func() time.Time
	Sleep  func(context.Context, time.Duration) error
	Getenv func(string) string
}

// NewCommand returns gocache with its age, pack, unpack and wait
// subcommands; load reads their settings.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "gocache",
		Short: "Pack what a job used of Go's build and test cache, for main to publish",
		Long: "gocache carries Go's build and test cache from a pull request's run to main. A\n" +
			"pull request's cache is its own: main cannot restore it. So each job that builds\n" +
			"and tests on the cache restored from main ages every entry after the restore,\n" +
			"packs the entries it used or wrote into an artifact at its end, and the push to\n" +
			"main unpacks the landed run's artifacts on each system and saves them as main's\n" +
			"cache. Go marks an entry used only when its time is more than an hour old, which\n" +
			"age makes every entry's. A pull request's jobs restore the cache of the commit\n" +
			"their checkout merges into, which wait waits for while its publish runs.",
		Example: "  # After restoring main's cache\n" +
			"  echo \"INFRAWEAVE_LAB_GOCACHE_SINCE=$(infraweave-lab gocache age --directory \"$(go env GOCACHE)\")\" >> \"$GITHUB_ENV\"\n" +
			"  # At the job's end\n" +
			"  infraweave-lab gocache pack --directory \"$(go env GOCACHE)\" -o go-cache.tar.zst",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newAge(load, t.Now), newPack(load), newUnpack(load, t.Now), newWait(load, t))
	return cmd
}

// commitHash is a full commit hash, as the go-cache action's key ends.
var commitHash = regexp.MustCompile(`^[0-9a-f]{40}$`)

func newWait(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	wait := &cobra.Command{
		Use:   "wait --commit <merge base> --systems <JSON list>",
		Short: "Wait, within a bound, for main's publish run of a commit to save its go caches",
		Long: "wait waits for the publish run, " + PublishWorkflow + " on the push of --commit to main, to\n" +
			"end its go cache job of each of --systems, so the jobs that restore afterwards\n" +
			"restore that commit's own cache. It reads the run and its jobs every\n" +
			PollInterval.String() + " and stops " + PublishBound.String() + " after the run started. It does not wait when\n" +
			"no publish run of the commit exists or is queued, when the run's cache jobs\n" +
			"were skipped because the landed run packed no cache, when the run ended\n" +
			"without them, or when the bound has passed. It prints one Markdown line\n" +
			"saying which, and how long it waited, for the job summary, and a line to\n" +
			"standard error each time what the run shows changes. A read of GitHub that\n" +
			"fails ends the wait with a warning and exit 0: the jobs then restore the\n" +
			"newest older cache, as they would with no publish run. It reads GH_TOKEN, a\n" +
			"token with actions: read, GH_REPO, owner/name, and GITHUB_API_URL, which\n" +
			"defaults to api.github.com.",
		Example: "  infraweave-lab gocache wait --commit \"$MERGE_BASE\" --systems '[\"ubuntu-latest\",\"windows-latest\"]'",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if !commitHash.MatchString(s.Commit) {
				return fmt.Errorf("%w: --commit %q is not a full commit hash", ErrSettings, s.Commit)
			}
			var systems []string
			if err := json.Unmarshal([]byte(s.Systems), &systems); err != nil || len(systems) == 0 || slices.Contains(systems, "") {
				return fmt.Errorf("%w: --systems %q is not a JSON list of runner systems", ErrSettings, s.Systems)
			}
			token := t.Getenv("GH_TOKEN")
			if token == "" {
				return fmt.Errorf("%w: GH_TOKEN is unset; wait reads the publish run with it", ErrSettings)
			}
			a, err := NewActions(token, t.Getenv("GH_REPO"), t.Getenv("GITHUB_API_URL"))
			if err != nil {
				return err
			}
			w := Waiter{Actions: a, Now: t.Now, Sleep: t.Sleep, Progress: cmd.ErrOrStderr()}
			r, err := w.Wait(cmd.Context(), s.Commit, systems)
			switch {
			case err != nil && cmd.Context().Err() != nil:
				return err
			case err != nil:
				_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "::warning title=gocache wait::%v\n", err)
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Go cache wait: the publish run of %s could not be read, so the jobs restore as without one: %v.\n", s.Commit, err)
				return err //nolint:wrapcheck // a write to standard output
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), r)
			return err //nolint:wrapcheck // a write to standard output
		},
	}
	wait.Flags().String("commit", "", "Main commit whose publish run to wait for.\n"+
		"Values: a full 40-character commit hash.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; the gate's test selection job passes the commit its checkout merges into.")
	wait.Flags().String("systems", "", "Runner systems whose go cache to wait for.\n"+
		"Values: a JSON list of runner labels, as the test selection's unit-systems output prints it.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; the systems the unit jobs run on.")
	return wait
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

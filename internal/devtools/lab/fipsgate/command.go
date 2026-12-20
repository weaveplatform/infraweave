package fipsgate

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/revision"
)

// Settings are the fips-gate commands' settings, the fips-gate section of
// infraweave-lab's configuration.
type Settings struct {
	// Directory is where record writes a shard's receipt, and where check
	// finds every receipt below.
	Directory string `mapstructure:"directory"`
	// Shard, Status and Started are record's shard, its job step's
	// outcome and the file holding its start time.
	Shard   string `mapstructure:"shard"`
	Status  string `mapstructure:"status"`
	Started string `mapstructure:"started"`
	// Matrix is check's FIPS matrix as JSON; Unit and Everything are the
	// test selection's selection of unit packages and of everything.
	Matrix     string `mapstructure:"matrix"`
	Unit       bool   `mapstructure:"unit"`
	Everything bool   `mapstructure:"everything"`
}

// Tools are what the commands read beyond their settings.
type Tools struct {
	// Getenv reads the run's identity and, for check, FIPS_CHILDREN.
	Getenv func(string) string
	// Git runs git in the checkout and returns its standard output.
	Git func(ctx context.Context, args ...string) (string, error)
	// Root returns the checkout's root, below which record reads the
	// shard's reports.
	Root func() (string, error)
	// Now is the time record measures a shard's seconds to.
	Now func() time.Time
}

// File names in a receipt directory.
const (
	ReceiptFile = "result.json"
	SummaryFile = "summary.json"
)

// NewCommand returns fips-gate and its record and check subcommands; load
// reads their settings.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "fips-gate",
		Short: "Record each certified FIPS shard's execution and require every selected shard to pass",
		Long: "fips-gate is the fips-only check. Each FIPS job records its shard's receipt\n" +
			"with record: its outcome, the source and run it tested, its seconds and, for a\n" +
			"passing shard, its gherkin feature scenario census or the application's crypto\n" +
			"mode. check reads every receipt the run's attempts uploaded and fails unless\n" +
			"every shard the test selection selects passed on the tested source.",
		Example: "  infraweave-lab fips-gate record --shard core --status success \\\n" +
			"    --started \"$RUNNER_TEMP/fips-started\" --directory \"$RUNNER_TEMP/validation\"\n" +
			"  infraweave-lab fips-gate check --directory \"$RUNNER_TEMP/fips-results\" \\\n" +
			"    --matrix \"$FIPS_MATRIX\" --unit=true --everything=false",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newRecord(load, t), newCheck(load, t))
	return cmd
}

func newRecord(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "record",
		Short: "Write a FIPS shard's receipt and the revision it tested",
		Long: "record writes result.json, the shard's receipt, and revision.json, the source it\n" +
			"tested, into --directory. The source is PR_HEAD, PR_BASE, GITHUB_RUN_ID,\n" +
			"GITHUB_RUN_ATTEMPT and the checkout's commit and tree. A shard whose step\n" +
			"succeeded must prove it: a parallel job partition by a cucumber report under\n" +
			"cover/accept with at least one gherkin feature scenario and step and every step\n" +
			"passed, go-acceptance-packages by the certified crypto mode under\n" +
			"cover/go-acceptance-packages. The receipt holds counts, never a\n" +
			"gherkin feature scenario's name or text.",
		Example: "  infraweave-lab fips-gate record --shard go-acceptance-packages --status \"$SUITE_STATUS\" \\\n" +
			"    --started \"$RUNNER_TEMP/fips-started\" --directory \"$RUNNER_TEMP/validation\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			return record(cmd.Context(), s, t)
		},
	}
	directory(cmd, "Directory to write result.json and revision.json into.\n"+
		"Values: a directory; record creates it.\n"+
		"Default: none; it is required.\n"+
		"When: always; upload result.json for check.")
	cmd.Flags().String("shard", "", "Shard the job ran.\n"+
		"Values: unit, go-acceptance-packages, or a parallel job partition of the FIPS\n"+
		"matrix.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	cmd.Flags().String("status", "", "Outcome of the job's acceptance run step.\n"+
		"Values: success, failure, cancelled or skipped, as steps.<id>.outcome gives it.\n"+
		"Default: none; it is required.\n"+
		"When: always; record runs even after the acceptance run failed.")
	cmd.Flags().String("started", "", "File holding the Unix time the shard began, in seconds.\n"+
		"Values: a file date +%s wrote.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	return cmd
}

func newCheck(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Fail unless every FIPS shard the test selection selects passed on the tested source",
		Long: "check reads every result.json below --directory and the FIPS jobs' results from\n" +
			"FIPS_CHILDREN, the needs context as JSON. It fails unless fips-unit and\n" +
			"fips-tests succeeded when selected and were skipped otherwise, and every shard\n" +
			"of --matrix, with unit when --unit, has a receipt of this run on its tested\n" +
			"source whose latest attempt passed with its proof. It refuses a matrix that\n" +
			"lists a shard twice or outside its budget, and duplicate, foreign or future\n" +
			"receipts. It writes summary.json into --directory and prints each shard's\n" +
			"seconds and attempt.",
		Example: "  infraweave-lab fips-gate check --directory \"$RUNNER_TEMP/fips-results\" \\\n" +
			"    --matrix \"$FIPS_MATRIX\" --unit=\"$FIPS_UNIT\" --everything=\"$EVERYTHING\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			summary, err := check(cmd.Context(), s, t)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(summary.Shards) == 0 {
				_, err = fmt.Fprintln(out, "Certified FIPS: the test selection selects no FIPS shard")
				return err //nolint:wrapcheck // a write to standard output
			}
			if _, err := fmt.Fprintf(out, "Certified FIPS passed all %d required shards\n", len(summary.Shards)); err != nil {
				return err //nolint:wrapcheck // a write to standard output
			}
			for _, r := range summary.Shards {
				if _, err := fmt.Fprintf(out, "%s: %ds; attempt %d\n", r.Shard, r.Seconds, r.Attempt); err != nil {
					return err //nolint:wrapcheck // a write to standard output
				}
			}
			return nil
		},
	}
	directory(cmd, "Directory holding the receipts of every attempt, at any depth.\n"+
		"Values: a directory; check writes summary.json into it.\n"+
		"Default: none; it is required.\n"+
		"When: always: where the fips-result-* artifacts were downloaded.")
	cmd.Flags().String("matrix", "", "FIPS matrix the test selection selected.\n"+
		"Values: the JSON infraweave-lab matrix parallel-job-partitions --fips prints.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	cmd.Flags().Bool("unit", true, "Whether the test selection selected unit packages, so fips-unit ran.\n"+
		"Values: true or false; give it as --unit=<value>.\n"+
		"Default: true.\n"+
		"When: on a pull request whose test selection selects no unit package.")
	cmd.Flags().Bool("everything", true, "Whether the test selection selected everything, which needs unit and\n"+
		"go-acceptance-packages.\n"+
		"Values: true or false; give it as --everything=<value>.\n"+
		"Default: true.\n"+
		"When: on a pull request whose test selection selects less than everything.")
	return cmd
}

func directory(cmd *cobra.Command, usage string) {
	cmd.Flags().String("directory", "", usage)
}

// git runs t's git with ctx.
func (t Tools) git(ctx context.Context) func(args ...string) (string, error) {
	return func(args ...string) (string, error) { return t.Git(ctx, args...) }
}

func record(ctx context.Context, s Settings, t Tools) error {
	if s.Directory == "" || s.Shard == "" || s.Status == "" || s.Started == "" {
		return fmt.Errorf("%w: --directory, --shard, --status and --started are required", ErrGate)
	}
	root, err := t.Root()
	if err != nil {
		return err
	}
	src, err := revision.Identity(t.Getenv, t.git(ctx))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrGate, err)
	}
	if err := revision.Write(s.Directory, src); err != nil {
		return fmt.Errorf("%w: %w", ErrGate, err)
	}
	r, err := Record(s.Shard, s.Status, s.Started, root, src, t.Now())
	if err != nil {
		return err
	}
	return write(filepath.Join(s.Directory, ReceiptFile), r)
}

func check(ctx context.Context, s Settings, t Tools) (Summary, error) {
	if s.Directory == "" || s.Matrix == "" {
		return Summary{}, fmt.Errorf("%w: --directory and --matrix are required", ErrGate)
	}
	var m Matrix
	if err := json.Unmarshal([]byte(s.Matrix), &m); err != nil {
		return Summary{}, fmt.Errorf("%w: --matrix: %w", ErrGate, err)
	}
	var needs map[string]struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal([]byte(t.Getenv("FIPS_CHILDREN")), &needs); err != nil {
		return Summary{}, fmt.Errorf("%w: FIPS_CHILDREN: %w", ErrGate, err)
	}
	children := make(map[string]string, len(needs))
	for name, job := range needs {
		children[name] = job.Result
	}
	var receipts []Receipt
	err := filepath.WalkDir(s.Directory, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != ReceiptFile {
			return err
		}
		raw, err := os.ReadFile(path) //nolint:gosec // a receipt the run's jobs uploaded
		if err != nil {
			return err //nolint:wrapcheck // wrapped below
		}
		r, err := DecodeReceipt(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		receipts = append(receipts, r)
		return nil
	})
	if err != nil {
		return Summary{}, fmt.Errorf("%w: %w", ErrGate, err)
	}
	src, err := revision.Identity(t.Getenv, t.git(ctx))
	if err != nil {
		return Summary{}, fmt.Errorf("%w: %w", ErrGate, err)
	}
	summary, err := Validate(m, receipts, children, src, s.Unit, s.Everything)
	if err != nil {
		return Summary{}, err
	}
	return summary, write(filepath.Join(s.Directory, SummaryFile), summary)
}

func write(path string, value any) error {
	raw, err := marshal(value)
	if err != nil {
		return err
	}
	if err := evidence.WritePrivate(path, raw); err != nil {
		return fmt.Errorf("%w: %w", ErrGate, err)
	}
	return nil
}

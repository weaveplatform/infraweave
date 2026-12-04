package fipsgate

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
)

type recordOptions struct {
	directory, started, shard, status string
}

// NewCommand builds the FIPS receipt recorder and verifier.
func NewCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "fips-only",
		Short:   "Record or verify the certified FIPS jobs",
		Long:    "fips-only records which Go test shards ran on the exact checked-out tree and verifies all selected shards.",
		Example: "  infraweave-lab fips-only record --shard unit --status success --started started.txt --directory validation",
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	opts := recordOptions{}
	record := &cobra.Command{
		Use:     "record",
		Short:   "Write the receipt and checked-out revision for one shard",
		Long:    "record reads nonempty passing scenario counts or the native application crypto mode before writing a successful receipt.",
		Example: "  infraweave-lab fips-only record --shard native --status success --started started.txt --directory validation",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			src, err := identity(cmd.Context())
			if err != nil {
				return err
			}
			return opts.record(src)
		},
	}
	record.Flags().StringVar(&opts.directory, "directory", "", "Where to write the revision and receipt.\nValues: directory path.\nDefault: none.\nWhen: after a test shard ends.")
	record.Flags().
		StringVar(&opts.started, "started", "", "Read the shard's start time.\nValues: path to a file containing Unix seconds.\nDefault: none.\nWhen: to measure execution time.")
	record.Flags().StringVar(&opts.shard, "shard", "", "Name the shard.\nValues: unit, native or a partition name.\nDefault: none.\nWhen: when recording a shard.")
	record.Flags().
		StringVar(&opts.status, "status", "", "Record the test step's outcome.\nValues: success, failure, cancelled or skipped.\nDefault: none.\nWhen: after a test shard ends.")
	for _, flag := range []string{"directory", "started", "shard", "status"} {
		_ = record.MarkFlagRequired(flag)
	}
	var directory, rawMatrix string
	var unit, everything bool
	check := &cobra.Command{
		Use:     "check",
		Short:   "Require one successful receipt per selected shard",
		Long:    "check verifies child job outcomes and receipts from the same source tree and workflow run. The latest attempt of each shard wins.",
		Example: "  infraweave-lab fips-only check --directory validation --matrix '{\"include\":[]}' --unit=false --everything=false",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			src, err := identity(cmd.Context())
			if err != nil {
				return err
			}
			return checkReceipts(cmd, directory, rawMatrix, src, unit, everything)
		},
	}
	check.Flags().StringVar(&directory, "directory", "", "Read the downloaded receipts.\nValues: directory path.\nDefault: none.\nWhen: after the child jobs finish.")
	check.Flags().
		StringVar(&rawMatrix, "matrix", "", "Declare the suite shards the plan selected.\nValues: JSON object with an include array.\nDefault: none.\nWhen: when verifying the FIPS jobs.")
	check.Flags().BoolVar(&unit, "unit", true, "Require the FIPS unit job.\nValues: true or false.\nWhen: pass false if the plan skipped unit.")
	check.Flags().BoolVar(&everything, "everything", true, "Require unit and native as part of a full FIPS run.\nValues: true or false.\nWhen: use true for a full FIPS run.")
	_ = check.MarkFlagRequired("directory")
	_ = check.MarkFlagRequired("matrix")
	cmd.AddCommand(record, check)
	return cmd
}

func identity(ctx context.Context) (source, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	head, run := os.Getenv("PR_HEAD"), os.Getenv("GITHUB_RUN_ID")
	attempt, err := strconv.Atoi(os.Getenv("GITHUB_RUN_ATTEMPT"))
	if head == "" || run == "" || err != nil || attempt < 1 {
		return source{}, fmt.Errorf("%w: missing source head, run or attempt", errReceipt)
	}
	checkout, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	if err != nil {
		return source{}, fmt.Errorf("resolve FIPS checkout: %w", err)
	}
	tree, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD^{tree}").Output()
	if err != nil {
		return source{}, fmt.Errorf("resolve FIPS tree: %w", err)
	}
	return source{
		Head: head, Base: os.Getenv("PR_BASE"), Checkout: strings.TrimSpace(string(checkout)),
		Tree: strings.TrimSpace(string(tree)), Run: run, Attempt: attempt,
	}, nil
}

func (o recordOptions) record(src source) error {
	if err := os.MkdirAll(o.directory, 0o700); err != nil {
		return fmt.Errorf("prepare FIPS receipt directory: %w", err)
	}
	if err := journal.WriteJSON(filepath.Join(o.directory, "revision.json"), src); err != nil {
		return fmt.Errorf("record FIPS revision: %w", err)
	}
	started, err := os.ReadFile(o.started) //nolint:gosec // the runner's start time file
	if err != nil {
		return fmt.Errorf("read FIPS start time: %w", err)
	}
	start, err := strconv.ParseInt(strings.TrimSpace(string(started)), 10, 64)
	if err != nil || start < 0 {
		return fmt.Errorf("%w: invalid shard start time", errReceipt)
	}
	seconds := max(0, time.Now().Unix()-start)
	r := receipt{source: src, Schema: 1, Shard: o.shard, Status: o.status, Seconds: &seconds}
	if r.Status == "success" {
		if err := collectProof(&r); err != nil {
			return err
		}
	}
	if err := journal.WriteJSON(filepath.Join(o.directory, "result.json"), r); err != nil {
		return fmt.Errorf("write FIPS receipt: %w", err)
	}
	return nil
}

func collectProof(r *receipt) error {
	switch r.Shard {
	case "unit":
	case "native":
		mode, err := nativeMode()
		if err != nil {
			return err
		}
		r.CryptoMode = mode
	default:
		c, err := scenario.ReadCensus("cover/accept/cucumber.json")
		if err != nil {
			return fmt.Errorf("read FIPS scenario evidence: %w", err)
		}
		if err := c.Check(scenario.Invocation{}); err != nil {
			return fmt.Errorf("verify FIPS scenario evidence: %w", err)
		}
		r.Scenarios, r.Steps = c.Scenarios, c.Steps
	}
	return r.proof()
}

func nativeMode() (string, error) {
	mode, err := os.ReadFile("cover/native/runtime-crypto-mode.txt")
	if err == nil {
		return strings.TrimSpace(string(mode)), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read native application crypto proof: %w", err)
	}
	// Cached test output still contains the version the test ran and
	// compared with its own crypto runtime.
	log, err := os.Open("cover/native/fips-output.jsonl")
	if err != nil {
		return "", fmt.Errorf("read cached native application crypto proof: %w", err)
	}
	defer log.Close()
	scan := bufio.NewScanner(log)
	scan.Buffer(make([]byte, 4096), 1<<20)
	for scan.Scan() {
		var report struct {
			Test   string `json:"Test"`   //nolint:tagliatelle // go test's event fields
			Output string `json:"Output"` //nolint:tagliatelle // go test's event fields
		}
		if json.Unmarshal(scan.Bytes(), &report) != nil || report.Test != "TestAccRuntimeCryptoMode" {
			continue
		}
		if _, value, ok := strings.Cut(report.Output, ": "+cryptoModePrefix); ok {
			return cryptoModePrefix + strings.TrimSpace(value), nil
		}
	}
	if err := scan.Err(); err != nil {
		return "", fmt.Errorf("read cached native output: %w", err)
	}
	return "", fmt.Errorf("%w: no native application crypto proof in the test output", errReceipt)
}

func checkReceipts(cmd *cobra.Command, directory, rawMatrix string, src source, unit, everything bool) error {
	var jobs matrix
	if err := json.Unmarshal([]byte(rawMatrix), &jobs); err != nil {
		return fmt.Errorf("decode FIPS matrix: %w", err)
	}
	var children map[string]child
	if err := json.Unmarshal([]byte(os.Getenv("FIPS_CHILDREN")), &children); err != nil {
		return fmt.Errorf("decode FIPS child outcomes: %w", err)
	}
	results, err := readReceipts(directory)
	if err != nil {
		return err
	}
	value, err := validate(jobs, results, children, src, unit, everything)
	if err != nil {
		return err
	}
	if err := journal.WriteJSON(filepath.Join(directory, "summary.json"), value); err != nil {
		return fmt.Errorf("write FIPS summary: %w", err)
	}
	if len(value.Shards) == 0 {
		_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Certified FIPS: the plan selects no FIPS shard")
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Certified FIPS passed all %d required shards\n", len(value.Shards))
	for _, r := range value.Shards {
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s: %ds; attempt %d\n", r.Shard, *r.Seconds, r.Attempt)
	}
	return nil
}

func readReceipts(directory string) ([]receipt, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, fmt.Errorf("open FIPS receipt directory: %w", err)
	}
	defer root.Close()
	var results []receipt
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Name() != "result.json" {
			return err
		}
		raw, err := root.ReadFile(filepath.FromSlash(path))
		if err != nil {
			return fmt.Errorf("open receipt %s: %w", path, err)
		}
		var r receipt
		if err := json.Unmarshal(raw, &r); err != nil {
			return fmt.Errorf("decode receipt %s: %w", path, err)
		}
		results = append(results, r)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read FIPS receipts: %w", err)
	}
	return results, nil
}

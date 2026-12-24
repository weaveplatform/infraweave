package identifiers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// Variable is the environment variable that holds the job's cloud
// configuration: every role, key, service account, identifier and inputs
// file that names an account, one after another.
const Variable = "CLOUD_IDENTIFIERS"

var (
	// ErrIdentifiers fails a command that could not do its work.
	ErrIdentifiers = errors.New("identifiers")
	// ErrFound fails a check that found an identifier in a file.
	ErrFound = errors.New("a file to upload holds a cloud account's identifier")
)

// Settings are the identifiers commands' settings, the identifiers section
// of infraweave-lab's configuration.
type Settings struct {
	// File keeps the job's identifiers between mask and check.
	File string `mapstructure:"file"`
}

// form is one text to mask and the expression check finds it by.
type form struct {
	mask []string
	find *regexp.Regexp
}

// forms are how the identifier appears in a job of repository.
func forms(id evidence.Identifier, repository string) []form {
	if id.Key == "project_id" && strings.Contains(strings.ToLower(repository), id.Value) {
		word := func(f string) form {
			return form{[]string{f}, regexp.MustCompile(`\b` + regexp.QuoteMeta(f) + `\b`)}
		}
		return []form{word("projects/" + id.Value), word(id.Value + ".iam.gserviceaccount.com")}
	}
	mask := []string{id.Value}
	if groups := strings.Split(id.Value, "-"); strings.HasSuffix(id.Key, "_id") && len(groups) == 5 && len(id.Value) == 36 {
		// A mask is an exact text, so each beginning a tool cuts a GUID to
		// is one of its own.
		for n := 4; n > 0; n-- {
			mask = append(mask, strings.Join(groups[:n], "-"))
		}
		for _, m := range slices.Clone(mask) {
			mask = append(mask, strings.ToLower(m), strings.ToUpper(m))
		}
		slices.Sort(mask)
		mask = slices.Compact(mask)
	}
	return []form{{mask, evidence.Truncated(id.Value)}}
}

// Mask registers the identifiers text names with the runner on out and
// writes them to file.
func Mask(out io.Writer, file, text, repository string) error {
	ids := evidence.IdentifiersIn(text)
	if len(ids) == 0 {
		return fmt.Errorf("%w: %s names no cloud account, so nothing would be masked", ErrIdentifiers, Variable)
	}
	raw, err := json.Marshal(stored{Repository: repository, Identifiers: ids})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrIdentifiers, err)
	}
	for _, id := range ids {
		for _, f := range forms(id, repository) {
			for _, m := range f.mask {
				if _, err := fmt.Fprintf(out, "::add-mask::%s\n", m); err != nil {
					return fmt.Errorf("%w: mask: %w", ErrIdentifiers, err)
				}
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrIdentifiers, err)
	}
	if err := evidence.WritePrivate(file, raw); err != nil {
		return fmt.Errorf("%w: %w", ErrIdentifiers, err)
	}
	return nil
}

// stored is the file mask writes and check reads.
type stored struct {
	Repository  string                `json:"repository"`
	Identifiers []evidence.Identifier `json:"identifiers"`
}

// Check searches every file the patterns name, and the files' own names, for
// the identifiers file holds. A pattern that matches nothing is no failure,
// as an upload's is none: a run that failed early wrote less. It returns how
// many files it read, and ErrFound naming each file and kind it found.
func Check(file string, patterns []string) (int, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // the file mask wrote
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrIdentifiers, err)
	}
	var s stored
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, fmt.Errorf("%w: %s: %w", ErrIdentifiers, file, err)
	}
	if len(s.Identifiers) == 0 {
		return 0, fmt.Errorf("%w: %s holds no identifier to search for", ErrIdentifiers, file)
	}
	redactor := &evidence.Redactor{}
	type search struct {
		key string
		re  *regexp.Regexp
	}
	var searches []search
	for _, id := range s.Identifiers {
		for _, f := range forms(id, s.Repository) {
			searches = append(searches, search{id.Key, f.find})
			redactor.Pattern(f.find, "["+id.Key+"]")
		}
	}
	files, err := filesOf(patterns)
	if err != nil {
		return 0, err
	}
	var found []string
	for _, path := range files {
		text, err := os.ReadFile(path) //nolint:gosec // a file the job uploads
		if err != nil {
			return 0, fmt.Errorf("%w: %w", ErrIdentifiers, err)
		}
		for _, q := range searches {
			if q.re.MatchString(path) {
				found = append(found, redactor.Redact(path)+": its name holds "+q.key)
			}
			if at := q.re.FindIndex(text); at != nil {
				line := 1 + strings.Count(string(text[:at[0]]), "\n")
				found = append(found, fmt.Sprintf("%s:%d holds %s", redactor.Redact(path), line, q.key))
			}
		}
	}
	if len(found) > 0 {
		return len(files), fmt.Errorf("%w:\n%s", ErrFound, strings.Join(found, "\n"))
	}
	return len(files), nil
}

// filesOf are the files the patterns name, those below a directory
// included, each once.
func filesOf(patterns []string) ([]string, error) {
	var files []string
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrIdentifiers, pattern, err)
		}
		for _, match := range matches {
			err := filepath.WalkDir(match, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !d.IsDir() {
					files = append(files, path)
				}
				return nil
			})
			if err != nil {
				return nil, fmt.Errorf("%w: %w", ErrIdentifiers, err)
			}
		}
	}
	slices.Sort(files)
	return slices.Compact(files), nil
}

// NewCommand returns identifiers and its mask and check subcommands; load
// reads their settings and getenv the job's environment.
func NewCommand(load func(*cobra.Command) (Settings, error), getenv func(string) string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "identifiers",
		Short: "Keep cloud account identifiers out of a job's log and artifacts",
		Long: "identifiers keeps the account, tenant, subscription and project identifiers of a\n" +
			"job's clouds out of its public log and artifacts. mask registers them as GitHub\n" +
			"log masks before a step uses them; check searches the files about to be uploaded\n" +
			"and fails when one holds an identifier, whole or truncated.",
		Example: "  infraweave-lab identifiers mask --file \"$RUNNER_TEMP/identifiers/cloud.json\"\n" +
			"  infraweave-lab identifiers check --file \"$RUNNER_TEMP/identifiers/cloud.json\" \"$RUNNER_TEMP/run/evidence\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	file := func(cmd *cobra.Command) (string, error) {
		s, err := load(cmd)
		if err != nil {
			return "", err
		}
		if s.File == "" {
			return "", fmt.Errorf("%w: --file is required", ErrIdentifiers)
		}
		return s.File, nil
	}
	mask := &cobra.Command{
		Use:   "mask",
		Short: "Register the job's cloud identifiers as GitHub log masks",
		Long: "mask reads CLOUD_IDENTIFIERS, the job's cloud configuration one value after\n" +
			"another, takes from it every account, tenant, subscription and project it names,\n" +
			"prints one ::add-mask:: workflow command for each, which the runner consumes, and\n" +
			"writes them to --file for check. A project ID that is part of GITHUB_REPOSITORY\n" +
			"is masked as a resource path and a service account's domain alone. It fails when\n" +
			"CLOUD_IDENTIFIERS names no account.",
		Example: "  CLOUD_IDENTIFIERS=\"$SECRETS\" infraweave-lab identifiers mask --file \"$RUNNER_TEMP/identifiers/cloud.json\"",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			path, err := file(cmd)
			if err != nil {
				return err
			}
			return Mask(cmd.OutOrStdout(), path, getenv(Variable), getenv("GITHUB_REPOSITORY"))
		},
	}
	mask.Flags().String("file", "", "File to keep the identifiers in, readable by its owner alone.\n"+
		"Values: a path; mask creates its directory.\n"+
		"Default: none; it is required.\n"+
		"When: always; give check the same file.")
	check := &cobra.Command{
		Use:   "check <path>...",
		Short: "Fail when a file about to be uploaded holds a cloud identifier",
		Long: "check searches every file its arguments name for each identifier of --file, whole\n" +
			"or truncated, and fails naming the file, the line and the identifier's kind, never\n" +
			"its value. An argument is a file, a directory or a pattern with *, as an upload's\n" +
			"path is; one that matches nothing is skipped, as the upload skips it. Run it\n" +
			"before the upload and make the upload depend on its success.",
		Example: "  infraweave-lab identifiers check --file \"$RUNNER_TEMP/identifiers/cloud.json\" \"$RUNNER_TEMP/run/evidence\"",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := file(cmd)
			if err != nil {
				return err
			}
			n, err := Check(path, args)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "searched %d files and found no cloud identifier\n", n); err != nil {
				return fmt.Errorf("%w: %w", ErrIdentifiers, err)
			}
			return nil
		},
	}
	check.Flags().String("file", "", "File that holds the identifiers to search for.\n"+
		"Values: the path mask wrote.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	cmd.AddCommand(mask, check)
	return cmd
}

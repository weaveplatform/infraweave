package identifiers_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/identifiers"
)

const (
	account      = "123456789012"
	subscription = "2222aaaa-3333-4444-5555-666677778888"
	project      = "lab-project"
	configured   = "arn:aws:iam::" + account + ":role/ci\n" + subscription + "\nci@" + project + ".iam.gserviceaccount.com\n"
)

var errSettings = errors.New("a key that names no setting")

// runCommand runs identifiers with args in a job of repository whose cloud
// configuration is text.
func runCommand(text, repository string, args ...string) (string, error) {
	load := func(cmd *cobra.Command) (identifiers.Settings, error) {
		file := cmd.Flags().Lookup("file").Value.String()
		if file == "unloadable" {
			return identifiers.Settings{}, errSettings
		}
		return identifiers.Settings{File: file}, nil
	}
	cmd := identifiers.NewCommand(load, func(k string) string {
		return map[string]string{identifiers.Variable: text, "GITHUB_REPOSITORY": repository}[k]
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func masked(t *testing.T, text, repository string) (file string, masks []string) {
	t.Helper()
	file = filepath.Join(t.TempDir(), "private", "cloud.json")
	out, err := runCommand(text, repository, "mask", "--file", file)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(out) {
		mask, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "::add-mask::")
		if !ok || mask == "" {
			t.Fatalf("mask printed %q, which the runner would show", line)
		}
		masks = append(masks, mask)
	}
	return file, masks
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUnitMaskRegistersEveryIdentifierAndKeepsThemPrivate(t *testing.T) {
	file, masks := masked(t, configured, "owner/repository")
	for _, want := range []string{
		account, project, subscription, strings.ToUpper(subscription),
		"2222aaaa-3333-4444-5555", "2222aaaa-3333-4444", "2222aaaa-3333", "2222aaaa",
	} {
		if !slices.Contains(masks, want) {
			t.Errorf("the masks %q lack %s", masks, want)
		}
	}
	info, err := os.Stat(file)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("the file: %v, %v", info, err)
	}
}

// Masking a word of the repository's name would blank that name in every
// line of the log.
func TestUnitAProjectOfTheRepositorysNameIsMaskedOnlyAsAProject(t *testing.T) {
	file, masks := masked(t, "ci@"+project+".iam.gserviceaccount.com", "owner/"+project)
	if want := []string{"projects/" + project, project + ".iam.gserviceaccount.com"}; !slices.Equal(masks, want) {
		t.Errorf("the masks are %q, want %q", masks, want)
	}
	dir := t.TempDir()
	write(t, dir, "a.log", "service "+project+" started")
	if _, err := runCommand("", "", "check", "--file", file, dir); err != nil {
		t.Errorf("the repository's name: %v", err)
	}
	write(t, dir, "b.log", "projects/"+project+"/locations")
	if _, err := runCommand("", "", "check", "--file", file, dir); !errors.Is(err, identifiers.ErrFound) {
		t.Errorf("a project's path: %v", err)
	}
}

func TestUnitCheckFindsAnIdentifierWholeOrTruncatedWithoutPrintingIt(t *testing.T) {
	file, _ := masked(t, configured, "owner/repository")
	for name, tc := range map[string]struct{ path, text, want string }{
		"an account in a host name": {"evidence/job.log", "one\ntwo bucket-" + account + "-eu.s3.amazonaws.com", "job.log:2 holds account_id"},
		"a truncated subscription":  {"evidence/terraform.log", "[id=/subscriptions/2222aaaa-3333-4444-5555-...]", "terraform.log:1 holds tenant_or_subscription_id"},
		"a truncated account":       {"evidence/x.json", `"arn:aws:iam::12345..."`, "x.json:1 holds account_id"},
		"a file's name":             {"evidence/" + account + ".json", "{}", "[account_id].json: its name holds account_id"},
		"a file a pattern names":    {"profiles/a/result.json", project, "result.json:1 holds project_id"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, tc.path, tc.text)
			out, err := runCommand("", "", "check", "--file", file, filepath.Join(dir, "evidence"), filepath.Join(dir, "profiles", "*", "result.json"))
			if !errors.Is(err, identifiers.ErrFound) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("check = %v, want %q", err, tc.want)
			}
			for _, value := range []string{account, project, "2222aaaa", "12345"} {
				if strings.Contains(out+strings.ReplaceAll(err.Error(), dir, ""), value) {
					t.Errorf("check printed %s: %v", value, err)
				}
			}
		})
	}
}

func TestUnitCheckPassesFilesThatNameNoAccount(t *testing.T) {
	file, _ := masked(t, configured, "owner/repository")
	dir := t.TempDir()
	write(t, dir, "evidence/a.log", "arn:aws:iam::[account_id]:role/ci at 2026-12-24T00:00:00Z")
	write(t, dir, "evidence/b/c.json", `{"port": 1234}`)
	out, err := runCommand("", "", "check", "--file", file, dir, filepath.Join(dir, "evidence"), filepath.Join(dir, "absent"))
	if err != nil || !strings.Contains(out, "searched 2 files") {
		t.Errorf("check = %q, %v", out, err)
	}
}

func TestUnitTheCommandsRefuseWhatWouldProtectNothing(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "empty.json", "{}")
	write(t, dir, "malformed.json", "{")
	file := filepath.Join(dir, "cloud.json")
	for name, args := range map[string][]string{
		"mask without a file":           {"mask"},
		"mask of no identifier":         {"mask", "--file", file},
		"check without a file":          {"check", dir},
		"check of an absent file":       {"check", "--file", file, dir},
		"check of a file without any":   {"check", "--file", filepath.Join(dir, "empty.json"), dir},
		"check of a malformed file":     {"check", "--file", filepath.Join(dir, "malformed.json"), dir},
		"check without anything to see": {"check", "--file", filepath.Join(dir, "empty.json")},
	} {
		if _, err := runCommand("eu-west-1", "", args...); err == nil {
			t.Errorf("%s passed", name)
		}
	}
	for _, command := range []string{"mask", "check"} {
		args := []string{command, "--file", "unloadable"}
		if command == "check" {
			args = append(args, dir)
		}
		if _, err := runCommand("", "", args...); !errors.Is(err, errSettings) {
			t.Errorf("%s with settings that do not load: %v", command, err)
		}
	}
	good, _ := masked(t, configured, "owner/repository")
	if _, err := runCommand("", "", "check", "--file", good, "["); !errors.Is(err, filepath.ErrBadPattern) {
		t.Errorf("a malformed pattern: %v", err)
	}
	if _, err := runCommand(configured, "", "mask", "--file", filepath.Join(good, "below")); !errors.Is(err, identifiers.ErrIdentifiers) {
		t.Errorf("a file below a file: %v", err)
	}
	if _, err := runCommand(configured, "", "mask", "--file", filepath.Dir(good)); err == nil {
		t.Error("a directory in the file's place passed")
	}
	if err := os.Symlink(filepath.Join(dir, "gone"), filepath.Join(dir, "dangling")); err == nil {
		if _, err := runCommand("", "", "check", "--file", good, dir); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("an unreadable file: %v", err)
		}
	}
}

func TestUnitIdentifiersAloneShowsItsHelp(t *testing.T) {
	if out, err := runCommand("", ""); err != nil || !strings.Contains(out, "mask") {
		t.Errorf("identifiers = %q, %v", out, err)
	}
}

type closedWriter struct{}

func (closedWriter) Write([]byte) (int, error) { return 0, os.ErrClosed }

func TestUnitMaskReportsAMaskItCouldNotRegister(t *testing.T) {
	if err := identifiers.Mask(closedWriter{}, filepath.Join(t.TempDir(), "f"), configured, ""); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Mask = %v", err)
	}
}

package fake_test

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

// googleAllowed are the places a Terraform root or worker module may still
// say google: the provider's own names, vendor-fixed strings, and prose that
// names a Google product. Identifier-shaped matches ignore case because
// Google's API enums are upper case (GOOGLE_SYMMETRIC_ENCRYPTION); the prose
// forms are case-sensitive so a lower-case word google never passes as prose.
var googleAllowed = []*regexp.Regexp{
	regexp.MustCompile(`(?i)provider "google`),
	regexp.MustCompile(`(?i)hashicorp/google`),
	regexp.MustCompile(`(?i)^\s*google(-beta)? = \{`),
	regexp.MustCompile(`(?i)google_[a-z0-9_]+`),
	regexp.MustCompile(`(?i)googleapis\.com`),
	regexp.MustCompile(`(?i)accounts\.google\.com`),
	regexp.MustCompile(`(?i)cloud\.google\.com`),
	// google.subject is the attribute-mapping key Workload Identity
	// Federation fixes.
	regexp.MustCompile(`google\.subject`),
	// platform-google.drawio is the diagram's file name, which its own ticket renames.
	regexp.MustCompile(`platform-google\.drawio`),
	regexp.MustCompile(`\bGoogle\b`),
}

var googleWord = regexp.MustCompile(`(?i)google`)

// terraformDirs are the trees the vocabulary applies to.
var terraformDirs = []string{"test/terraform/cloud", "deploy/terraform/modules/workers"}

func TestUnitTerraformRootsNameGoogleOnlyWhereTheProviderRequires(t *testing.T) {
	var offending []string
	for _, dir := range terraformDirs {
		err := repofiles.Walk(t, dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".terraform") {
					return fs.SkipDir
				}
				return nil
			}
			if !terraformText(d.Name()) {
				return nil
			}
			src, err := repofiles.Read(t, p)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(src), "\n") {
				if googleWord.MatchString(line) && !slices.ContainsFunc(googleAllowed, func(re *regexp.Regexp) bool { return re.MatchString(line) }) {
					offending = append(offending, p+":"+strconv.Itoa(i+1))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(offending) > 0 {
		t.Errorf("google appears where neither the provider nor a vendor string requires it; write gcp:\n%s", strings.Join(offending, "\n"))
	}
}

// terraformText reports whether a file is committed text; state and tfvars
// files are local and may hold anything.
func terraformText(name string) bool {
	switch path.Ext(name) {
	case ".tf", ".md", ".yaml", ".yml", ".json", ".tpl", ".sh":
		return !strings.HasPrefix(name, "terraform.tfstate")
	}
	return false
}

var providerCondition = regexp.MustCompile(`var\.cloud\.provider == "([^"]+)"`)

func TestUnitTheWorkerModulesAreNamedForTheCloudIDs(t *testing.T) {
	const dir = "deploy/terraform/modules/workers"
	entries, err := fs.ReadDir(repofiles.FS(t, dir), ".")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		names = append(names, e.Name())
		for _, file := range []string{"variables.tf", "cluster/variables.tf"} {
			src, err := repofiles.Read(t, path.Join(dir, e.Name(), file))
			if err != nil {
				t.Fatal(err)
			}
			m := providerCondition.FindStringSubmatch(string(src))
			if m == nil || m[1] != e.Name() {
				t.Errorf("%s/%s/%s validates cloud.provider as %v; want %q", dir, e.Name(), file, m, e.Name())
			}
			if !strings.Contains(string(src), "cloud.provider must be "+e.Name()+".") {
				t.Errorf("%s/%s/%s does not refuse another provider with %q", dir, e.Name(), file, "cloud.provider must be "+e.Name()+".")
			}
		}
	}
	if want := []string{"aws", "azure", "gcp"}; !slices.Equal(names, want) {
		t.Errorf("worker modules = %v, want exactly %v", names, want)
	}
}

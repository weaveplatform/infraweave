package fake_test

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// vendorForms are the places a Terraform root or worker module may spell
// the vendor's name instead of the cloud ID gcp: the provider's own names,
// vendor-fixed strings, and prose that names a Google Cloud product.
// Identifier-shaped forms ignore capitalisation, because the
// vendor's API enums, such as a key's purpose, are uppercase; the prose
// form matches only as written, so a lowercase word never passes as prose.
var vendorForms = []*regexp.Regexp{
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
	// platform-google.drawio is the diagram file a gcp root's ref: line names.
	regexp.MustCompile(`platform-google\.drawio`),
	regexp.MustCompile(`\bGoogle\b`),
}

var vendorWord = regexp.MustCompile(`(?i)google`)

// terraformDirs are the trees the vocabulary applies to.
var terraformDirs = []string{"test/terraform/cloud", "deploy/terraform/modules/workers"}

func TestUnitTerraformRootsSpellTheVendorNameOnlyWhereTheProviderRequires(t *testing.T) {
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
				if vendorWord.MatchString(line) && !slices.ContainsFunc(vendorForms, func(re *regexp.Regexp) bool { return re.MatchString(line) }) {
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
		t.Errorf("the vendor's name appears where neither the provider nor a vendor string requires it; write gcp:\n%s", strings.Join(offending, "\n"))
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

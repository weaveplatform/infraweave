package docscheck

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

// googleFile holds the kept google forms; a form that allows nothing is
// reported against it.
const googleFile = "internal/devtools/docscheck/vocabulary_google.go"

// googleRoots are the product and acceptance trees whose files are read line
// by line for the word google.
var googleRoots = []string{
	"api/src", "cmd", "internal", "pkg", "deploy/helm", "test/acceptance", "test/fixtures/federation",
}

// googleUnscanned are trees the word google may fill: the upstream policy
// catalogue and recorded vendor responses are third-party documents, an
// acceptance run writes its output under test/acceptance/out, and
// internal/devtools is tooling rather than product, where docscheck spells
// the banned forms to refuse them and infraweave-lab quotes Google's own
// strings.
var googleUnscanned = []string{
	"internal/policies/core/catalogue/upstream",
	"test/fixtures/captures",
	"test/acceptance/out",
	"internal/devtools",
}

// googleKeep is one form of the word google a product file may carry, and
// the google-cloud-id rule of the vocabulary admits it too. The forms are
// the vendors' own strings, Spacelift's sign-in enum values and the prose
// names of the product Google Cloud; everything else names the cloud gcp. A
// form with only set applies to the files it lists. A form that allows
// nothing is itself a finding, so the list only holds forms still in use.
type googleKeep struct {
	re   *regexp.Regexp
	only []string
}

var googleKeeps = []googleKeep{
	{re: regexp.MustCompile(`accounts\.google\.com|googleapis\.com|cloud\.google\.com|google\.golang\.org|github\.com/google/|` +
		`golang\.org/x/oauth2/google|github\.com/googleapis/|test/terraform/[\w/.-]*google`)},
	{re: regexp.MustCompile(`GOOGLE_APPLICATION_CREDENTIALS|GOOGLE_OAUTH|IdentityProviderGOOGLE|"GOOGLE"|(?:- |: )GOOGLE\b`)},
	{re: regexp.MustCompile(`google\.(?:subject|groups|protobuf)|\bgoogle\.[A-Z]\w*|Metadata-Flavor[^G\n]*Google|GoogleAccessID`)},
	{re: regexp.MustCompile(`Google (?:Cloud|service account|ID token|registry)|Google's|Google-managed`)},
	// The CEL variable and attribute prefix of a workload identity
	// provider's mapping are Google's own names.
	{
		re:   regexp.MustCompile("\"google\\.?\"|`google\\.?`"),
		only: []string{"internal/cloud/adapters/gcp/gcpfake/gcpfake.go", "internal/cloud/adapters/gcp/gcpfake/gcpfake_test.go"},
	},
	// The Terraform provider google, as a module repository's name and the
	// provider a module's identity takes from it, is HashiCorp's own name.
	{re: regexp.MustCompile(`terraform-google-[a-z-]+|Provider: "google"`), only: []string{
		"internal/registry/core/module/identity_test.go",
		"test/acceptance/features/registry/modules.feature",
	}},
	// The refusal of the name the served API no longer has.
	{re: regexp.MustCompile(`GOOGLE_SERVICE_ACCOUNT`), only: []string{
		"test/acceptance/features/workers/pool_identity.feature",
		"internal/workers/adapters/postgres/pool_identity_test.go",
	}},
}

var wordGoogleAnyCase = regexp.MustCompile(`(?i)google`)

// googleAllowed reports whether the google at line[s:e] of file p lies
// inside one of the checker's kept forms, and marks the form used. A
// checker that never ran the vocabulary check marks nothing.
func (c *checker) googleAllowed(p, line string, s, e int) bool {
	for i, k := range c.keeps {
		if k.only != nil && !slices.Contains(k.only, p) {
			continue
		}
		for _, m := range k.re.FindAllStringIndex(line, -1) {
			if m[0] <= s && e <= m[1] {
				if i < len(c.keepUsed) {
					c.keepUsed[i] = true
				}
				return true
			}
		}
	}
	return false
}

// googleIdentifiers reports each google of the product and acceptance
// files that is not a kept form. Generated files are not read: they carry
// Spacelift's enum names.
func (c *checker) googleIdentifiers(report func(p string, line int, rule, format string, args ...any)) error {
	for _, root := range googleRoots {
		err := fs.WalkDir(c.repo, root, func(p string, d fs.DirEntry, err error) error {
			switch {
			case err != nil && p == root && errors.Is(err, fs.ErrNotExist):
				return fs.SkipDir
			case err != nil:
				return fmt.Errorf("walk %s: %w", p, err)
			case d.IsDir():
				if p != root && slices.Contains(skipDirs, d.Name()) || slices.Contains(googleUnscanned, p) {
					return fs.SkipDir
				}
				return nil
			case strings.HasSuffix(p, ".gen.go"):
				return nil
			}
			b, err := fs.ReadFile(c.repo, p)
			if err != nil {
				return fmt.Errorf("read %s: %w", p, err)
			}
			if bytes.IndexByte(b, 0) >= 0 {
				return nil
			}
			c.googleLines(p, string(b), report)
			return nil
		})
		if err != nil {
			return fmt.Errorf("walk %s: %w", root, err)
		}
	}
	return nil
}

func (c *checker) googleLines(p, src string, report func(p string, line int, rule, format string, args ...any)) {
	for i, l := range strings.Split(src, "\n") {
		for _, m := range wordGoogleAnyCase.FindAllStringIndex(l, -1) {
			if c.googleAllowed(p, l, m[0], m[1]) || c.quotedCodeAllowed("google-cloud-id", p, l, m[0], m[1]) {
				continue
			}
			report(p, i+1, "google-cloud-id", "%q names the cloud google; write gcp, or Google Cloud in prose", l[m[0]:m[1]])
		}
	}
}

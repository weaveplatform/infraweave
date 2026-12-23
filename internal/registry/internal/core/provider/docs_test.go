package provider_test

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

// TestUnitDocsClassification checks the type each path form gives a
// documentation file: the three layouts a provider's repository uses, one
// path element below their directory, and UNKNOWN for anything else.
//
// ref: decision 0014 § "Documentation"; C137
func TestUnitDocsClassification(t *testing.T) {
	t.Parallel()
	for path, want := range map[string]provider.DocType{
		"index.md":                            provider.DocOverview,
		"docs/index.md":                       provider.DocOverview,
		"./docs/index.md":                     provider.DocOverview,
		"resources/widget.md":                 provider.DocResource,
		"docs/resources/widget.md":            provider.DocResource,
		"website/docs/r/widget.html.markdown": provider.DocResource,
		"data-sources/widget.md":              provider.DocDataSource,
		"docs/data-sources/widget.md":         provider.DocDataSource,
		"website/docs/d/widget.html.markdown": provider.DocDataSource,
		"guides/start.md":                     provider.DocUnknown,
		"docs/guides/start.md":                provider.DocUnknown,
		"README.md":                           provider.DocUnknown,
		"website/docs/index.html.markdown":    provider.DocUnknown,
		"docs/resources/nested/widget.md":     provider.DocUnknown,
		"resources.md":                        provider.DocUnknown,
		"other/index.md":                      provider.DocUnknown,
		"other/docs/resources/widget.md":      provider.DocUnknown,
		"website/docs/data-sources/widget.md": provider.DocUnknown,
		"website/docs/guides/x.html.markdown": provider.DocUnknown,
	} {
		if got := provider.ClassifyDoc(path); got != want {
			t.Errorf("ClassifyDoc(%q) = %s, want %s", path, got, want)
		}
	}
}

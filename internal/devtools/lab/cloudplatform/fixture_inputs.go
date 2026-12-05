package cloudplatform

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// FixtureInputs are the non-secret Terraform settings and references to
// isolated, already authenticated tester identities for a fixture run.
type FixtureInputs struct {
	Identifiers map[string]string `json:"identifiers"`
	Variables   Variables         `json:"variables"`
	Identities  map[string]string `json:"identities"`
}

// ReadFixtureInputs requires the exact cloud identifiers and one distinct
// credential reference for every identity in the test plan.
func ReadFixtureInputs(path, cloud string, required map[string]*regexp.Regexp, identities []string) (FixtureInputs, error) {
	raw, err := readInputFile(path)
	if err != nil {
		return FixtureInputs{}, err
	}
	if err := checkInputJSON(raw); err != nil {
		return FixtureInputs{}, err
	}
	var doc FixtureInputs
	if jsonv2.Unmarshal(raw, &doc, jsonv2.RejectUnknownMembers(true)) != nil ||
		len(doc.Identifiers) != len(required) || len(doc.Identities) != len(identities) {
		return FixtureInputs{}, fmt.Errorf("%w: want the cloud identifiers, variables and test identity references", ErrInputs)
	}
	for key, pattern := range required {
		if !pattern.MatchString(doc.Identifiers[key]) {
			return FixtureInputs{}, fmt.Errorf("%w: invalid fixture identifier %s", ErrInputs, key)
		}
	}
	if err := variablesAllowed(doc.Variables, "variables", "ownership", "cloud"); err != nil {
		return FixtureInputs{}, err
	}
	var refs []string
	for _, identity := range identities {
		ref := doc.Identities[identity]
		if !testCredentialRef(cloud, ref) || slices.Contains(refs, ref) {
			return FixtureInputs{}, fmt.Errorf("%w: provide a distinct %s credential reference for %s", ErrInputs, cloud, identity)
		}
		refs = append(refs, ref)
	}
	return doc, nil
}

func testCredentialRef(cloud, ref string) bool {
	if strings.ContainsAny(ref, "\x00\r\n") || ref == "" {
		return false
	}
	if cloud == "aws" {
		return regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`).MatchString(ref)
	}
	if !filepath.IsAbs(ref) {
		return false
	}
	info, err := os.Lstat(ref)
	if err != nil || info.Mode().Perm()&0o077 != 0 {
		return false
	}
	return cloud == "google" && info.Mode().IsRegular() || cloud == "azure" && info.IsDir()
}

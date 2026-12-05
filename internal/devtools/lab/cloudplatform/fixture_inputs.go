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
// credential reference for every identity in the test plan. The provider
// validates the format of its own credential references.
func ReadFixtureInputs(path, cloud string, required map[string]*regexp.Regexp, identities []string, validCredential func(string) bool) (FixtureInputs, error) {
	if validCredential == nil {
		return FixtureInputs{}, fmt.Errorf("%w: no credential validator for %s", ErrInputs, cloud)
	}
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
	var paths []os.FileInfo
	for _, identity := range identities {
		ref := doc.Identities[identity]
		if ref == "" || strings.ContainsAny(ref, "\x00\r\n") || !validCredential(ref) || slices.Contains(refs, ref) {
			return FixtureInputs{}, fmt.Errorf("%w: provide a distinct %s credential reference for %s", ErrInputs, cloud, identity)
		}
		if filepath.IsAbs(ref) {
			info, err := os.Stat(ref)
			if err != nil || slices.ContainsFunc(paths, func(previous os.FileInfo) bool { return os.SameFile(previous, info) }) {
				return FixtureInputs{}, fmt.Errorf("%w: provide a distinct %s credential path for %s", ErrInputs, cloud, identity)
			}
			paths = append(paths, info)
		}
		refs = append(refs, ref)
	}
	return doc, nil
}

package module

import (
	"regexp"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// DefaultProvider is the provider of a module given a name and no
// provider, even on a repository whose name names one.
//
// ref: Spacelift as observed, 2026-12-20
const DefaultProvider = "default"

// The refusals carry Spacelift's words, which clients and people already
// read; the format message's "end with lowercase letter" is Spacelift's
// own, which accepts a final digit.
const (
	namingScheme = "module repository name must conform to the 'terraform-${PROVIDER}-${name}' naming scheme, or specify the name and provider directly"
	nameFormat   = "invalid name format: must start and end with lowercase letter and may only contain lowercase letters, digits, dashes and underscores"
)

var validName = regexp.MustCompile(`^[a-z]([a-z0-9_-]*[a-z0-9])?$`)

// Identity is a module's immutable identity: its ID, built from its name
// and provider as terraform-<provider>-<name>, its name and its provider.
type Identity struct {
	ID       string
	Name     string
	Provider string
}

// Identify answers the identity of a module created from repository with
// name and provider. With no name, both name and provider come from a
// repository named terraform-<provider>-<name>, a provider given still
// winning; with a name and no provider, the provider is DefaultProvider.
// A repository that names neither, and a name outside the format, are a
// *kernel.Invalid at /name.
//
// ref: report 15 § 2.1
func Identify(repository, name, provider string) (Identity, error) {
	if name == "" {
		repoProvider, repoName, ok := conforming(repository)
		if !ok {
			return Identity{}, invalidName(namingScheme)
		}
		name = repoName
		if provider == "" {
			provider = repoProvider
		}
	}
	if provider == "" {
		provider = DefaultProvider
	}
	if !validName.MatchString(name) {
		return Identity{}, invalidName(nameFormat)
	}
	return Identity{ID: "terraform-" + provider + "-" + name, Name: name, Provider: provider}, nil
}

// conforming splits a repository named terraform-<provider>-<name> into
// its provider and name; the name may hold dashes, the provider none.
func conforming(repository string) (provider, name string, ok bool) {
	rest, found := strings.CutPrefix(repository, "terraform-")
	if !found {
		return "", "", false
	}
	provider, name, found = strings.Cut(rest, "-")
	if !found || provider == "" || name == "" {
		return "", "", false
	}
	return provider, name, true
}

func invalidName(detail string) *kernel.Invalid {
	return &kernel.Invalid{
		Detail: detail,
		Errors: []kernel.FieldError{{Pointer: "/name", Reason: kernel.ReasonRule, Message: detail}},
	}
}

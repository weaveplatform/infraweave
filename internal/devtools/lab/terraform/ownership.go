package terraform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// ownerKeys are the tag and label keys that name a resource's owner.
var ownerKeys = []string{journal.OwnerLabel, journal.GoogleOwnerLabel}

// dockerTypes are the Docker resources that must carry the owner label,
// as a list of label and value pairs.
var dockerTypes = []string{"docker_container", "docker_volume", "docker_network"}

// StateOwners returns every owner a state value records: the value of each
// owner tag or label key, and of each label and value pair whose label is
// an owner key.
func StateOwners(value any) []string {
	var owners []string
	switch v := value.(type) {
	case map[string]any:
		if label, ok := v["label"].(string); ok && slices.Contains(ownerKeys, label) {
			if owner, ok := v["value"].(string); ok {
				owners = append(owners, owner)
			}
		}
		for key, item := range v {
			if s, ok := item.(string); ok && slices.Contains(ownerKeys, key) {
				owners = append(owners, s)
				continue
			}
			owners = append(owners, StateOwners(item)...)
		}
	case []any:
		for _, item := range v {
			owners = append(owners, StateOwners(item)...)
		}
	}
	return owners
}

// Resource is a managed resource of a state: data sources are left out,
// since they may read resources the stage borrows.
type Resource struct {
	Type   string
	Values map[string]any
}

// ManagedResources returns the managed resources of module, a state's
// root module as terraform show -json writes it, and of its child modules.
func ManagedResources(module map[string]any) []Resource {
	var out []Resource
	resources, _ := module["resources"].([]any)
	for _, r := range resources {
		res, _ := r.(map[string]any)
		if res["mode"] != "managed" {
			continue
		}
		kind, _ := res["type"].(string)
		values, _ := res["values"].(map[string]any)
		out = append(out, Resource{Type: kind, Values: values})
	}
	children, _ := module["child_modules"].([]any)
	for _, c := range children {
		child, _ := c.(map[string]any)
		out = append(out, ManagedResources(child)...)
	}
	return out
}

// VerifyStateOwner returns ErrOwner unless everything the stage applied is
// owner's: every owner its managed resources record, every Docker
// resource's owner label, and the owner its variables file names, as
// ownership.owner or owner. Outputs are left out: they are reports a
// faulty root can misstate, while tags and labels are what Terraform
// applied.
func (s *Stage) VerifyStateOwner(ctx context.Context, owner string) error {
	_, err := s.verifiedState(ctx, owner)
	return err
}

func (s *Stage) verifiedState(ctx context.Context, owner string) ([]Resource, error) {
	out, err := s.run(ctx, s.timeout(), true, "show", "-no-color", "-json")
	if err != nil {
		return nil, err
	}
	var shown struct {
		Values struct {
			RootModule map[string]any `json:"root_module"` //nolint:tagliatelle // Terraform's key
		} `json:"values"`
	}
	if err := json.Unmarshal(out, &shown); err != nil {
		return nil, fmt.Errorf("terraform show of %s %s: %w", s.where(), s.name(), err)
	}
	foreign := func(o string) error {
		if o != owner {
			return ErrOwner
		}
		return nil
	}
	resources := ManagedResources(shown.Values.RootModule)
	for _, r := range resources {
		for _, o := range StateOwners(r.Values) {
			if err := foreign(o); err != nil {
				return nil, err
			}
		}
		if slices.Contains(dockerTypes, r.Type) {
			labels, _ := r.Values["labels"].([]any)
			labelled := ""
			for _, l := range labels {
				pair, _ := l.(map[string]any)
				if pair["label"] == journal.OwnerLabel {
					labelled, _ = pair["value"].(string)
				}
			}
			if err := foreign(labelled); err != nil {
				return nil, err
			}
		}
	}
	if err := s.variablesOwner(owner); err != nil {
		return nil, err
	}
	return resources, nil
}

// variablesOwner refuses a variables file that names no owner, or another.
func (s *Stage) variablesOwner(owner string) error {
	if _, err := os.Stat(s.path(VariablesFile)); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	raw, err := os.ReadFile(s.path(VariablesFile))
	if err != nil {
		return fmt.Errorf("terraform variables: %w", err)
	}
	return CheckVariablesOwner(raw, owner)
}

// CheckVariablesOwner verifies the owner in a root's Terraform variables.
func CheckVariablesOwner(raw []byte, owner string) error {
	var variables struct {
		Owner     *string `json:"owner"`
		Ownership *struct {
			Owner *string `json:"owner"`
		} `json:"ownership"`
	}
	if err := json.Unmarshal(raw, &variables); err != nil {
		return fmt.Errorf("terraform variables: %w", err)
	}
	named := variables.Owner
	if variables.Ownership != nil {
		named = variables.Ownership.Owner
	}
	if named == nil || *named != owner {
		return ErrOwner
	}
	return nil
}

package provider

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrUnregistered is returned for a cloud no Registry entry provides.
var ErrUnregistered = errors.New("no provider is registered for the cloud")

// Registry holds the cloud providers infraweave-lab can run on, by ID.
type Registry struct {
	providers map[string]Provider
}

// Register makes p the provider of its ID, replacing any before it.
func (r *Registry) Register(p Provider) {
	if r.providers == nil {
		r.providers = map[string]Provider{}
	}
	r.providers[p.ID()] = p
}

// Lookup returns the provider of the cloud id, or ErrUnregistered naming
// the clouds there are.
func (r *Registry) Lookup(id string) (Provider, error) {
	if p, ok := r.providers[id]; ok {
		return p, nil
	}
	return nil, fmt.Errorf("%w %q (registered: %s)", ErrUnregistered, id, strings.Join(r.IDs(), ", "))
}

// IDs are the registered clouds, sorted.
func (r *Registry) IDs() []string {
	ids := make([]string, 0, len(r.providers))
	for id := range r.providers {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

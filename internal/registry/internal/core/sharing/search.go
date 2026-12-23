package sharing

import (
	"context"
	"slices"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// searchFields are the module search fields a shared module holds, each
// with its values: its name, its labels and its Terraform provider. A
// predicate on any other field keeps no shared module, whose other
// members are empty, as a row's unset field meets no constraint.
var searchFields = map[string]func(port.Module) []string{
	"name":           func(m port.Module) []string { return []string{m.Name} },
	"label":          func(m port.Module) []string { return m.Labels },
	"moduleProvider": func(m port.Module) []string { return []string{m.TerraformProvider} },
}

// Searched lists the modules shared to p that a module search's
// predicates and full text keep, each module once, in the order its
// shares were made. A module p reads in its own account's spaces is left
// out: the search lists it among p's own.
//
// ref: decision 0014 § "Sharing"; DV-150
func (s *Service) Searched(ctx context.Context, p kernel.Principal, preds []search.Predicate, text string) ([]port.SharedModule, error) {
	all, err := s.SharedWith(ctx, p)
	if err != nil {
		return nil, err
	}
	seen := map[kernel.ULID]bool{}
	out := make([]port.SharedModule, 0, len(all))
	for _, sm := range all {
		m := sm.Module
		if seen[m.ID] || !keeps(m, preds, text) {
			continue
		}
		seen[m.ID] = true
		if m.Account == p.AccountID {
			own, err := s.authz.Authorize(ctx, p, accessapi.ActionSpaceRead, m.Space)
			if err != nil {
				return nil, err //nolint:wrapcheck // the snapshot's read names itself
			}
			if own {
				continue
			}
		}
		out = append(out, sm)
	}
	return out, nil
}

// keeps reports whether every predicate and the full text phrase keep m:
// the phrase is found, ignoring case, in its ID, name or a label.
func keeps(m port.Module, preds []search.Predicate, text string) bool {
	for _, p := range preds {
		if meets(m, p.Field, p.Constraint) == p.Exclude {
			return false
		}
	}
	if text == "" {
		return true
	}
	phrase := strings.ToLower(text)
	return slices.ContainsFunc(append([]string{m.Slug, m.Name}, m.Labels...), func(v string) bool {
		return strings.Contains(strings.ToLower(v), phrase)
	})
}

// meets reports whether a value of m's field meets c: equals one of its
// strings, or matches one of its patterns, ignoring case, '*' standing for
// any run of characters.
func meets(m port.Module, field string, c search.Constraint) bool {
	values, ok := searchFields[field]
	if !ok {
		return false
	}
	for _, v := range values(m) {
		if slices.Contains(c.StringEquals, v) ||
			slices.ContainsFunc(c.StringMatches, func(p string) bool { return matches(p, v) }) {
			return true
		}
	}
	return false
}

// matches reports whether v matches pattern, ignoring case, '*' standing
// for any run of characters.
func matches(pattern, v string) bool {
	parts := strings.Split(strings.ToLower(pattern), "*")
	v = strings.ToLower(v)
	last := len(parts) - 1
	if last == 0 {
		return v == parts[0]
	}
	if !strings.HasPrefix(v, parts[0]) {
		return false
	}
	v = v[len(parts[0]):]
	for _, part := range parts[1:last] {
		i := strings.Index(v, part)
		if i < 0 {
			return false
		}
		v = v[i+len(part):]
	}
	return strings.HasSuffix(v, parts[last])
}

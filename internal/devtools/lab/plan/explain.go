package plan

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// Explain writes the chain of reasons for target: a feature (relative to
// test/acceptance or to the repository), a capability profile, an image, fips for the
// FIPS shards, or a Go job: tests, build, lint or workers. Any other target is a changed path, and Explain writes
// every entry that path selected directly.
func (p *Plan) Explain(w io.Writer, target string) error {
	var b strings.Builder
	keys := p.explained(target)
	if len(keys) == 0 {
		fmt.Fprintf(&b, "%s: not selected\n", target)
	}
	for _, k := range keys {
		kind, name, _ := strings.Cut(k, ":")
		fmt.Fprintf(&b, "%s %s\n", kind, name)
		p.writeCauses(&b, k, "  ", map[string]bool{k: true})
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the explanation: %w", err)
	}
	return nil
}

func (p *Plan) explained(target string) []string {
	target = strings.TrimSuffix(target, "/")
	if target == "fips" {
		if _, ok := p.causes[fipsKey]; ok {
			return []string{fipsKey}
		}
		return nil
	}
	for _, k := range []string{
		"feature:" + target, "feature:" + strings.TrimPrefix(target, AcceptanceDir+"/"),
		"capability-profile:" + target, "image:" + target, goPrefix + target,
	} {
		if _, ok := p.causes[k]; ok {
			return []string{k}
		}
	}
	var keys []string
	for _, k := range slices.Sorted(maps.Keys(p.causes)) {
		if slices.ContainsFunc(p.causes[k], func(c cause) bool {
			return slices.ContainsFunc(c.files, func(f string) bool { return under(f, target) })
		}) {
			keys = append(keys, k)
		}
	}
	return keys
}

func (p *Plan) writeCauses(b *strings.Builder, key, indent string, seen map[string]bool) {
	for _, c := range p.causes[key] {
		fmt.Fprintf(b, "%s%s\n", indent, c.text)
		for i := 0; i+1 < len(c.chain); i++ {
			fmt.Fprintf(b, "%s  %s imports %s\n", indent, c.chain[i], c.chain[i+1])
		}
		if len(c.chain) > 0 {
			for _, f := range c.files {
				fmt.Fprintf(b, "%s  changed %s\n", indent, f)
			}
		}
		if c.via != "" && !seen[c.via] {
			seen[c.via] = true
			p.writeCauses(b, c.via, indent+"    ", seen)
		}
	}
}

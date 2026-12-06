package plan

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// Schema is the version of the plan's JSON.
const Schema = 1

// The rules that select everything, as Everything.Rule names them.
const (
	// RuleBase: the base revision does not resolve, or the diff from it
	// fails.
	RuleBase = "base"
	// RuleHead: --head is not the checked-out commit, whose packages go
	// list reads.
	RuleHead = "head"
	// RulePath: a path on the closed run-everything list changed.
	RulePath = "path"
	// RuleGoList: go list failed, or a package it lists has an error.
	RuleGoList = "go-list"
	// RuleFeatures: a feature file does not parse, or a scenario's tags
	// place it in no partition.
	RuleFeatures = "features"
	// RuleMaps: a map is missing, of another schema, undecodable, or the two
	// were recorded at different commits.
	RuleMaps = "maps"
)

// Plan is what a change selects: the acceptance features, the
// runner-local suites, the images and whether the FIPS shards run. Go
// packages are not in it: Go's test cache restored from main decides
// which of them run. Every section lists entries with the reasons each
// was selected; an empty section says why it is empty.
type Plan struct {
	Schema int    `json:"schema"`
	Base   string `json:"base"`
	// Head is the commit planned, or "worktree" for the working tree.
	Head string `json:"head"`
	// Maps is the commit the maps were recorded at, or null without maps.
	Maps *string `json:"maps"`
	// Everything is set when a rule selects everything: every section then
	// lists all its entries, each with the rule as its reason, and FIPS
	// is selected.
	Everything *Everything     `json:"everything"`
	Features   FeaturesSection `json:"features"`
	Suites     Section         `json:"suites"`
	Images     Section         `json:"images"`
	FIPS       FIPS            `json:"fips"`

	causes map[string][]cause
}

// Everything names the rule that selected everything.
type Everything struct {
	Rule   string `json:"rule"`
	Detail string `json:"detail"`
}

// Section is one kind of entry the plan selects.
type Section struct {
	Entries []Entry `json:"entries"`
	// Reason says why the section is empty.
	Reason string `json:"reason,omitempty"`
}

// Entry is one selected feature, suite or image.
type Entry struct {
	Name    string   `json:"name"`
	Reasons []string `json:"reasons"`
}

// FeaturesSection lists the selected features by the pull request
// partition whose job runs them; a partition with none is left out.
type FeaturesSection struct {
	Partitions []Partition `json:"partitions"`
	Reason     string      `json:"reason,omitempty"`
}

// Partition is one partition's selected features.
type Partition struct {
	Name    string  `json:"name"`
	Entries []Entry `json:"entries"`
}

// FIPS is whether the certified FIPS shards run, and why.
type FIPS struct {
	Selected bool `json:"selected"`
	// Reasons say why FIPS is selected; empty when it is not.
	Reasons []string `json:"reasons"`
	// Reason says why FIPS is not selected.
	Reason string `json:"reason,omitempty"`
}

// fipsKey is the FIPS verdict's key among the causes --explain reads.
const fipsKey = "fips:shards"

// ErrRead is returned for a plan file that does not decode as schema 1.
var ErrRead = errors.New("plan file")

// Read decodes the plan file that plan wrote.
func Read(file string) (*Plan, error) {
	raw, err := os.ReadFile(file) //nolint:gosec // the plan file the caller names
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRead, err)
	}
	var p Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrRead, file, err)
	}
	if p.Schema != Schema {
		return nil, fmt.Errorf("%w: %s is of schema %d, want %d", ErrRead, file, p.Schema, Schema)
	}
	return &p, nil
}

// WriteJSON writes the plan as indented JSON.
func (p *Plan) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(p); err != nil {
		return fmt.Errorf("print the plan: %w", err)
	}
	return nil
}

// WriteText writes the plan for a reader: each section, its entries and
// their reasons, and "nothing selected" with the reason for an empty one.
func (p *Plan) WriteText(w io.Writer) error {
	var b strings.Builder
	maps := "none"
	if p.Maps != nil {
		maps = *p.Maps
	}
	fmt.Fprintf(&b, "base: %s\nhead: %s\nmaps: %s\n", p.Base, p.Head, maps)
	if p.Everything != nil {
		fmt.Fprintf(&b, "everything: %s (%s)\n", p.Everything.Rule, p.Everything.Detail)
	} else {
		b.WriteString("everything: no\n")
	}
	section := func(name string, s Section) {
		fmt.Fprintf(&b, "\n%s:\n", name)
		writeEntries(&b, "  ", s.Entries, s.Reason)
	}
	b.WriteString("\nfeatures:\n")
	if len(p.Features.Partitions) == 0 {
		fmt.Fprintf(&b, "  nothing selected: %s\n", p.Features.Reason)
	}
	for _, q := range p.Features.Partitions {
		fmt.Fprintf(&b, "  %s:\n", q.Name)
		writeEntries(&b, "    ", q.Entries, "")
	}
	section("suites", p.Suites)
	section("images", p.Images)
	if p.FIPS.Selected {
		b.WriteString("\nfips: selected\n")
		for _, r := range p.FIPS.Reasons {
			fmt.Fprintf(&b, "  - %s\n", r)
		}
	} else {
		fmt.Fprintf(&b, "\nfips: not selected: %s\n", p.FIPS.Reason)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the plan: %w", err)
	}
	return nil
}

func writeEntries(b *strings.Builder, indent string, entries []Entry, reason string) {
	if len(entries) == 0 {
		fmt.Fprintf(b, "%snothing selected: %s\n", indent, reason)
	}
	for _, e := range entries {
		fmt.Fprintf(b, "%s%s\n", indent, e.Name)
		for _, r := range e.Reasons {
			fmt.Fprintf(b, "%s  - %s\n", indent, r)
		}
	}
}

package testselection

import (
	"bytes"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image/runnerimage"
	"github.com/weaveplatform/infraweave/internal/devtools/specref"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// checkCase is a path a change writes and whether it selects the check.
type checkCase struct {
	file, content string
	selected      bool
	// reason is the check's reason for the path, when it is selected.
	reason string
}

// selectionCheck selects a change that writes c.file into the fixture and holds
// the check named name to c.
func selectionCheck(t *testing.T, name string, c checkCase) *Selection {
	t.Helper()
	p := selectionFor(t, func(t *testing.T, dir string) { write(t, dir, c.file, c.content) })
	if p.Everything != nil {
		t.Fatalf("everything: %+v", p.Everything)
	}
	v := p.Checks.Check(name)
	if v.Selected != c.selected || v.Selected == (v.Reason != "") {
		t.Fatalf("check %s = %+v; want selected %v", name, *v, c.selected)
	}
	if c.selected && !slices.Equal(v.Reasons, []string{c.reason}) {
		t.Errorf("check %s reasons = %v; want [%s]", name, v.Reasons, c.reason)
	}
	return p
}

// The generated check runs for a change to what make generate reads or
// writes, or to a package one of its generators links, and for nothing
// else.
func TestUnitSelectionSelectsTheGeneratedCheck(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]checkCase{
		"an API fragment":  {"api/src/api/info.yaml", "info: {}\n", true, "changed api/src/api/info.yaml"},
		"a data file":      {"docs/data/features.json", "[]\n", true, "changed docs/data/features.json"},
		"a generated file": {"pkg/client/client.gen.go", "package client\n", true, "changed pkg/client/client.gen.go"},
		"a package a generator links": {
			"internal/devtools/dataview/dataview.go", "package dataview\n\n// Render renders.\nfunc Render() string { return \"\" }\n",
			true, "the tool dataview links example.com/fixture/internal/devtools/dataview",
		},
		"a generator":                 {"tools/dataview/main.go", "package main\n\nfunc main() {}\n", true, "changed tools/dataview/main.go of the tool dataview"},
		"a Go file outside the lists": {"internal/runs/x.go", "package runs\n", false, ""},
		"a document":                  {"docs/testing/README.md", "# Testing\n", false, ""},
	} {
		t.Run(name, func(t *testing.T) { selectionCheck(t, CheckGenerated, c) })
	}
}

// The cloud controls run for a change to the managed cloud platform's
// code, infraweave-lab's command package, a cloud hosting environment's
// files or a root the controls apply, and for nothing else: not for every
// Go change, nor for a local-machine capability profile.
func TestUnitSelectionSelectsTheCloudControls(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]checkCase{
		"a source of a managed cloud platform package": {
			"internal/devtools/lab/managedcloudplatform/stages/x.go", "package stages\n", true,
			"changed internal/devtools/lab/managedcloudplatform/stages/x.go, a source of package example.com/fixture/internal/devtools/lab/managedcloudplatform/stages",
		},
		"a source of infraweave-lab's command package": {
			"internal/devtools/lab/run.go", "package lab\n", true,
			"changed internal/devtools/lab/run.go, a source of package example.com/fixture/internal/devtools/lab",
		},
		"a cloud hosting environment's file": {
			"test/lab/hosting-environments/aws/environment.yaml", "managedCloudPlatform: {}\n", true,
			"changed test/lab/hosting-environments/aws/environment.yaml",
		},
		"a file of the runner services root": {
			"test/terraform/local-docker-services/main.tf", "# The runner services.\nterraform {}\n", true,
			"changed test/terraform/local-docker-services/main.tf",
		},
		"a Go file outside the lists": {"internal/runs/x.go", "package runs\n", false, ""},
		"a document":                  {"docs/testing/README.md", "# Testing\n", false, ""},
		"a local-machine capability profile": {
			"test/lab/hosting-environments/local-machine/policy-workflows.yaml", "name: policy-workflows\n", false, "",
		},
	} {
		t.Run(name, func(t *testing.T) { selectionCheck(t, CheckCloudControls, c) })
	}
}

// The reference check runs for a change to a reference, a spec it
// compares, an inventory, the action catalogue or a package specref links,
// and for nothing else.
func TestUnitSelectionSelectsTheReferenceCheck(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]checkCase{
		"a reference": {"api/reference/spacelift/coverage.md", "# Coverage\n", true, "changed api/reference/spacelift/coverage.md"},
		"the data-model inventory": {
			"docs/research/reference/29-data-model-inventory.md", "# Inventory\n", true,
			"changed docs/research/reference/29-data-model-inventory.md",
		},
		"the action catalogue": {"internal/access/api/actions.yaml", "[]\n", true, "changed internal/access/api/actions.yaml"},
		"a package specref links": {
			"internal/devtools/specref/specref.go", "package specref\n\n// Check checks.\nfunc Check() error { return nil }\n",
			true, "the tool specref links example.com/fixture/internal/devtools/specref",
		},
		"a document":       {"docs/testing/README.md", "# Testing\n", false, ""},
		"the chart values": {"deploy/helm/infraweave-workers/values.yaml", "pools: []\n", false, ""},
	} {
		t.Run(name, func(t *testing.T) { selectionCheck(t, CheckReference, c) })
	}
}

// --explain names the chain from a generator to the changed package it
// links.
func TestUnitSelectionExplainsTheGeneratedCheck(t *testing.T) {
	t.Parallel()
	p := selectionCheck(t, CheckGenerated, checkCase{
		"internal/devtools/specref/specref.go", "package specref\n\n// Check checks.\nfunc Check() error { return nil }\n",
		true, "the tool specref links example.com/fixture/internal/devtools/specref",
	})
	var b bytes.Buffer
	if err := p.Explain(&b, checkPrefix+CheckGenerated); err != nil {
		t.Fatal(err)
	}
	if want := "check generated\n  the tool specref links example.com/fixture/internal/devtools/specref\n" +
		"    example.com/fixture/tools/specref imports example.com/fixture/internal/devtools/specref\n" +
		"    changed internal/devtools/specref/specref.go\n"; b.String() != want {
		t.Errorf("--explain check:generated:\n%s\nwant:\n%s", b.String(), want)
	}
}

// makefile is the repository Makefile's simple assignments and each
// target's recipe, its continued lines joined.
type makefile struct {
	vars    map[string]string
	recipes map[string][]string
}

var (
	makeAssignment = regexp.MustCompile(`^([A-Z][A-Z0-9_]*) *(?:\?=|:=|=) *(.*)$`)
	makeVariable   = regexp.MustCompile(`\$\(([A-Z][A-Z0-9_]*)\)`)
	goRunTool      = regexp.MustCompile(`\$\(GO\) run \./(tools/[a-z0-9-]+)`)
)

func readMakefile(t *testing.T) makefile {
	t.Helper()
	raw, err := repofiles.Read(t, "Makefile")
	if err != nil {
		t.Fatal(err)
	}
	m := makefile{vars: map[string]string{}, recipes: map[string][]string{}}
	text := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\\\n", " ")
	target := ""
	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case strings.HasPrefix(line, "\t") && target != "":
			m.recipes[target] = append(m.recipes[target], strings.TrimSpace(line))
		case makeAssignment.MatchString(line):
			v := makeAssignment.FindStringSubmatch(line)
			m.vars[v[1]] = v[2]
			target = ""
		default:
			target, _, _ = strings.Cut(line, ":")
			if strings.ContainsAny(target, " \t#$") {
				target = ""
			}
		}
	}
	return m
}

// expand replaces each $(VAR) the Makefile assigns with its value.
func (m makefile) expand(s string) string {
	return makeVariable.ReplaceAllStringFunc(s, func(v string) string {
		if value, ok := m.vars[makeVariable.FindStringSubmatch(v)[1]]; ok {
			return value
		}
		return v
	})
}

// recipe returns target's recipe, failing the test when it has none.
func (m makefile) recipe(t *testing.T, target string) []string {
	t.Helper()
	r, ok := m.recipes[target]
	if !ok {
		t.Fatalf("the Makefile has no %s recipe", target)
	}
	return r
}

// Every path make verify-generate diffs is under generatedDirs or one of
// generatedFiles, so a change to a generated output selects the check.
func TestUnitGeneratedInputsCoverTheMakefilesOutputs(t *testing.T) {
	t.Parallel()
	m := readMakefile(t)
	var diffed []string
	for _, line := range m.recipe(t, "verify-generate") {
		_, paths, ok := strings.Cut(m.expand(line), "git diff --exit-code --")
		if !ok {
			continue
		}
		paths, _, _ = strings.Cut(paths, "||")
		diffed = append(diffed, strings.Fields(paths)...)
	}
	if len(diffed) == 0 {
		t.Fatal("make verify-generate diffs no path")
	}
	for _, p := range diffed {
		if strings.Contains(p, "$(") || !listed(p, generatedDirs, generatedFiles) {
			t.Errorf("make verify-generate diffs %s, which generatedDirs and generatedFiles do not hold", p)
		}
	}
}

// Every runner image's Dockerfile, which infraweave-image runner generate
// renders, is one of generatedFiles.
func TestUnitGeneratedInputsCoverTheRunnerImages(t *testing.T) {
	t.Parallel()
	for _, kind := range runnerimage.Kinds {
		if f := runnerimage.Directory + "/runner-" + kind + "/Dockerfile"; !slices.Contains(generatedFiles, f) {
			t.Errorf("generatedFiles lacks %s", f)
		}
	}
}

// Each product's reference directory, parity baseline, register and
// report, and the action catalogue and its generated Go, which make
// verify-reference reads, are under referenceDirs.
func TestUnitReferenceInputsCoverSpecrefsProducts(t *testing.T) {
	t.Parallel()
	products := specref.Products()
	paths := make([]string, 0, 2+4*len(products))
	paths = append(paths, specref.ActionCatalogue, specref.ActionsGo)
	for _, p := range products {
		paths = append(paths, p.Dir, p.Baseline, p.Register, p.Report)
	}
	for _, p := range paths {
		if p != "" && !listed(p, referenceDirs, nil) {
			t.Errorf("make verify-reference reads %s, which referenceDirs does not hold", p)
		}
	}
}

// Every tool make generate, make bundle and make verify-reference run is
// one of generatorTools or referenceTools, so a package it links selects
// its check.
func TestUnitGeneratorToolsAreTheMakefilesTools(t *testing.T) {
	t.Parallel()
	m := readMakefile(t)
	for target, tools := range map[string][]string{"generate": generatorTools, "bundle": generatorTools, "verify-reference": referenceTools} {
		var run []string
		for _, line := range m.recipe(t, target) {
			for _, match := range goRunTool.FindAllStringSubmatch(line, -1) {
				run = append(run, match[1])
			}
		}
		if len(run) == 0 {
			t.Errorf("make %s runs no tool", target)
		}
		for _, tool := range run {
			if !slices.Contains(tools, tool) {
				t.Errorf("make %s runs %s, which its tool list lacks", target, tool)
			}
		}
	}
}

// Every listed input and tool exists, so a change that deletes or moves
// one changes its entry too.
func TestUnitGeneratedInputsExist(t *testing.T) {
	t.Parallel()
	root := repofiles.FS(t, ".")
	for _, list := range [][]string{generatedDirs, generatedFiles, referenceDirs, generatorTools, referenceTools, cloudControlsDirs} {
		for _, p := range list {
			if _, err := fs.Stat(root, path.Clean(p)); err != nil {
				t.Errorf("%s: %v", p, err)
			}
		}
	}
}

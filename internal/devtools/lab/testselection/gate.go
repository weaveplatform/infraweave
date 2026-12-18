package testselection

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// GateJobName is the display name of the job every merge waits for. The
// workflow that holds a job of that name is the gate workflow, which runs
// every job the test selection fans out to.
const GateJobName = "Quality gate"

// The directories GitHub reads workflows and local actions from.
const (
	workflowsDir = ".github/workflows"
	actionsDir   = ".github/actions"
)

// gateWorkflow is what the gate rule reads of a workflow: each job's
// display name, and the local actions and reusable workflows it uses.
type gateWorkflow struct {
	Jobs map[string]struct {
		Name  string     `yaml:"name"`
		Uses  string     `yaml:"uses"`
		Steps []stepUses `yaml:"steps"`
	} `yaml:"jobs"`
}

// gateAction is what the gate rule reads of a composite action: the
// actions its steps use.
type gateAction struct {
	Runs struct {
		Steps []stepUses `yaml:"steps"`
	} `yaml:"runs"`
}

type stepUses struct {
	Uses string `yaml:"uses"`
}

// isWorkflow reports whether p is a workflow file: GitHub reads only the
// YAML files directly in workflowsDir.
func isWorkflow(p string) bool {
	return path.Dir(p) == workflowsDir && (strings.HasSuffix(p, ".yml") || strings.HasSuffix(p, ".yaml"))
}

// isGitHubConfiguration reports whether p is under workflowsDir or
// actionsDir, the paths the workflow lint checks.
func isGitHubConfiguration(p string) bool { return under(p, workflowsDir) || under(p, actionsDir) }

// gateFiles returns the changed paths that are the gate workflow or are
// used by it. A changed workflow is the gate workflow when it has a job
// named GateJobName or does not parse; a changed path is used by it when it
// is a reusable workflow or lies in a local action that the gate
// workflow's jobs and steps reach through uses: ./..., followed through
// the reusable workflows and composite actions they name. workflows are
// the head's workflow files, read finds a file at the head or, when the
// head deleted it, at the base, and fails with fs.ErrNotExist when neither
// has it.
//
// What the rule cannot read keeps running everything: when a workflow
// does not parse, when no workflow is the gate workflow, or when a local
// action the gate workflow uses has no readable action.yml, nobody can
// say what the gate runs, so every changed workflow and local action
// counts as used by it.
func gateFiles(read func(path string) ([]byte, error), workflows, changed []string) ([]string, error) {
	if !slices.ContainsFunc(changed, isGitHubConfiguration) {
		return nil, nil
	}
	g := gateWalk{read: read, workflows: map[string]bool{}, actions: map[string]bool{}}
	candidates := slices.Clone(workflows)
	for _, p := range changed {
		if isWorkflow(p) && !slices.Contains(candidates, p) {
			candidates = append(candidates, p)
		}
	}
	var gates []string
	for _, p := range candidates {
		w, ok, err := g.workflow(p)
		if err != nil {
			return nil, err
		}
		switch {
		case !ok && slices.Contains(changed, p):
			gates = append(gates, p)
		case ok && slices.ContainsFunc(jobsOf(w), func(name string) bool { return name == GateJobName }):
			gates = append(gates, p)
			if err := g.follow(usesOf(w)); err != nil {
				return nil, err
			}
		}
	}
	if len(gates) == 0 {
		g.unknown = true
	}
	var out []string
	for _, p := range changed {
		switch {
		case slices.Contains(gates, p), g.workflows[p], g.usesAction(p):
			out = append(out, p)
		case g.unknown && (isWorkflow(p) || under(p, actionsDir)):
			out = append(out, p)
		}
	}
	return out, nil
}

// gateWalk follows the gate workflow's uses: the reusable workflows and
// local action directories reached, and whether any could not be read.
type gateWalk struct {
	read      func(path string) ([]byte, error)
	workflows map[string]bool
	actions   map[string]bool
	unknown   bool
}

// workflow decodes the workflow at p; ok is false, with unknown set, when
// it does not parse, and a missing file is an error, since every candidate
// is in the head's or the base's tree.
func (g *gateWalk) workflow(p string) (gateWorkflow, bool, error) {
	var w gateWorkflow
	raw, err := g.read(p)
	if err != nil {
		return w, false, fmt.Errorf("read the workflow %s: %w", p, err)
	}
	if err := yaml.Unmarshal(raw, &w); err != nil {
		g.unknown = true
		return w, false, nil
	}
	return w, true, nil
}

// follow visits each local action and reusable workflow among uses, and
// those they use in turn.
func (g *gateWalk) follow(uses []string) error {
	for _, u := range uses {
		rel, ok := strings.CutPrefix(u, "./")
		if !ok {
			continue
		}
		target := path.Clean(rel)
		switch {
		case isWorkflow(target):
			if g.workflows[target] {
				continue
			}
			g.workflows[target] = true
			w, ok, err := g.optionalWorkflow(target)
			if err != nil {
				return err
			}
			if ok {
				if err := g.follow(usesOf(w)); err != nil {
					return err
				}
			}
		default:
			if g.actions[target] {
				continue
			}
			g.actions[target] = true
			a, ok, err := g.action(target)
			if err != nil {
				return err
			}
			if ok {
				if err := g.follow(stepsUses(a.Runs.Steps)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// optionalWorkflow decodes a reusable workflow the gate uses; one that is
// missing or does not parse sets unknown.
func (g *gateWalk) optionalWorkflow(p string) (gateWorkflow, bool, error) {
	raw, err := g.read(p)
	if errors.Is(err, fs.ErrNotExist) {
		g.unknown = true
		return gateWorkflow{}, false, nil
	}
	if err != nil {
		return gateWorkflow{}, false, fmt.Errorf("read the workflow %s: %w", p, err)
	}
	var w gateWorkflow
	if err := yaml.Unmarshal(raw, &w); err != nil {
		g.unknown = true
		return w, false, nil
	}
	return w, true, nil
}

// action decodes the metadata file of the local action in dir, action.yml
// or action.yaml as GitHub looks for them; one with neither, or whose file
// does not parse, sets unknown.
func (g *gateWalk) action(dir string) (gateAction, bool, error) {
	var a gateAction
	for _, name := range []string{"action.yml", "action.yaml"} {
		raw, err := g.read(path.Join(dir, name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return a, false, fmt.Errorf("read the action %s: %w", dir, err)
		}
		if err := yaml.Unmarshal(raw, &a); err != nil {
			g.unknown = true
			return a, false, nil
		}
		return a, true, nil
	}
	g.unknown = true
	return a, false, nil
}

func jobsOf(w gateWorkflow) []string {
	names := make([]string, 0, len(w.Jobs))
	for _, j := range w.Jobs {
		names = append(names, j.Name)
	}
	return names
}

func usesOf(w gateWorkflow) []string {
	var uses []string
	for _, id := range slices.Sorted(maps.Keys(w.Jobs)) {
		j := w.Jobs[id]
		if j.Uses != "" {
			uses = append(uses, j.Uses)
		}
		uses = append(uses, stepsUses(j.Steps)...)
	}
	return uses
}

func stepsUses(steps []stepUses) []string {
	uses := make([]string, 0, len(steps))
	for _, s := range steps {
		if s.Uses != "" {
			uses = append(uses, s.Uses)
		}
	}
	return uses
}

// usesAction reports whether p lies in a local action the gate reaches.
func (g *gateWalk) usesAction(p string) bool {
	for d := range g.actions {
		if under(p, d) {
			return true
		}
	}
	return false
}

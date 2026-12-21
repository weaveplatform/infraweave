package ci

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrWorkflow is returned for a workflow file that does not parse.
var ErrWorkflow = errors.New("workflow")

// Workflows are the workflow files of .github/workflows, by file name,
// and the local actions they use.
type Workflows struct {
	Files []*Workflow
	// Actions are the composite actions of .github/actions, by the uses a
	// workflow names them with, such as ./.github/actions/go-cache;
	// LoadActions fills them.
	Actions map[string]*Action
}

// Action is a composite action's metadata, its expressions as the file
// writes them.
type Action struct {
	// Uses is how a workflow names the action.
	Uses string
	// Inputs are the action's inputs, each with its default.
	Inputs map[string]string
	Steps  []Step
}

// Workflow is one workflow file.
type Workflow struct {
	// File is the file's name, such as quality-gate.yml.
	File string
	Name string
	// Triggers are the events of on.
	Triggers map[string]bool
	// PullRequestPathFilters are the path filters on.pull_request sets,
	// paths and paths-ignore, as the file writes them.
	PullRequestPathFilters []string
	// CallInputs are the names of on.workflow_call's inputs, sorted, and
	// CallOutputs its outputs' values by name, as the file writes them.
	CallInputs  []string
	CallOutputs map[string]string
	// Jobs are the jobs in the file's order.
	Jobs []Job
	// Concurrency is the workflow's top-level concurrency, unset when it
	// names none.
	Concurrency Concurrency
	// Raw is the file's text, for references no field holds.
	Raw string
}

// Concurrency is a concurrency setting as the file writes it: a group
// alone, or a group and cancel-in-progress.
type Concurrency struct {
	Group, CancelInProgress string
}

// Job is one job of a workflow, its expressions as the file writes them.
type Job struct {
	ID, Name, If string
	Needs        []string
	// Matrix is strategy.matrix: a scalar expression or a literal mapping.
	Matrix yaml.Node
	// FailFast is strategy.fail-fast as written, empty when unset.
	FailFast        string
	Outputs         map[string]string
	Steps           []Step
	ContinueOnError string
	TimeoutMinutes  string
	RunsOn          string
	Permissions     map[string]string
	Env             map[string]string
	// Environment is the deployment environment the job waits on, unset
	// when it names none.
	Environment yaml.Node
	// Concurrency is the job's own concurrency.
	Concurrency Concurrency
	// MaxParallel is strategy.max-parallel as written, empty when unset.
	MaxParallel string
	// Uses and With are a job that calls a reusable workflow: its path and
	// the inputs it passes.
	Uses string
	With map[string]string
}

// Step is one step of a job.
type Step struct {
	ID, Name, Uses, Run, If, Shell string
	ContinueOnError                string
	With, Env                      map[string]string
}

// rawJob is a job as YAML decodes it.
type rawJob struct {
	Name     string    `yaml:"name"`
	If       string    `yaml:"if"`
	Needs    yaml.Node `yaml:"needs"`
	Strategy struct {
		Matrix      yaml.Node `yaml:"matrix"`
		FailFast    string    `yaml:"fail-fast"`    //nolint:tagliatelle // GitHub Actions field
		MaxParallel string    `yaml:"max-parallel"` //nolint:tagliatelle // GitHub Actions field
	} `yaml:"strategy"`
	Outputs         map[string]string `yaml:"outputs"`
	ContinueOnError string            `yaml:"continue-on-error"` //nolint:tagliatelle // GitHub Actions field
	TimeoutMinutes  string            `yaml:"timeout-minutes"`   //nolint:tagliatelle // GitHub Actions field
	RunsOn          string            `yaml:"runs-on"`           //nolint:tagliatelle // GitHub Actions field
	Permissions     yaml.Node         `yaml:"permissions"`
	Environment     yaml.Node         `yaml:"environment"`
	Concurrency     yaml.Node         `yaml:"concurrency"`
	Uses            string            `yaml:"uses"`
	With            map[string]string `yaml:"with"`
	Env             map[string]string `yaml:"env"`
	Steps           []rawStep         `yaml:"steps"`
}

// rawStep is a step of a job or of a composite action as YAML decodes it.
type rawStep struct {
	ID              string            `yaml:"id"`
	Name            string            `yaml:"name"`
	Uses            string            `yaml:"uses"`
	Run             string            `yaml:"run"`
	If              string            `yaml:"if"`
	Shell           string            `yaml:"shell"`
	ContinueOnError string            `yaml:"continue-on-error"` //nolint:tagliatelle // GitHub Actions field
	With            map[string]string `yaml:"with"`
	Env             map[string]string `yaml:"env"`
}

func (s rawStep) step() Step {
	return Step{
		ID: s.ID, Name: s.Name, Uses: s.Uses, Run: strings.ReplaceAll(s.Run, "\r\n", "\n"), If: s.If, Shell: s.Shell,
		ContinueOnError: s.ContinueOnError, With: s.With, Env: s.Env,
	}
}

// Load parses every *.yml at the root of fsys, the workflows directory,
// in name order. A file that does not parse fails the load, naming it.
func Load(fsys fs.FS) (*Workflows, error) {
	names, err := fs.Glob(fsys, "*.yml")
	if err != nil {
		return nil, fmt.Errorf("%w: list: %w", ErrWorkflow, err)
	}
	w := &Workflows{}
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("%w: read %s: %w", ErrWorkflow, name, err)
		}
		wf, err := parse(name, raw)
		if err != nil {
			return nil, err
		}
		w.Files = append(w.Files, wf)
	}
	return w, nil
}

// LoadActions parses each composite action of fsys, the repository's
// .github/actions, whose action.yml is one directory below its root, into
// w.Actions. A file that does not parse fails the load, naming it.
func (w *Workflows) LoadActions(fsys fs.FS) error {
	names, err := fs.Glob(fsys, "*/action.yml")
	if err != nil {
		return fmt.Errorf("%w: list the actions: %w", ErrWorkflow, err)
	}
	w.Actions = map[string]*Action{}
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("%w: read %s: %w", ErrWorkflow, name, err)
		}
		var doc struct {
			Inputs map[string]struct {
				Default string `yaml:"default"`
			} `yaml:"inputs"`
			Runs struct {
				Steps []rawStep `yaml:"steps"`
			} `yaml:"runs"`
		}
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("%w: %s: %w", ErrWorkflow, name, err)
		}
		a := &Action{Uses: "./.github/actions/" + path.Dir(name), Inputs: map[string]string{}}
		for k, in := range doc.Inputs {
			a.Inputs[k] = in.Default
		}
		for _, s := range doc.Runs.Steps {
			a.Steps = append(a.Steps, s.step())
		}
		w.Actions[a.Uses] = a
	}
	return nil
}

func parse(name string, raw []byte) (*Workflow, error) {
	var doc struct {
		Name        string    `yaml:"name"`
		On          yaml.Node `yaml:"on"`
		Concurrency yaml.Node `yaml:"concurrency"`
		Jobs        yaml.Node `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrWorkflow, name, err)
	}
	wf := &Workflow{
		File: name, Name: doc.Name, Triggers: triggers(doc.On), PullRequestPathFilters: pullRequestPathFilters(doc.On),
		CallOutputs: map[string]string{},
		Raw:         strings.ReplaceAll(string(raw), "\r\n", "\n"),
		Concurrency: concurrency(doc.Concurrency),
	}
	if err := workflowCall(doc.On, wf); err != nil {
		return nil, fmt.Errorf("%w: %s: on.workflow_call: %w", ErrWorkflow, name, err)
	}
	if doc.Jobs.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%w: %s: jobs is not a mapping", ErrWorkflow, name)
	}
	for i := 0; i+1 < len(doc.Jobs.Content); i += 2 {
		var r rawJob
		if err := doc.Jobs.Content[i+1].Decode(&r); err != nil {
			return nil, fmt.Errorf("%w: %s: job %s: %w", ErrWorkflow, name, doc.Jobs.Content[i].Value, err)
		}
		j := Job{
			ID: doc.Jobs.Content[i].Value, Name: r.Name, If: r.If, Matrix: r.Strategy.Matrix, FailFast: r.Strategy.FailFast,
			Outputs: r.Outputs, ContinueOnError: r.ContinueOnError, TimeoutMinutes: r.TimeoutMinutes, RunsOn: r.RunsOn,
			Env: r.Env, Environment: r.Environment, Needs: scalars(r.Needs), Permissions: map[string]string{},
			Concurrency: concurrency(r.Concurrency), MaxParallel: r.Strategy.MaxParallel, Uses: r.Uses, With: r.With,
		}
		if r.Permissions.Kind == yaml.MappingNode {
			for k := 0; k+1 < len(r.Permissions.Content); k += 2 {
				j.Permissions[r.Permissions.Content[k].Value] = r.Permissions.Content[k+1].Value
			}
		}
		for _, s := range r.Steps {
			j.Steps = append(j.Steps, s.step())
		}
		wf.Jobs = append(wf.Jobs, j)
	}
	return wf, nil
}

// concurrency is a concurrency node: a scalar group, or a mapping of
// group and cancel-in-progress.
func concurrency(n yaml.Node) Concurrency {
	var c Concurrency
	switch n.Kind {
	case yaml.ScalarNode:
		c.Group = n.Value
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			switch n.Content[i].Value {
			case "group":
				c.Group = n.Content[i+1].Value
			case "cancel-in-progress":
				c.CancelInProgress = n.Content[i+1].Value
			}
		}
	case yaml.DocumentNode, yaml.SequenceNode, yaml.AliasNode:
	}
	return c
}

// scalars are a node's values: one for a scalar, each item's for a
// sequence.
func scalars(n yaml.Node) []string {
	switch n.Kind {
	case yaml.ScalarNode:
		return []string{n.Value}
	case yaml.SequenceNode:
		out := make([]string, 0, len(n.Content))
		for _, c := range n.Content {
			out = append(out, c.Value)
		}
		return out
	case yaml.DocumentNode, yaml.MappingNode, yaml.AliasNode:
	}
	return nil
}

// triggers are the events of a workflow's on, which names one event, lists
// several or maps each to its settings.
func triggers(on yaml.Node) map[string]bool {
	events := map[string]bool{}
	switch on.Kind {
	case yaml.ScalarNode:
		events[on.Value] = true
	case yaml.SequenceNode:
		for _, e := range on.Content {
			events[e.Value] = true
		}
	case yaml.MappingNode:
		for i := 0; i < len(on.Content); i += 2 {
			events[on.Content[i].Value] = true
		}
	case yaml.DocumentNode, yaml.AliasNode:
	}
	return events
}

// pullRequestPathFilters are the keys of on.pull_request that filter its
// runs by the paths a pull request changes.
func pullRequestPathFilters(on yaml.Node) []string {
	if on.Kind != yaml.MappingNode {
		return nil
	}
	var out []string
	for i := 0; i+1 < len(on.Content); i += 2 {
		if on.Content[i].Value != "pull_request" || on.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		settings := on.Content[i+1].Content
		for k := 0; k+1 < len(settings); k += 2 {
			if key := settings[k].Value; key == "paths" || key == "paths-ignore" {
				out = append(out, key)
			}
		}
	}
	return out
}

// File returns the workflow named file, or nil.
func (w *Workflows) File(file string) *Workflow {
	i := slices.IndexFunc(w.Files, func(f *Workflow) bool { return f.File == file })
	if i < 0 {
		return nil
	}
	return w.Files[i]
}

// Job returns the job id, or nil.
func (w *Workflow) Job(id string) *Job {
	i := slices.IndexFunc(w.Jobs, func(j Job) bool { return j.ID == id })
	if i < 0 {
		return nil
	}
	return &w.Jobs[i]
}

// IDs are the workflow's job IDs, in order.
func (w *Workflow) IDs() []string {
	ids := make([]string, 0, len(w.Jobs))
	for _, j := range w.Jobs {
		ids = append(ids, j.ID)
	}
	return ids
}

// MatrixExpression is the job's matrix when it is one expression, such as
// ${{ fromJSON(needs.test-selection.outputs.capability-profiles) }}; empty for a
// literal matrix or none.
func (j *Job) MatrixExpression() string {
	if j.Matrix.Kind == yaml.ScalarNode {
		return j.Matrix.Value
	}
	return ""
}

// Uploads are the job's steps that upload an artifact.
func (j *Job) Uploads() []Step {
	return j.stepsUsing("actions/upload-artifact@")
}

// Downloads are the job's steps that download artifacts of the run.
func (j *Job) Downloads() []Step {
	return j.stepsUsing("actions/download-artifact@")
}

func (j *Job) stepsUsing(prefix string) []Step {
	var out []Step
	for _, s := range j.Steps {
		if strings.HasPrefix(s.Uses, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// Uploads reports whether the job uploads an artifact whose name starts
// with prefix.
func (j *Job) UploadsPrefixed(prefix string) bool {
	return slices.ContainsFunc(j.Uploads(), func(s Step) bool { return strings.HasPrefix(s.With["name"], prefix) })
}

// Runs reports whether a step of the job runs a command re matches.
func (j *Job) Runs(re *regexp.Regexp) bool {
	return slices.ContainsFunc(j.Steps, func(s Step) bool { return re.MatchString(s.Run) })
}

// expression stands for each ${{ … }} of an artifact name when it is
// matched against a download pattern: it matches any one path element.
var expression = regexp.MustCompile(`\$\{\{[^}]*\}\}`)

// matches reports whether the artifact name, whose expressions take any
// value, is one the download pattern selects.
func matches(pattern, name string) bool {
	ok, err := path.Match(pattern, expression.ReplaceAllString(name, "x"))
	return err == nil && ok
}

// workflowCall reads the inputs and outputs of on.workflow_call into wf.
func workflowCall(on yaml.Node, wf *Workflow) error {
	if on.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(on.Content); i += 2 {
		if on.Content[i].Value != "workflow_call" || on.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		var call struct {
			Inputs  map[string]yaml.Node `yaml:"inputs"`
			Outputs map[string]struct {
				Value string `yaml:"value"`
			} `yaml:"outputs"`
		}
		if err := on.Content[i+1].Decode(&call); err != nil {
			return err //nolint:wrapcheck // parse names the file
		}
		for name := range call.Inputs {
			wf.CallInputs = append(wf.CallInputs, name)
		}
		slices.Sort(wf.CallInputs)
		for name, o := range call.Outputs {
			wf.CallOutputs[name] = o.Value
		}
	}
	return nil
}

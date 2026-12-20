package publications

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
)

// ErrPublication is returned for a publication that cannot be chosen.
var ErrPublication = errors.New("publication")

// Publication is one workflow's publication that a cloud run installs.
type Publication struct {
	// Artifact is the artifact the workflow's run uploads, which the run
	// downloads.
	Artifact string
	// Workflow is the publishing workflow's file.
	Workflow string
	// Target is the bake target whose inputs decide what the publication
	// holds. worker-artifacts.yml builds the worker image and packages the
	// worker chart pinned to it, and server-image.yml builds the server
	// image, each with infraweave-image from the bake file; the test
	// selection's rows of these two targets hold exactly those inputs: the
	// Dockerfile, the binary it copies and every package it links, the
	// bake file, the image tool, and for the worker the chart and the
	// runner image lock the chart's values name.
	Target string
	// Image names the image in messages.
	Image string
}

// Publications are the publications a cloud run installs, in the order
// choose writes them.
var Publications = []Publication{
	{Artifact: "worker-artifacts", Workflow: "worker-artifacts.yml", Target: image.TargetWorker, Image: "worker image"},
	{Artifact: "server-image", Workflow: "server-image.yml", Target: image.TargetServer, Image: "server image"},
}

// mainline is the branch whose publications are signed as main's.
const mainline = "main"

// Run is a successful run of a publishing workflow.
type Run struct {
	ID int64
	// Head is the commit the run published.
	Head string
}

// Runs reads a publishing workflow's runs.
type Runs interface {
	// Successful lists the workflow's successful runs on main, newest
	// first, of commit alone when commit is not empty.
	Successful(ctx context.Context, workflow, commit string) ([]Run, error)
}

// Chosen is the run whose publication a cloud run installs.
type Chosen struct {
	Publication
	Run Run
}

// Choose returns the run of each of Publications that the commit under
// test installs, writing a line to w for each that says why: the run that
// published commit, or the newest successful run on main when the
// rebuilt images from its commit to the checkout, commit, hold none of
// the publication's target. A publication refused for its changed inputs
// does not stop the others' checks, so the error names every one.
func Choose(ctx context.Context, runs Runs, rebuilt func(context.Context, string) ([]testselection.Rebuild, error), commit string, w io.Writer) ([]Chosen, error) {
	var (
		out     []Chosen
		refused []error
		bases   = map[string][]testselection.Rebuild{}
	)
	for _, p := range Publications {
		c, line, err := choose(ctx, runs, rebuilt, bases, p, commit)
		if err != nil {
			refused = append(refused, err)
			continue
		}
		out = append(out, c)
		if _, err := fmt.Fprintln(w, line); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrPublication, err)
		}
	}
	if len(refused) > 0 {
		return nil, errors.Join(refused...)
	}
	return out, nil
}

// choose chooses p's run, caching each base's rebuilt images in bases.
func choose(
	ctx context.Context, runs Runs, rebuilt func(context.Context, string) ([]testselection.Rebuild, error),
	bases map[string][]testselection.Rebuild, p Publication, commit string,
) (Chosen, string, error) {
	exact, err := runs.Successful(ctx, p.Workflow, commit)
	if err != nil {
		return Chosen{}, "", fmt.Errorf("%s: %w", p.Artifact, err)
	}
	if len(exact) > 0 {
		r := exact[0]
		return Chosen{p, r}, fmt.Sprintf("%s: run %d of %s published %s, the commit under test.", p.Artifact, r.ID, p.Workflow, commit), nil
	}
	newest, err := runs.Successful(ctx, p.Workflow, "")
	if err != nil {
		return Chosen{}, "", fmt.Errorf("%s: %w", p.Artifact, err)
	}
	if len(newest) == 0 {
		return Chosen{}, "", fmt.Errorf("%w: no successful %s run on %s publishes %s", ErrPublication, p.Workflow, mainline, p.Artifact)
	}
	r := newest[0]
	changes, ok := bases[r.Head]
	if !ok {
		if changes, err = rebuilt(ctx, r.Head); err != nil {
			return Chosen{}, "", fmt.Errorf("%w: compare the %s's inputs at %s, which run %d of %s published, with the commit under test %s; "+
				"the checkout needs both commits, as fetch-depth: 0 gives it: %w", ErrPublication, p.Image, r.Head, r.ID, p.Workflow, commit, err)
		}
		bases[r.Head] = changes
	}
	for _, c := range changes {
		if c.Target == p.Target {
			return Chosen{}, "", fmt.Errorf("%w: the newest successful %s run on %s, run %d, published %s, and the %s's inputs changed from it to the commit under test %s: %s; "+
				"publish %s first with gh workflow run %s --ref %s",
				ErrPublication, p.Workflow, mainline, r.ID, r.Head, p.Image, commit, pathList(c.Paths), commit, p.Workflow, mainline)
		}
	}
	return Chosen{p, r}, fmt.Sprintf("%s: run %d of %s published %s, not the commit under test %s; none of the %s's inputs changed from %s to %s, so it stands in for one of %s.",
		p.Artifact, r.ID, p.Workflow, r.Head, commit, p.Image, r.Head, commit, commit), nil
}

// namedPaths is how many changed paths an error names before it counts the
// rest: a week of main changes hundreds of the binary's sources, and the
// first few say what changed as well as all of them.
const namedPaths = 10

// pathList joins paths, naming the first namedPaths and counting the rest.
func pathList(paths []string) string {
	if len(paths) <= namedPaths {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:namedPaths], ", "), len(paths)-namedPaths)
}

// actionsTimeout bounds each Actions API call.
const actionsTimeout = 30 * time.Second

// NewRuns returns the Runs of repository, owner/name, through the GitHub
// API at base, or api.github.com when base is empty, as token, which needs
// actions: read.
func NewRuns(token, repository, base string) (Runs, error) {
	owner, name, ok := strings.Cut(repository, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return nil, fmt.Errorf("%w: repository %q is not owner/name", ErrPublication, repository)
	}
	options := []github.ClientOptionsFunc{github.WithAuthToken(token), github.WithTimeout(actionsTimeout)}
	if base != "" {
		options = append(options, github.WithURLs(&base, &base))
	}
	client, err := github.NewClient(options...)
	if err != nil {
		return nil, fmt.Errorf("%w: client: %w", ErrPublication, err)
	}
	return gitHubRuns{client: client, owner: owner, repo: name}, nil
}

type gitHubRuns struct {
	client      *github.Client
	owner, repo string
}

// Successful lists the newest of workflow's successful runs on main, of
// commit when it is set: one run is all Choose reads.
func (g gitHubRuns) Successful(ctx context.Context, workflow, commit string) ([]Run, error) {
	runs, resp, err := g.client.Actions.ListWorkflowRunsByFileName(ctx, g.owner, g.repo, workflow, &github.ListWorkflowRunsOptions{
		Branch: mainline, Status: "success", HeadSHA: commit, ListOptions: github.ListOptions{PerPage: 1},
	})
	if err != nil {
		call := "list the successful " + workflow + " runs on " + mainline
		if resp != nil && resp.Response != nil {
			return nil, fmt.Errorf("%w: %s: HTTP %d", ErrPublication, call, resp.StatusCode)
		}
		return nil, fmt.Errorf("%w: %s: no response: %w", ErrPublication, call, err)
	}
	out := make([]Run, 0, len(runs.WorkflowRuns))
	for _, r := range runs.WorkflowRuns {
		out = append(out, Run{ID: r.GetID(), Head: r.GetHeadSHA()})
	}
	return out, nil
}

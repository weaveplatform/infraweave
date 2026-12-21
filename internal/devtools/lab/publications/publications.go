package publications

import (
	"cmp"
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

// mainline is the branch whose publications are signed as main's, and
// the branch a request names when it names none.
const mainline = "main"

// Run is a successful run of a publishing workflow.
type Run struct {
	ID int64
	// Head is the commit the run published.
	Head string
}

// Runs reads a publishing workflow's runs and a run's artifacts.
type Runs interface {
	// Successful lists the workflow's successful runs on branch, newest
	// first, of commit alone when commit is not empty.
	Successful(ctx context.Context, workflow, branch, commit string) ([]Run, error)
	// Artifact reports whether run uploaded an artifact called name that
	// has not expired, and the head commit of the run that uploaded it.
	Artifact(ctx context.Context, run int64, name string) (head string, ok bool, err error)
}

// Request is what Choose chooses for.
type Request struct {
	// Commit is the commit under test.
	Commit string
	// Branch is the cloud run's branch, main or a cloud-run branch; empty
	// is main. The publishing workflows publish from both, each signed at
	// its own ref.
	Branch string
	// Run is the cloud run's own workflow run, whose publication jobs call
	// the publishing workflows for Commit; zero reads none.
	Run int64
}

// branches are the branches whose runs r reads, its own first: a
// cloud-run branch's commits are main's too until it diverges, so main's
// publications can stand in for the branch's.
func (r Request) branches() []string {
	own := cmp.Or(r.Branch, mainline)
	if own == mainline {
		return []string{mainline}
	}
	return []string{own, mainline}
}

// Chosen is the run whose publication a cloud run installs.
type Chosen struct {
	Publication
	Run Run
}

// Choice is what Choose found: the publications chosen, and for each one
// refused why, with the dispatch that publishes the commit.
type Choice struct {
	Chosen  []Chosen
	Refused []error
}

// Choose chooses the run of each of Publications that req's commit
// installs, writing a line to w for each one chosen that says why. In
// order it takes req.Run's own artifact of the commit; the successful run
// of the commit on req's branches; or the newest successful run of a
// branch whose commit the rebuilt images from it to the checkout, the
// commit, show to build the same, since none of them is the publication's
// target. A publication that none of these gives is refused, and the
// others are still checked, so the refusals name every one. A read or a
// diff that fails returns the error: it proves nothing either way.
func Choose(ctx context.Context, runs Runs, rebuilt func(context.Context, string) ([]testselection.Rebuild, error), req Request, w io.Writer) (Choice, error) {
	var (
		out   Choice
		bases = map[string][]testselection.Rebuild{}
	)
	for _, p := range Publications {
		c, line, refused, err := choose(ctx, runs, rebuilt, bases, p, req)
		switch {
		case err != nil:
			return Choice{}, err
		case refused != nil:
			out.Refused = append(out.Refused, refused)
			continue
		}
		out.Chosen = append(out.Chosen, c)
		if _, err := fmt.Fprintln(w, line); err != nil {
			return Choice{}, fmt.Errorf("%w: %w", ErrPublication, err)
		}
	}
	return out, nil
}

// choose chooses p's run, caching each base's rebuilt images in bases,
// and returns the line that says why, or why it refused p.
func choose(
	ctx context.Context, runs Runs, rebuilt func(context.Context, string) ([]testselection.Rebuild, error),
	bases map[string][]testselection.Rebuild, p Publication, req Request,
) (Chosen, string, error, error) {
	commit := req.Commit
	if req.Run != 0 {
		head, ok, err := runs.Artifact(ctx, req.Run, p.Artifact)
		if err != nil {
			return Chosen{}, "", nil, fmt.Errorf("%s: %w", p.Artifact, err)
		}
		if ok && head == commit {
			return Chosen{p, Run{ID: req.Run, Head: commit}},
				fmt.Sprintf("%s: this run, %d, published %s, the commit under test, through %s.", p.Artifact, req.Run, commit, p.Workflow), nil, nil
		}
	}
	branches := req.branches()
	for _, b := range branches {
		exact, err := runs.Successful(ctx, p.Workflow, b, commit)
		if err != nil {
			return Chosen{}, "", nil, fmt.Errorf("%s: %w", p.Artifact, err)
		}
		if len(exact) > 0 {
			r := exact[0]
			return Chosen{p, r}, fmt.Sprintf("%s: run %d of %s published %s, the commit under test.", p.Artifact, r.ID, p.Workflow, commit), nil, nil
		}
	}
	dispatch := fmt.Sprintf("publish %s first with gh workflow run %s --ref %s", commit, p.Workflow, branches[0])
	var refused error
	for _, b := range branches {
		newest, err := runs.Successful(ctx, p.Workflow, b, "")
		if err != nil {
			return Chosen{}, "", nil, fmt.Errorf("%s: %w", p.Artifact, err)
		}
		if len(newest) == 0 {
			continue
		}
		r := newest[0]
		changes, ok := bases[r.Head]
		if !ok {
			if changes, err = rebuilt(ctx, r.Head); err != nil {
				return Chosen{}, "", nil, fmt.Errorf("%w: compare the %s's inputs at %s, which run %d of %s published, with the commit under test %s; "+
					"the checkout needs both commits, as fetch-depth: 0 gives it: %w", ErrPublication, p.Image, r.Head, r.ID, p.Workflow, commit, err)
			}
			bases[r.Head] = changes
		}
		i := indexOf(changes, p.Target)
		if i < 0 {
			return Chosen{
				p,
				r,
			}, fmt.Sprintf(
				"%s: run %d of %s published %s, not the commit under test %s; none of the %s's inputs changed from %s to %s, so it stands in for one of %s.",
				p.Artifact,
				r.ID,
				p.Workflow,
				r.Head,
				commit,
				p.Image,
				r.Head,
				commit,
				commit,
			), nil, nil
		}
		if refused == nil {
			refused = fmt.Errorf("%w: the newest successful %s run on %s, run %d, published %s, and the %s's inputs changed from it to the commit under test %s: %s; %s",
				ErrPublication, p.Workflow, b, r.ID, r.Head, p.Image, commit, pathList(changes[i].Paths), dispatch)
		}
	}
	if refused == nil {
		refused = fmt.Errorf("%w: no successful %s run on %s publishes %s; %s", ErrPublication, p.Workflow, strings.Join(branches, " or "), p.Artifact, dispatch)
	}
	return Chosen{}, "", refused, nil
}

// indexOf is the index of target's entry in changes, or -1.
func indexOf(changes []testselection.Rebuild, target string) int {
	for i, c := range changes {
		if c.Target == target {
			return i
		}
	}
	return -1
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

// failed names call and the response's status, or, with no response, the
// error, which a cancelled context is.
func failed(call string, resp *github.Response, err error) error {
	if resp != nil && resp.Response != nil {
		return fmt.Errorf("%w: %s: HTTP %d", ErrPublication, call, resp.StatusCode)
	}
	return fmt.Errorf("%w: %s: no response: %w", ErrPublication, call, err)
}

// Successful lists the newest of workflow's successful runs on branch, of
// commit when it is set: one run is all Choose reads.
func (g gitHubRuns) Successful(ctx context.Context, workflow, branch, commit string) ([]Run, error) {
	runs, resp, err := g.client.Actions.ListWorkflowRunsByFileName(ctx, g.owner, g.repo, workflow, &github.ListWorkflowRunsOptions{
		Branch: branch, Status: "success", HeadSHA: commit, ListOptions: github.ListOptions{PerPage: 1},
	})
	if err != nil {
		return nil, failed("list the successful "+workflow+" runs on "+branch, resp, err)
	}
	out := make([]Run, 0, len(runs.WorkflowRuns))
	for _, r := range runs.WorkflowRuns {
		out = append(out, Run{ID: r.GetID(), Head: r.GetHeadSHA()})
	}
	return out, nil
}

// Artifact reads run's artifacts called name. An artifact a job uploads is
// listed as soon as the upload ends, so a later job of the same run reads
// it while the run goes on.
func (g gitHubRuns) Artifact(ctx context.Context, run int64, name string) (string, bool, error) {
	opts := &github.ListOptions{PerPage: 100}
	for {
		list, resp, err := g.client.Actions.ListWorkflowRunArtifacts(ctx, g.owner, g.repo, run, opts)
		if err != nil {
			return "", false, failed(fmt.Sprintf("list the artifacts of run %d", run), resp, err)
		}
		for _, a := range list.Artifacts {
			if a.GetName() == name && !a.GetExpired() {
				return a.GetWorkflowRun().GetHeadSHA(), true, nil
			}
		}
		if resp.NextPage == 0 {
			return "", false, nil
		}
		opts.Page = resp.NextPage
	}
}

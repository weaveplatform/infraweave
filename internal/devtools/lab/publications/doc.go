// Package publications is infraweave-lab publications: it chooses the
// publications a cloud run installs, the worker artifacts and the server
// image that worker-artifacts.yml and server-image.yml publish, and says
// whether the cloud run must publish its own commit first.
//
// Choose takes, for each workflow, the cloud run's own artifact of the
// commit under test, which its publication jobs upload when they call the
// workflows; else the workflow's successful run of the commit on the run's
// branch, then on main; else the newest successful run there only when the
// image that run built would be built the same from the commit under test:
// none of the image's inputs changed from the run's head commit to the
// commit under test. The inputs are those the test selection selects the
// gate's image jobs by, which testselection.Selector.Rebuilt names; for
// the worker artifacts they include the worker chart, whose values schema
// a newer worker pool deployment's values must meet. Any other publication
// is refused, naming the changed paths, the commit under test and the
// dispatch that publishes it on the run's branch. The plan the changed job
// makes turns refusals into the run's own publication; the platform job's
// choice fails on them, before it provisions anything.
//
// # Input and output
//
// Choose reads the workflows' runs and the cloud run's artifacts through
// Runs, which NewRuns reads from the GitHub API with a token that has
// actions: read, and the images a change rebuilds through the function it
// is given, which diffs the checkout. publications choose appends each
// publication's run ID to --output, one artifact=run line each, or with
// --plan one publish=true or publish=false line, and prints a line per
// publication naming its run, its commit and why it is used, and with
// --plan each refusal.
//
// # Dependencies
//
// cobra for the command, go-github for the Actions API, image for the
// bake targets each publication builds, and testselection for the images
// a change rebuilds.
package publications

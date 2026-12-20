// Package publications is infraweave-lab publications: it chooses the
// publications a cloud run installs, the worker artifacts and the server
// image that worker-artifacts.yml and server-image.yml published on main.
//
// Choose takes each workflow's successful main run of the commit under
// test. When the commit has none, it takes the workflow's newest
// successful main run only when the image that run built would be built
// the same from the commit under test: none of the image's inputs changed
// from the run's head commit to the commit under test. The inputs are
// those the test selection selects the gate's image jobs by, which
// testselection.Selector.Rebuilt names; for the worker artifacts they
// include the worker chart, whose values schema a newer worker pool
// deployment's values must meet. Otherwise it fails, naming the changed
// paths, the commit under test and the dispatch that publishes it, so the
// run stops before it provisions anything.
//
// # Input and output
//
// Choose reads the workflows' runs through Runs, which NewRuns reads
// from the GitHub API with a token that has actions: read, and the images
// a change rebuilds through the function it is given, which diffs the
// checkout. publications choose appends each publication's run ID to
// --output, one artifact=run line each, and prints a line per publication
// naming its run, its commit and why it is used.
//
// # Dependencies
//
// cobra for the command, go-github for the Actions API, image for the
// bake targets each publication builds, and testselection for the images
// a change rebuilds.
package publications

// Package cli is infraweave-image's command tree: bake, which builds the
// bake file's targets through internal/devtools/image and loads or pushes
// them, checking a runner target's generated pins first; binaries; chart;
// runner generate, recipe, matrix and validate-revision, which run
// internal/devtools/image/runnerimage; and smoke, verify and manifest worker
// and manifest server, which run an image, check a pushed one and write a
// release's contract through internal/devtools/image. Every setting is a flag, an
// INFRAWEAVE_IMAGE_* environment variable or a key of the --config YAML
// file, in that order of precedence; a file key that names no setting is
// refused. A command that fails prints "infraweave-image: <error>" to
// standard error and exits 1.
//
// runner refresh adds new upstream tool releases to the runner inputs
// through internal/devtools/image/runnerimage, with the GitHub token of
// the GH_TOKEN environment variable, a credential rather than a setting,
// and pull-request opens or updates an automated pull request through
// internal/devtools/image. runner contract holds a runner image the daemon
// holds to its kind's contract through internal/devtools/image/runnerimage.
//
// # Input and output
//
// It reads the arguments, the environment and the --config file, finds the
// repository root as the nearest directory above the working directory
// whose go.mod declares github.com/weaveplatform/infraweave, and runs the
// command there. What the commands read, run and write is
// internal/devtools/image's and internal/devtools/image/runnerimage's.
//
// # Dependencies
//
// spf13/cobra builds the command tree and spf13/viper loads the settings;
// internal/devtools/image and internal/devtools/image/runnerimage do the
// work, and internal/platform/buildinfo names the tool's version.
package cli

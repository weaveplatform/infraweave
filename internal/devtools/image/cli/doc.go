// Package cli is infraweave-image's command tree: bake, which builds the
// bake file's targets through internal/devtools/image and loads or pushes
// them, binaries and chart. Every setting is a flag, an INFRAWEAVE_IMAGE_* environment
// variable or a key of the --config YAML file, in that order of
// precedence; a file key that names no setting is refused. A command that
// fails prints "infraweave-image: <error>" to standard error and exits 1.
//
// # Input and output
//
// It reads the arguments, the environment and the --config file, finds the
// repository root as the nearest directory above the working directory
// whose go.mod declares github.com/weaveplatform/infraweave, and runs the
// command there. What the commands read, run and write is
// internal/devtools/image's.
//
// # Dependencies
//
// spf13/cobra builds the command tree and spf13/viper loads the settings;
// internal/devtools/image does the work, and internal/platform/buildinfo
// names the tool's version.
package cli

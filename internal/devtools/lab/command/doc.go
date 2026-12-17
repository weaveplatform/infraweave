// Package command runs infraweave-lab's external commands within a bound. Run
// starts a command through a Runner, streams or captures its output, and
// waits for it while printing a heartbeat line every five minutes that
// names how long it has run and the last activity its log records. A
// command that outlives its bound, whose context is cancelled, or whose
// output cannot be written is terminated with every process of its
// group: SIGTERM, a grace of 30 seconds for the group to go, then SIGKILL
// and 10 more seconds, after which ErrNotTerminated reports a group that
// survived. Processes tracks the commands a capability profile run owns, terminates
// them together on an interruption and refuses to start another after it.
//
// Exec is the Runner that starts real processes, each leading a process
// group of its own, so the providers and helpers a command starts are
// terminated with it. Windows has no process groups to signal: there Exec
// kills the command alone, and infraweave-lab's capability profiles run on
// Linux and macOS.
// Tests substitute a fake Runner.
//
// # Input and output
//
// Exec runs the executable a Spec names with the arguments, directory,
// environment and standard input it gives, and writes the command's output
// to the Spec's writers. The heartbeat reads the tail of the log file the
// Spec names and prints to its evidence.Progress. Nothing touches the
// network.
//
// # Dependencies
//
// internal/devtools/lab/evidence for the progress lines and their
// durations; os/exec and syscall start and signal the process groups.
package command

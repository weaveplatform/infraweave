// Package jobtimings writes a workflow run's per-job queue and run times
// as Markdown, the table the timings job adds to the run's summary.
//
// Decode reads the jobs API's response for one run attempt, its pages
// joined into one list, or a list of jobs. Markdown writes one row per
// job in the order the jobs were created: its result, the time it waited
// for a runner, from created_at, when its needs were met, to started_at,
// and the time it ran, from started_at to completed_at. A skipped job
// never takes a runner, so it has neither time, and the job writing the
// table is still running, so it has no run time. The totals are the jobs
// that took a runner, the longest wait and the finished jobs' runner time.
//
// # Input and output
//
// Write reads the response from a file, or standard input for -, and
// prints the table; tools/jobtimings runs it. Nothing touches the network.
//
// # Dependencies
//
// The standard library alone, so the timings job builds it quickly.
package jobtimings

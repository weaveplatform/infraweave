// Package usage reports what an account used: the minutes its runs spent in
// each state, the private workers it had and the seats it holds.
//
// A state's minutes are the time to the run's next transition, counted
// wholly on the UTC day the state began, so a state a run is still in, and
// one that ends the run, counts nothing. The totals count only the states a
// worker executes; the daily figures count every state. A run is private or
// public for its whole life, as its worker pool is fixed at its creation.
// Every figure stops at the last UTC midnight, so one that was read does not
// change until the account deletes what it counts.
//
// RunMinutes reads a window the caller names and Trailing the last 30 days;
// Account adds the workers and seats of those 30 days. Figures is the part an
// organization admin sees of each account. Runs and Workers read the rows of
// the CSV export a day at a time.
//
// ref: report 19 § 11
// ref: decision 0021 § "Vendor-bound operations"
//
// # Input and output
//
// New takes the Store and the other domains' reads. A window that cannot be
// reported is a *WindowError.
//
// # Dependencies
//
// It imports accessapi, featuresapi, stacksapi, workersapi and
// internal/kernel. The domain's root constructs it over the postgres adapter.
package usage

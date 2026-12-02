package assembly

import "testing"

// TestUnitAssembly checks the domain's construction without a database:
// its guard, back edge and drift hook are its service, a nil domain
// answers the zero API partial, and its stream and columns are its
// store's.
func TestUnitAssembly(t *testing.T) {
	d := New(Deps{})
	if d.StackGuard() == nil || d.Schedules() == nil || d.DriftHook() == nil || d.API() == (SchedulesAPI{}) {
		t.Error("a constructed domain lacks a part")
	}
	var none *Domain
	if none.API() != (SchedulesAPI{}) {
		t.Error("a nil domain answers a partial")
	}
	if Stream().Name != "schedules" || len(Held()) == 0 || len(SealedColumns()) != 1 {
		t.Error("the stream or its columns are missing")
	}
	if sources := d.Sources(); len(sources) != 2 || sources[0].Name() != "scheduled_jobs" ||
		sources[1].Name() != "drift_detection" {
		t.Errorf("the ticker's sources are %v", sources)
	}
	jobs := d.Jobs()
	if len(jobs) != 2 || jobs[0].Kind.Name != "schedules.fire" ||
		jobs[0].Options.Feature != "scheduling" || jobs[0].Handler == nil {
		t.Errorf("jobs %+v", jobs)
	}
	if len(jobs) == 2 && (jobs[1].Kind.Name != "schedules.drift" ||
		jobs[1].Options.Feature != "drift-detection" || jobs[1].Handler == nil) {
		t.Errorf("drift job %+v", jobs[1])
	}
}

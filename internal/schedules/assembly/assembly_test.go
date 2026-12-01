package assembly

import "testing"

// TestUnitAssembly checks the domain's construction without a database:
// its guard and back edge are its service, a nil domain answers the zero
// API partial, and its stream and columns are its store's.
func TestUnitAssembly(t *testing.T) {
	d := New(Deps{})
	if d.StackGuard() == nil || d.Schedules() == nil || d.API() == (SchedulesAPI{}) {
		t.Error("a constructed domain lacks a part")
	}
	var none *Domain
	if none.API() != (SchedulesAPI{}) {
		t.Error("a nil domain answers a partial")
	}
	if Stream().Name != "schedules" || len(Held()) == 0 || len(SealedColumns()) != 1 {
		t.Error("the stream or its columns are missing")
	}
	if d.Source().Name() != "scheduled_jobs" {
		t.Error("the ticker's source is misnamed")
	}
	if jobs := d.Jobs(); len(jobs) != 1 || jobs[0].Kind.Name != "schedules.fire" ||
		jobs[0].Options.Feature != "scheduling" || jobs[0].Handler == nil {
		t.Errorf("jobs %+v", jobs)
	}
}

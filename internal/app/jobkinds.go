package app

import (
	"slices"

	accessassembly "github.com/weaveplatform/infraweave/internal/access/assembly"
	"github.com/weaveplatform/infraweave/internal/app/config"
)

// allJobKinds are the names of every kind of job the platform and the domains
// enqueue, whichever handlers a scheduler has.
var allJobKinds = []string{
	"audit.retention",
	"audit.ship",
	"audit.sweep",
	"authn.keys.rotate",
	"authn.sessions.expire",
	"blob.delete",
	"blob.expire",
	"cloud.azure.secrets.rotate",
	"events.chat.act",
	"events.consume",
	"events.deliver",
	"events.deliveries.prune",
	"events.fanout",
	"events.notifications.prune",
	"events.prune",
	"events.teams.act",
	"events.teams.read",
	"events.worker_usage",
	"idempotency.purge",
	"integrity.orphans",
	"policies.input-cleanup",
	"policies.input-upload",
	"policies.reconcile",
	"policies.sample-retire",
	"policy.trigger",
	"queue.prune",
	"registry.archive",
	"run.approval.reevaluate",
	"run.approval.scan",
	"run.logs.compact",
	"run.measure",
	"run.schedule",
	"run.timers",
	"run.trace.export",
	"schedules.drift",
	"schedules.fire",
	"secrets.reseal",
	"secrets.rotate",
	"state.purge",
	"state.retention",
	"vcs.deliveries.prune",
	"vcs.deliveries.reconcile",
	"vcs.evaluate_event",
	"vcs.process_delivery",
	"vcs.report_check",
	"vcs.report_comment",
	"vcs.report_deployment",
	"vcs.tags.list",
	"vcs.tags.sweep",
	"vendors.refresh",
	"worker.reap",
	"worker.sample",
}

// jobKinds are the kinds a scheduler with c must handle: no job rotates signing
// keys that are rotated by hand.
func jobKinds(c config.Config) []string {
	if c.Auth.Signing.Rotation != accessassembly.RotationManual {
		return allJobKinds
	}
	return slices.DeleteFunc(slices.Clone(allJobKinds), func(k string) bool { return k == accessassembly.RotateKeys.Name })
}

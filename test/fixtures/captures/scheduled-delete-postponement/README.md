# A scheduled delete that cannot run is postponed

ref: capture C161
ref: capture C151

Partial: the destroy-failure and dependant paths were never reached. The
account's plan (V5_FREE) has no private workers, and Spacelift does not run a
stack's scheduled deletes on the public pool.

Four one-shot scheduled deletes were created: two that delete
`p16-upstream`, which `p16-downstream` depends on, without destroying
resources, one with a timestamp already a minute past; one that destroys
`p16-destroy-fails`, whose before-destroy hook exits 1; and one that destroys
`p16-upstream-destroy`, which also has the dependant. Spacelift accepts a past
timestamp and a second schedule on the same stack, and echoes the timestamp as
`nextSchedule`.

After each timestamp passed, every schedule was kept, no run was created and
every stack stayed in `NONE`. `nextSchedule` moved, for all four together,
to 1796109846 (read at 1796108971), and once that passed, to 1796110804 (read
at 1796109924): each time just under 15 minutes ahead of the readback, so 15
minutes after a scheduler pass shortly before it. `ui-stack-scheduling.txt`
shows the console's reason: "The stack uses an unsupported public worker
pool." This is a 15-minute postponement for a public-pool stack. Whether
the same interval applies to a delete held by a dependant, a failing destroy
or, for C151, a template deployment's stacks with unfinished runs is
unobserved.

Deleting `p16-upstream` directly while it has a dependant is refused with
`can't delete stack when there are stacks depending on it; please delete them
first` (exchange 12). An account with a private worker pool is needed to
finish both records. The lab then deleted all five stacks; the last exchange
reads an empty stack, pool, policy and context inventory.

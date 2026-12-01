# Drift detection with ignoreState on a non-finished stack

ref: capture C163

Partial: no drift detection run was created, so which stack states
`ignoreState` admits is still unobserved. The account's plan has no private
workers, and Spacelift runs drift detection on private workers only.

`stackIntegrationDriftDetectionCreate` accepts `ignoreState: true` with a
one-minute schedule on a public-pool stack in `NONE` and on one in
`UNCONFIRMED`. After the first firing time the `UNCONFIRMED` stack has no
drift detection run, and `nextSchedule` has moved from 1796109060 to
1796119865, three hours and five seconds later. While the integration exists,
`stackUpdate` without a worker pool is refused with a message naming the
public pool. The stack's Scheduling tab reads "Drift detection and advanced
scheduling are not supported by your plan."

An account with a private worker pool is needed to finish this: enable
`ignoreState` on a stack left in `UNCONFIRMED`, and on one in `FAILED`, and
record whether a detection run is queued. The last exchange reads the account
inventory after the P16 lab's cleanup.

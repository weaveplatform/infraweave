# Marking an external dependency before any run carries it, and again

ref: capture C168

Resolved: `runExternalDependencyMarkAsCompleted` accepts an ID that no run
carries. It answers `phantom: true` with the status it was sent, and it keeps
the mark: every later mark of that ID, with the same or another status, fails
with `external dependency is already completed` and `data: null`. A first
mark of `PENDING` is accepted too, and does not count as completion: the same
ID then takes `FINISHED`. A first `FAILED` mark does count, and refuses a later
`FINISHED`.

No push policy or run carried these IDs; the account has no VCS webhook
integration to create one. Whether a run created later with a pre-marked ID
starts with that status is not part of this question and was not observed.
Spacelift offers no call to list or delete a mark, so the three IDs
(`infraweave-p16-unknown-*`) stay recorded in the account; they name no
resource. The last exchange reads the account inventory after the P16 lab's
cleanup.

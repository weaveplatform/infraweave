# The worker pool form's drift detection run limit

ref: capture C274

Resolved for the form; the stored value stays open (C60). The create drawer's
switch "Configure drift detection run limits" is off by default. Turned on,
it offers "Disable drift detection" and "Limit concurrent runs"; the latter
is selected first and reveals "Maximum drift detection runs", default 100,
with "Enter a value between 1 and 10000". The field clamps 0 to 1 and 10001
to 10000 (`ui-pool-create-form.txt`).

The console sends `driftDetectionRunLimit` as 0 for "Disable drift
detection", the entered number for a limit, and -1 with the switch off.
These three `CreateWorkerPool` requests were held in the browser and
answered locally, so they never reached Spacelift and no pool was created.
The schema reads null or a negative value as no limit.

Two direct `workerPoolCreate` calls with a placeholder CSR and limits 0 and
20000 fail on the certificate before any limit check. Creating a real pool
would issue a pool credential, so no pool was created and `workerPool` was
never read back: whether the service stores 0 as sent, and whether it bounds
the limit itself, is unobserved. The account's plan shows "Private workers
are not supported by your plan" above the pool list.

The last exchange reads the account inventory after the P16 lab's cleanup.
